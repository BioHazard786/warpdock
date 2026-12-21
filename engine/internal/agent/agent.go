// Package agent is the per-host side: it dials the hub, answers its calls through the stack
// manager (and so through the guard), and dials streams back for logs and terminals.
// It never accepts connections (protocol/PROTOCOL.md §3, §5).
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

// Ops is what the agent does on its host; *stack.Manager in production.
type Ops interface {
	Inventory(ctx context.Context) (*stack.Inventory, error)
	Files(stack string) (map[string]string, error)
	Plan(ctx context.Context, stack string, files map[string][]byte) (*stack.Plan, error)
	PlanRestore(ctx context.Context, stack string, r stack.Restore) (*stack.Plan, error)
	PlanProposal(ctx context.Context, stack, id string) (*stack.Plan, error)
	Proposals(stack string) ([]stack.Proposal, error)
	ProposalFiles(stack, id string) (*stack.ProposalDetail, error)
	Reject(stack, id string) error
	GitState(stack string) (*stack.GitState, error)
	GitLink(stack string, src stack.GitSource) (*stack.GitState, error)
	GitCheck(ctx context.Context, stack string, force bool) (*stack.GitState, error)
	GitUnlink(stack string) error
	Hook(ctx context.Context, stack, mode string) error
	Deploy(ctx context.Context, stack string, files map[string][]byte, planHash string, o stack.DeployOptions) (*stack.Result, error)
	History(stack string) ([]stack.Entry, error)
	DeployLog(stack, id string) (path string, live func() bool, err error)
	UpdateState(stack string) (*stack.Updates, error)
	Check(ctx context.Context, stack string) (*stack.Updates, error)
	Pull(ctx context.Context, stack string, services []string) error
	SetUpdatePolicy(stack string, p stack.UpdatePolicy) (*stack.Updates, error)
	Action(ctx context.Context, stack, op string) error
	ContainerAction(ctx context.Context, id, op string) error
	ContainerClient(ctx context.Context, id string) (*client.Client, error)
	// What API keys get: the stack's secrets hidden.
	FilesRedacted(stack string) (map[string]string, error)
	PlanRedacted(ctx context.Context, stack string, files map[string][]byte, proposal string) (any, error)
	ProposalsRedacted(stack string) (any, error)
	ProposalRedacted(stack, id string) (any, error)
	HistoryRedacted(stack string) (any, error)
	ProposeAPI(stack, author string, files map[string][]byte) (*stack.Proposal, error)
	LogsTail(ctx context.Context, stack, container string, tail int) ([]string, error)
	RedactDeploy(stack string, files map[string][]byte, r *stack.Result, err error) (*stack.Result, error)
	// Backups. The long ones run in the background; BackupStatus says how they went.
	BackupStatus(stack string) (*stack.BackupStatus, error)
	BackupRedacted(stack string) (any, error)
	StartBackup(stack, by string) (*stack.BackupStatus, error)
	Copies(ctx context.Context, stack string) ([]backup.Copy, error)
	StartFetch(stack, key string) (*stack.BackupStatus, error)
	StartDrill(stack string) (*stack.BackupStatus, error)
}

type Agent struct {
	URL, Token string
	Hello      proto.Hello
	Ops        Ops
	Docker     *client.Client // the guard's look-only client, for logs
	Info       host.Info
	Host       *host.Reader
	Log        *slog.Logger
	MinBackoff time.Duration // default 1s
	Outbox     string        // directory of events the hub has not acknowledged yet

	mu      sync.Mutex
	deploys map[string]deployStatus
	send    func(proto.Frame) error // the hub connection's, while there is one
}

const maxOutbox = 1000 // events kept for an absent hub; the oldest go first

var eventID = regexp.MustCompile(`^[\w.-]{1,64}$`)

// Emit sends an event to the hub. It is kept on disk until the hub acknowledges it, so an event
// survives a lost connection and an agent restart; the hub stores each ID once.
func (a *Agent) Emit(e proto.Event) {
	if e.ID == "" {
		e.ID = time.Now().UTC().Format("20060102T150405.000000") + "-" + strconv.Itoa(rand.N(1<<30))
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	if err := a.queue(e); err != nil {
		a.Log.Error("keeping an event for the hub", "kind", e.Kind, "error", err)
	}
	a.mu.Lock()
	send := a.send
	a.mu.Unlock()
	if send != nil {
		send(proto.Frame{Type: "event", Event: &e})
	}
}

func (a *Agent) queue(e proto.Event) error {
	if a.Outbox == "" {
		return nil
	}
	if err := os.MkdirAll(a.Outbox, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp := filepath.Join(a.Outbox, e.ID+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(a.Outbox, e.ID+".json")); err != nil {
		return err
	}
	queued, _ := filepath.Glob(filepath.Join(a.Outbox, "*.json"))
	for _, f := range queued[:max(0, len(queued)-maxOutbox)] {
		os.Remove(f)
	}
	return nil
}

// flush sends every event the hub has not acknowledged, oldest first.
func (a *Agent) flush(send func(proto.Frame) error) {
	if a.Outbox == "" {
		return
	}
	queued, _ := filepath.Glob(filepath.Join(a.Outbox, "*.json"))
	for _, f := range queued {
		var e proto.Event
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &e) == nil {
			if send(proto.Frame{Type: "event", Event: &e}) != nil {
				return
			}
		}
	}
}

func (a *Agent) acked(id string) {
	if a.Outbox != "" && eventID.MatchString(id) {
		os.Remove(filepath.Join(a.Outbox, id+".json"))
	}
}

type deployStatus struct {
	Running bool          `json:"running"`
	Last    *stack.Result `json:"last,omitempty"`
	Error   string        `json:"error,omitempty"`
}

// CheckURL accepts wss://…/agent/ws, or ws:// to a loopback address or a single-label host
// (a Compose service on the same host), where nothing crosses a network unencrypted.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(u.Path, "/agent/ws") {
		return fmt.Errorf("the hub URL must end in /agent/ws: %s", raw)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	local := host == "localhost" || (ip != nil && ip.IsLoopback()) || (ip == nil && !strings.Contains(host, "."))
	if u.Scheme == "wss" || (u.Scheme == "ws" && local) {
		return nil
	}
	return fmt.Errorf("use wss:// for the hub; ws:// is allowed only to localhost or a Compose service name: %s", raw)
}

const (
	maxBackoff = time.Minute
	// ws:// is a hub on this same machine: nothing to spare it, and its host should show up soon after setup.
	maxLocalBackoff = 10 * time.Second
)

// Run keeps a connection to the hub until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) {
	minBackoff := a.MinBackoff
	if minBackoff == 0 {
		minBackoff = time.Second
	}
	backoff, limit := minBackoff, maxBackoff
	if strings.HasPrefix(a.URL, "ws://") {
		limit = maxLocalBackoff
	}
	for {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > maxBackoff {
			backoff = minBackoff // it was a healthy session; retry quickly
		}
		a.Log.Warn("hub connection lost", "error", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff + rand.N(backoff/2+1)):
		}
		backoff = min(backoff*2, limit)
	}
}

func (a *Agent) header() http.Header { return http.Header{"Authorization": {"Bearer " + a.Token}} }

func (a *Agent) session(ctx context.Context) error {
	ws, _, err := websocket.Dial(ctx, a.URL, &websocket.DialOptions{HTTPHeader: a.header()})
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(proto.MaxFrame)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	send := func(f proto.Frame) error { // Conn writes are safe from many goroutines
		wctx, cancel := context.WithTimeout(sctx, 10*time.Second)
		defer cancel()
		return wsjson.Write(wctx, ws, f)
	}
	hello := a.Hello
	if err := send(proto.Frame{Type: "hello", Hello: &hello}); err != nil {
		return err
	}
	a.Log.Info("connected to hub", "url", a.URL)
	a.mu.Lock()
	a.send = send
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.send = nil
		a.mu.Unlock()
	}()
	go a.flush(send)
	go func() {
		t := time.NewTicker(proto.PingEvery)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				if send(proto.Frame{Type: "ping"}) != nil {
					ws.CloseNow() // unblocks the read below
					return
				}
			}
		}
	}()
	for {
		var f proto.Frame
		rctx, rcancel := context.WithTimeout(sctx, proto.ReadTimeout)
		err := wsjson.Read(rctx, ws, &f)
		rcancel()
		if err != nil {
			return err
		}
		switch f.Type {
		case "call":
			go func() {
				reply := proto.Frame{Type: "reply", ID: f.ID}
				result, err := a.handle(sctx, f)
				if err != nil {
					reply.Error = err.Error()
				} else if reply.Result, err = json.Marshal(result); err != nil {
					reply.Error = err.Error()
				} else if len(reply.Result) > proto.MaxFrame-1024 { // the hub would drop the connection
					reply.Result, reply.Error = nil, "the answer is too large to send"
				}
				if err := send(reply); err != nil {
					a.Log.Warn("sending a reply failed", "method", f.Method, "error", err)
				}
			}()
		case "stream":
			go a.stream(ctx, f) // outlives this connection; it has its own
		case "ack":
			a.acked(f.ID)
		}
	}
}

type params struct {
	Stack, Container, Op, PlanHash, By string
	ID, Proposal, Author, Key          string
	URL, Branch, Path, Mode, Interval  string
	Files                              map[string]string
	Tail                               int
	SkipSnapshot                       bool
	Restore                            *stack.Restore
	Services                           []string
	Policy                             *stack.UpdatePolicy
}

func bytesOf(files map[string]string) map[string][]byte {
	if files == nil {
		return nil // plan the files on disk
	}
	out := make(map[string][]byte, len(files))
	for k, v := range files {
		out[k] = []byte(v)
	}
	return out
}

func (a *Agent) handle(ctx context.Context, f proto.Frame) (any, error) {
	var p params
	if len(f.Params) > 0 {
		if err := json.Unmarshal(f.Params, &p); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
	}
	switch f.Method {
	case "inventory":
		return a.Ops.Inventory(ctx)
	case "host":
		if a.Host == nil {
			return nil, errors.New("host resources are not available")
		}
		stats, err := a.Host.Read(ctx)
		if err != nil {
			return nil, err
		}
		return struct {
			host.Info
			*host.Stats
			Docker   string `json:"docker"`
			Version  string `json:"version"`
			ReadOnly bool   `json:"readOnly"`
		}{a.Info, stats, a.Hello.Docker, a.Hello.Version, a.Hello.ReadOnly}, nil
	case "files":
		files, err := a.Ops.Files(p.Stack)
		return map[string]any{"files": files}, err
	case "plan":
		if p.Proposal != "" {
			if p.Files != nil || p.Restore != nil {
				return nil, errors.New("a proposal is deployed as it is, without other files or an undo")
			}
			return a.Ops.PlanProposal(ctx, p.Stack, p.Proposal)
		}
		if p.Restore != nil {
			if p.Files != nil {
				return nil, errors.New("a restore takes its files from the history")
			}
			return a.Ops.PlanRestore(ctx, p.Stack, *p.Restore)
		}
		return a.Ops.Plan(ctx, p.Stack, bytesOf(p.Files))
	case "deploy", "deploy.redacted":
		redacted := f.Method == "deploy.redacted"
		if redacted {
			if p.Restore != nil {
				return nil, errors.New("an API key deploys files or a proposal, nothing else")
			}
			if err := stack.Unmarked(bytesOf(p.Files)); err != nil {
				return nil, err
			}
		}
		if !a.startDeploy(p.Stack) {
			return nil, fmt.Errorf("stack %s is already being deployed", p.Stack)
		}
		r, err := a.Ops.Deploy(ctx, p.Stack, bytesOf(p.Files), p.PlanHash, stack.DeployOptions{SkipSnapshot: p.SkipSnapshot, By: p.By, Restore: p.Restore, Proposal: p.Proposal})
		st := deployStatus{Last: r}
		if err != nil {
			st.Error = err.Error()
		}
		a.setStatus(p.Stack, st) // as it is: the panel shows it to people
		if redacted {
			return a.Ops.RedactDeploy(p.Stack, bytesOf(p.Files), r, err)
		}
		return r, err
	case "deploy.status":
		a.mu.Lock()
		st, ok := a.deploys[p.Stack]
		a.mu.Unlock()
		if !ok { // since the agent started: the last deploy the host recorded
			h, _ := a.Ops.History(p.Stack)
			for _, e := range h {
				if e.Trigger != "backup" { // a backup is in the history, but it is no deploy
					st.Last = &stack.Result{ID: e.ID, Outcome: e.Outcome, Reason: e.Reason}
					break
				}
			}
		}
		return st, nil
	case "history":
		h, err := a.Ops.History(p.Stack)
		return map[string]any{"deploys": h}, err
	case "proposals":
		ps, err := a.Ops.Proposals(p.Stack)
		return map[string]any{"proposals": ps}, err
	case "proposal":
		if p.ID == "" {
			return nil, errors.New("id is required")
		}
		return a.Ops.ProposalFiles(p.Stack, p.ID)
	case "proposals.reject":
		if p.ID == "" {
			return nil, errors.New("id is required")
		}
		return struct{}{}, a.Ops.Reject(p.Stack, p.ID)
	// The ".redacted" methods, proposals.create and logs.tail are what API keys use. An agent
	// from before them answers "unknown method", so a key reads nothing from it.
	case "files.redacted":
		files, err := a.Ops.FilesRedacted(p.Stack)
		return map[string]any{"files": files}, err
	case "plan.redacted":
		if p.Restore != nil || (p.Proposal != "" && p.Files != nil) {
			return nil, errors.New("plan files or a proposal, nothing else")
		}
		return a.Ops.PlanRedacted(ctx, p.Stack, bytesOf(p.Files), p.Proposal)
	case "proposals.redacted":
		return a.Ops.ProposalsRedacted(p.Stack)
	case "proposal.redacted":
		if p.ID == "" {
			return nil, errors.New("id is required")
		}
		return a.Ops.ProposalRedacted(p.Stack, p.ID)
	case "history.redacted":
		return a.Ops.HistoryRedacted(p.Stack)
	case "proposals.create":
		return a.Ops.ProposeAPI(p.Stack, p.Author, bytesOf(p.Files))
	case "logs.tail":
		lines, err := a.Ops.LogsTail(ctx, p.Stack, p.Container, p.Tail)
		return map[string]any{"lines": lines}, err
	// There is deliberately no method that deletes a copy or changes where copies go: that is
	// backup.yaml's, on the host.
	case "backups":
		return a.Ops.BackupStatus(p.Stack)
	case "backups.redacted":
		return a.Ops.BackupRedacted(p.Stack)
	case "backups.run":
		return a.Ops.StartBackup(p.Stack, p.By)
	case "backups.copies":
		copies, err := a.Ops.Copies(ctx, p.Stack)
		return map[string]any{"copies": copies}, err
	case "backups.fetch":
		if p.Key == "" {
			return nil, errors.New("key is required")
		}
		return a.Ops.StartFetch(p.Stack, p.Key)
	case "drill":
		return a.Ops.StartDrill(p.Stack)
	case "git":
		return a.Ops.GitState(p.Stack)
	case "git.link":
		return a.Ops.GitLink(p.Stack, stack.GitSource{URL: p.URL, Branch: p.Branch, Path: p.Path, Mode: p.Mode, Interval: p.Interval})
	case "git.check":
		// Asked by a person: the branch's head is proposed again unless it runs or waits already.
		return a.Ops.GitCheck(ctx, p.Stack, true)
	case "git.unlink":
		return struct{}{}, a.Ops.GitUnlink(p.Stack)
	case "hook":
		// A pull cut short leaves nothing useful; the hub waits for it to coalesce hook calls.
		return struct{}{}, a.Ops.Hook(context.WithoutCancel(ctx), p.Stack, p.Mode)
	case "updates":
		return a.Ops.UpdateState(p.Stack)
	case "updates.check":
		return a.Ops.Check(ctx, p.Stack)
	case "updates.pull":
		if len(p.Services) == 0 {
			return nil, errors.New("name the services to pull")
		}
		// Not cancelled with the connection: a pull cut short leaves nothing useful.
		if err := a.Ops.Pull(context.WithoutCancel(ctx), p.Stack, p.Services); err != nil {
			return nil, err
		}
		return a.Ops.UpdateState(p.Stack)
	case "updates.policy":
		if p.Policy == nil {
			return nil, errors.New("policy is required")
		}
		return a.Ops.SetUpdatePolicy(p.Stack, *p.Policy)
	case "action":
		// Not cancelled with the connection: half a restart leaves services stopped.
		return struct{}{}, a.Ops.Action(context.WithoutCancel(ctx), p.Stack, p.Op)
	case "container":
		return struct{}{}, a.Ops.ContainerAction(context.WithoutCancel(ctx), p.Container, p.Op)
	}
	return nil, fmt.Errorf("unknown method %q", f.Method)
}

// startDeploy marks a deploy as running, unless one is: a second one must not overwrite its status.
func (a *Agent) startDeploy(s string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.deploys[s].Running {
		return false
	}
	if a.deploys == nil {
		a.deploys = map[string]deployStatus{}
	}
	a.deploys[s] = deployStatus{Running: true}
	return true
}

func (a *Agent) setStatus(s string, st deployStatus) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deploys[s] = st
}

// stream dials the hub back for one stream and serves it until either side closes. An error
// is sent as a text frame {"error": "…"} before closing; output frames are binary.
func (a *Agent) stream(ctx context.Context, f proto.Frame) {
	u, _ := url.Parse(a.URL)
	u.Path = strings.TrimSuffix(u.Path, "/agent/ws") + "/agent/stream/" + url.PathEscape(f.ID)
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ws, _, err := websocket.Dial(dctx, u.String(), &websocket.DialOptions{HTTPHeader: a.header()})
	cancel()
	if err != nil {
		a.Log.Warn("opening a stream failed", "error", err)
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 16)
	switch f.Method {
	case "logs":
		err = a.logs(ctx, ws, f.Params)
	case "exec":
		err = a.exec(ctx, ws, f.Params)
	case "deploy":
		err = a.deployLog(ctx, ws, f.Params)
	case "stats":
		err = a.stats(ctx, ws, f.Params)
	default:
		err = fmt.Errorf("unknown stream %q", f.Method)
	}
	if err != nil && ctx.Err() == nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		ws.Write(ctx, websocket.MessageText, b)
	}
	ws.Close(websocket.StatusNormalClosure, "")
}

// wsWriter sends each write as one binary frame.
type wsWriter struct {
	ctx context.Context
	ws  *websocket.Conn
}

func (w wsWriter) Write(b []byte) (int, error) {
	if err := w.ws.Write(w.ctx, websocket.MessageBinary, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (a *Agent) logs(ctx context.Context, ws *websocket.Conn, raw json.RawMessage) error {
	p := struct {
		Container  string
		Tail       int
		Follow     *bool
		Timestamps bool
	}{Tail: 200}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	ctx = ws.CloseRead(ctx) // ends the logs when the browser goes away
	info, err := a.Docker.ContainerInspect(ctx, p.Container, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	rc, err := a.Docker.ContainerLogs(ctx, p.Container, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: p.Follow == nil || *p.Follow, Tail: strconv.Itoa(p.Tail), Timestamps: p.Timestamps,
	})
	if err != nil {
		return err
	}
	defer rc.Close()
	w := wsWriter{ctx, ws}
	if info.Container.Config != nil && info.Container.Config.Tty {
		_, err = io.Copy(w, rc)
	} else {
		_, err = stdcopy.StdCopy(w, w, rc)
	}
	if ctx.Err() != nil {
		return nil // the browser left
	}
	return err
}

// deployLog sends a deploy's log one line per binary frame, and follows it while the deploy runs.
func (a *Agent) deployLog(ctx context.Context, ws *websocket.Conn, raw json.RawMessage) error {
	var p struct {
		Stack, ID string
		Wait      bool // for a deploy about to start: the browser opens this as it asks for one
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	path, live, err := a.Ops.DeployLog(p.Stack, p.ID)
	for i := 0; p.Wait && i < 60 && (err != nil || !live()); i++ {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
		path, live, err = a.Ops.DeployLog(p.Stack, p.ID)
	}
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx = ws.CloseRead(ctx) // ends it when the browser goes away
	r := bufio.NewReader(f)
	var line []byte
	ending := false
	for {
		b, err := r.ReadBytes('\n')
		line = append(line, b...)
		if err == nil {
			if ws.Write(ctx, websocket.MessageBinary, bytes.TrimSuffix(line, []byte("\n"))) != nil {
				return nil
			}
			line = nil
			continue
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
		if ending {
			return nil
		}
		// Lines written just before the deploy ended are read once more, then it is over.
		ending = !live()
		if !ending {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}

// sample is one moment of a container's resource use.
type sample struct {
	CPU      float64 `json:"cpu"` // percent of one core
	Memory   uint64  `json:"memory"`
	MemLimit uint64  `json:"memoryLimit"`
	Rx       uint64  `json:"rx"` // bytes since the container started
	Tx       uint64  `json:"tx"`
}

// sampleOf reads a Docker stats message the way `docker stats` does.
func sampleOf(s *container.StatsResponse) sample {
	out := sample{Memory: s.MemoryStats.Usage, MemLimit: s.MemoryStats.Limit}
	if cache := s.MemoryStats.Stats["inactive_file"]; cache < out.Memory { // page cache the kernel gives back
		out.Memory -= cache
	}
	cpu := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	system := float64(s.CPUStats.SystemUsage) - float64(s.PreCPUStats.SystemUsage)
	if cpu > 0 && system > 0 && s.PreCPUStats.SystemUsage > 0 {
		out.CPU = cpu / system * float64(max(s.CPUStats.OnlineCPUs, 1)) * 100
	}
	for _, n := range s.Networks {
		out.Rx, out.Tx = out.Rx+n.RxBytes, out.Tx+n.TxBytes
	}
	return out
}

// stats sends a container's resource use, one binary frame of JSON about every second.
func (a *Agent) stats(ctx context.Context, ws *websocket.Conn, raw json.RawMessage) error {
	var p struct{ Container string }
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	ctx = ws.CloseRead(ctx) // ends it when the browser goes away
	res, err := a.Docker.ContainerStats(ctx, p.Container, client.ContainerStatsOptions{Stream: true})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	dec := json.NewDecoder(res.Body)
	for {
		var s container.StatsResponse
		if err := dec.Decode(&s); err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		b, err := json.Marshal(sampleOf(&s))
		if err != nil {
			return err
		}
		if ws.Write(ctx, websocket.MessageBinary, b) != nil {
			return nil // the browser left
		}
	}
}

func (a *Agent) exec(ctx context.Context, ws *websocket.Conn, raw json.RawMessage) error {
	var p struct {
		Container string
		Cmd       []string
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	if len(p.Cmd) == 0 {
		p.Cmd = []string{"sh"}
	}
	c, err := a.Ops.ContainerClient(ctx, p.Container)
	if err != nil {
		return err
	}
	defer c.Close()
	ex, err := c.ExecCreate(ctx, p.Container, client.ExecCreateOptions{Cmd: p.Cmd, TTY: true, AttachStdin: true, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return err
	}
	at, err := c.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		return err
	}
	defer at.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		io.Copy(wsWriter{ctx, ws}, at.Reader) // the shell exited
		cancel()
	}()
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			// Docker leaves an exec running when its client goes: interrupt, then end of input, so the
			// shell exits. Apart, because a shell drops input that arrives while it handles the interrupt.
			at.Conn.Write([]byte{3})
			time.Sleep(200 * time.Millisecond)
			at.Conn.Write([]byte{4})
			if errors.Is(ctx.Err(), context.Canceled) || websocket.CloseStatus(err) != -1 {
				return nil
			}
			return err
		}
		if typ == websocket.MessageBinary {
			if _, err := at.Conn.Write(b); err != nil {
				return nil
			}
			continue
		}
		var ctl struct{ Resize []uint }
		if json.Unmarshal(b, &ctl) == nil && len(ctl.Resize) == 2 {
			c.ExecResize(ctx, ex.ID, client.ExecResizeOptions{Width: ctl.Resize[0], Height: ctl.Resize[1]})
		}
	}
}
