// Package agent is the per-host side: it dials the hub, answers its calls through the stack
// manager (and so through the guard), and dials streams back for logs and terminals.
// It never accepts connections (protocol/PROTOCOL.md §3, §5).
package agent

import (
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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

// Ops is what the agent does on its host; *stack.Manager in production.
type Ops interface {
	Inventory(ctx context.Context) (*stack.Inventory, error)
	Files(stack string) (map[string]string, error)
	Plan(ctx context.Context, stack string, files map[string][]byte) (*stack.Plan, error)
	Deploy(ctx context.Context, stack string, files map[string][]byte, planHash string, o stack.DeployOptions) (*stack.Result, error)
	Action(ctx context.Context, stack, op string) error
	ContainerAction(ctx context.Context, id, op string) error
	ContainerClient(ctx context.Context, id string) (*client.Client, error)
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

	mu      sync.Mutex
	deploys map[string]deployStatus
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
		}
	}
}

type params struct {
	Stack, Container, Op, PlanHash string
	Files                          map[string]string
	SkipSnapshot                   bool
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
		return a.Ops.Plan(ctx, p.Stack, bytesOf(p.Files))
	case "deploy":
		if !a.startDeploy(p.Stack) {
			return nil, fmt.Errorf("stack %s is already being deployed", p.Stack)
		}
		r, err := a.Ops.Deploy(ctx, p.Stack, bytesOf(p.Files), p.PlanHash, stack.DeployOptions{SkipSnapshot: p.SkipSnapshot})
		st := deployStatus{Last: r}
		if err != nil {
			st.Error = err.Error()
		}
		a.setStatus(p.Stack, st)
		return r, err
	case "deploy.status":
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.deploys[p.Stack], nil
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
