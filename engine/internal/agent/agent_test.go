package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/BioHazard786/warpdock/engine/internal/notify"
	"github.com/BioHazard786/warpdock/engine/internal/secrets"
	"github.com/coder/websocket"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/hub"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

const key = "internal-key-internal-key-internal-key"

type fakeOps struct {
	mu    sync.Mutex
	calls []string
	files map[string][]byte
	slow  chan struct{} // holds back a deploy of the stack "slow"
	log   string        // the deploy log DeployLog returns
	live  bool          // whether that deploy still runs
}

func (f *fakeOps) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeOps) Inventory(context.Context) (*stack.Inventory, error) {
	return &stack.Inventory{Stacks: []stack.StackInfo{{Name: "app", Managed: true}}}, nil
}
func (f *fakeOps) Files(s string) (map[string]string, error) {
	return map[string]string{"compose.yaml": "services: {}\n"}, nil
}
func (f *fakeOps) Plan(_ context.Context, s string, files map[string][]byte) (*stack.Plan, error) {
	f.mu.Lock()
	f.files = files
	f.mu.Unlock()
	return &stack.Plan{Stack: s, Hash: "h"}, nil
}
func (f *fakeOps) PlanRestore(_ context.Context, s string, r stack.Restore) (*stack.Plan, error) {
	return &stack.Plan{Stack: s, Hash: "r", Restore: &r}, nil
}
func (f *fakeOps) Deploy(_ context.Context, s string, _ map[string][]byte, hash string, o stack.DeployOptions) (*stack.Result, error) {
	f.record("deploy " + s + " " + hash + " " + o.By)
	if o.Restore != nil {
		f.record(fmt.Sprintf("restore %s %t", o.Restore.ID, o.Restore.Data))
	}
	if o.Proposal != "" {
		f.record("proposal " + o.Proposal)
	}
	if s == "slow" {
		<-f.slow
	}
	if s == "broken" {
		return nil, errors.New("the plan breaks this host's policy")
	}
	return &stack.Result{ID: "d1", Outcome: "deployed"}, nil
}
func (f *fakeOps) History(s string) ([]stack.Entry, error) {
	if s == "old" {
		return []stack.Entry{{ID: "d0", Outcome: "rolled-back", Reason: "x is unhealthy"}}, nil
	}
	return []stack.Entry{}, nil
}
func (f *fakeOps) DeployLog(s, id string) (string, func() bool, error) {
	if f.log == "" {
		return "", nil, errors.New("no deploy output")
	}
	return f.log, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.live }, nil
}
func (f *fakeOps) UpdateState(s string) (*stack.Updates, error) {
	return &stack.Updates{Updates: []stack.Update{{Service: "web", Latest: "sha256:new"}}}, nil
}
func (f *fakeOps) Check(_ context.Context, s string) (*stack.Updates, error) {
	f.record("check " + s)
	return f.UpdateState(s)
}
func (f *fakeOps) Pull(_ context.Context, s string, services []string) error {
	f.record("pull " + s + " " + strings.Join(services, ","))
	return nil
}
func (f *fakeOps) SetUpdatePolicy(s string, p stack.UpdatePolicy) (*stack.Updates, error) {
	f.record(fmt.Sprintf("policy %s %t %s %s", s, p.Auto, p.Window, p.MinAge))
	return f.UpdateState(s)
}
func (f *fakeOps) Action(_ context.Context, s, op string) error {
	f.record("action " + s + " " + op)
	return nil
}
func (f *fakeOps) ContainerAction(_ context.Context, id, op string) error {
	f.record("container " + id + " " + op)
	return nil
}
func (f *fakeOps) PlanProposal(_ context.Context, s, id string) (*stack.Plan, error) {
	f.record("plan proposal " + s + " " + id)
	return &stack.Plan{Stack: s, Hash: "p"}, nil
}
func (f *fakeOps) Proposals(s string) ([]stack.Proposal, error) {
	return []stack.Proposal{{ID: "p1", Source: "git", Commit: "c0ffee"}}, nil
}
func (f *fakeOps) ProposalFiles(s, id string) (*stack.ProposalDetail, error) {
	return &stack.ProposalDetail{Proposal: &stack.Proposal{ID: id}, Files: map[string]string{"compose.yaml": "x"}}, nil
}
func (f *fakeOps) Reject(s, id string) error {
	f.record("reject " + s + " " + id)
	return nil
}
func (f *fakeOps) GitState(s string) (*stack.GitState, error) {
	if s == "plain" {
		return nil, nil
	}
	return &stack.GitState{GitSource: stack.GitSource{URL: "git@example.com:a/b.git"}, PublicKey: "ssh-ed25519 AAAA"}, nil
}
func (f *fakeOps) GitLink(s string, src stack.GitSource) (*stack.GitState, error) {
	f.record(fmt.Sprintf("link %s %s %s %s %s %s", s, src.URL, src.Branch, src.Path, src.Mode, src.Interval))
	return f.GitState(s)
}
func (f *fakeOps) GitCheck(_ context.Context, s string, force bool) (*stack.GitState, error) {
	f.record(fmt.Sprintf("git check %s %t", s, force))
	return f.GitState(s)
}
func (f *fakeOps) Hook(_ context.Context, s, mode string) error {
	f.record("hook " + s + " " + mode)
	return nil
}
func (f *fakeOps) GitUnlink(s string) error {
	f.record("unlink " + s)
	return nil
}
func (f *fakeOps) ContainerClient(context.Context, string) (*client.Client, error) {
	return nil, errors.New("no Docker in unit tests")
}
func (f *fakeOps) FilesRedacted(s string) (map[string]string, error) {
	return map[string]string{".env": "A=" + stack.Hidden + "\n"}, nil
}
func (f *fakeOps) PlanRedacted(_ context.Context, s string, files map[string][]byte, proposal string) (any, error) {
	f.record(fmt.Sprintf("plan redacted %s %d %s", s, len(files), proposal))
	return map[string]string{"hash": "rh"}, nil
}
func (f *fakeOps) ProposalsRedacted(s string) (any, error) {
	return map[string]any{"proposals": []string{"red"}}, nil
}
func (f *fakeOps) ProposalRedacted(s, id string) (any, error) {
	return map[string]string{"id": id}, nil
}
func (f *fakeOps) HistoryRedacted(s string) (any, error) {
	return map[string]any{"deploys": []string{"red"}}, nil
}
func (f *fakeOps) BackupStatus(s string) (*stack.BackupStatus, error) {
	return &stack.BackupStatus{Health: "fresh"}, nil
}
func (f *fakeOps) BackupRedacted(s string) (any, error) { return map[string]any{"health": "red"}, nil }
func (f *fakeOps) StartBackup(s, by string) (*stack.BackupStatus, error) {
	f.record("backup " + s + " " + by)
	return &stack.BackupStatus{Running: "backup"}, nil
}
func (f *fakeOps) Copies(context.Context, string) ([]backup.Copy, error) {
	return []backup.Copy{{Key: "k1", Host: "alpha"}}, nil
}
func (f *fakeOps) StartFetch(s, key string) (*stack.BackupStatus, error) {
	f.record("fetch " + s + " " + key)
	return &stack.BackupStatus{Running: "fetch"}, nil
}
func (f *fakeOps) StartDrill(s string) (*stack.BackupStatus, error) {
	f.record("drill " + s)
	return &stack.BackupStatus{Running: "drill"}, nil
}
func (f *fakeOps) ProposeAPI(s, author string, files map[string][]byte) (*stack.Proposal, error) {
	f.record(fmt.Sprintf("propose %s %s %d", s, author, len(files)))
	return &stack.Proposal{ID: "p2", Source: "api"}, nil
}
func (f *fakeOps) RedactDeploy(s string, _ map[string][]byte, r *stack.Result, err error) (*stack.Result, error) {
	f.record("redact deploy " + s)
	return &stack.Result{ID: "safe"}, err
}
func (f *fakeOps) LogsTail(_ context.Context, s, container string, tail int) ([]string, error) {
	f.record(fmt.Sprintf("tail %s %s %d", s, container, tail))
	return []string{"line"}, nil
}

func setup(t *testing.T, ops Ops) (*hub.Hub, *httptest.Server) {
	t.Helper()
	s := store.Test(t)
	s.AddAgent(t, "org", "one", "wda_one")
	h := hub.New(s, key, "https://panel.example", slog.New(slog.DiscardHandler))
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := &Agent{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/ws", Token: "wda_one", Ops: ops,
		Hello: proto.Hello{Hostname: "box", Docker: "29"}, Info: host.Info{Name: "vps"}, Host: &host.Reader{Disk: "/"}, Log: slog.New(slog.DiscardHandler), MinBackoff: 10 * time.Millisecond}
	go a.Run(ctx)
	waitOnline(t, srv)
	return h, srv
}

func call(t *testing.T, srv *httptest.Server, method, params string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/internal/agents/agent-one/call", strings.NewReader(`{"method":"`+method+`","params":`+params+`}`))
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(b))
}

func waitOnline(t *testing.T, srv *httptest.Server) {
	t.Helper()
	for range 200 {
		req, _ := http.NewRequest("GET", srv.URL+"/internal/agents", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if res, err := http.DefaultClient.Do(req); err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if strings.Contains(string(b), `"hostname":"box"`) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the agent never connected")
}

func TestCalls(t *testing.T) {
	ops := &fakeOps{}
	_, srv := setup(t, ops)
	for _, c := range []struct{ method, params, want string }{
		{"inventory", `{}`, `"name":"app"`},
		{"host", `{}`, `"name":"vps"`},
		{"host", `{}`, `"docker":"29"`},
		{"files", `{"stack":"app"}`, `{"result":{"files":{"compose.yaml":"services: {}\n"}}}`},
		{"plan", `{"stack":"app","files":{"compose.yaml":"x"}}`, `"hash":"h"`},
		{"plan", `{"stack":"app","restore":{"id":"d0","data":true}}`, `"restore":{"id":"d0","data":true}`},
		{"deploy", `{"stack":"app","planHash":"h","by":"u1"}`, `"outcome":"deployed"`},
		{"deploy.status", `{"stack":"app"}`, `"running":false,"last":{"id":"d1"`},
		{"deploy.status", `{"stack":"old"}`, `"last":{"id":"d0","outcome":"rolled-back","reason":"x is unhealthy"}`},
		{"history", `{"stack":"old"}`, `{"result":{"deploys":[{"id":"d0"`},
		{"action", `{"stack":"app","op":"restart"}`, `{"result":{}}`},
		{"container", `{"container":"c1","op":"stop"}`, `{"result":{}}`},
	} {
		code, body := call(t, srv, c.method, c.params)
		if code != 200 || !strings.Contains(strings.ReplaceAll(body, `\n`, "\n"), strings.ReplaceAll(c.want, `\n`, "\n")) {
			t.Errorf("%s: %d %s", c.method, code, body)
		}
	}
	if string(ops.files["compose.yaml"]) != "x" {
		t.Errorf("plan files: %v", ops.files)
	}
	want := []string{"deploy app h u1", "action app restart", "container c1 stop"}
	if strings.Join(ops.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls %v", ops.calls)
	}

	// Planning the files on disk: no files at all, not an empty set.
	call(t, srv, "plan", `{"stack":"app"}`)
	if ops.files != nil {
		t.Errorf("plan without files got %v", ops.files)
	}
	for _, c := range [][3]string{
		{"updates", `{"stack":"app"}`, ""},
		{"updates.check", `{"stack":"app"}`, "check app"},
		{"updates.pull", `{"stack":"app","services":["web"]}`, "pull app web"},
		{"updates.policy", `{"stack":"app","policy":{"auto":true,"window":"03:00-05:00","minAge":"24h"}}`, "policy app true 03:00-05:00 24h"},
	} {
		code, body := call(t, srv, c[0], c[1])
		if code != 200 || !strings.Contains(body, `"latest":"sha256:new"`) || (c[2] != "" && ops.calls[len(ops.calls)-1] != c[2]) {
			t.Errorf("%s: %d %s %v", c[0], code, body, ops.calls)
		}
	}
	for _, c := range [][2]string{{"updates.pull", `{"stack":"app"}`}, {"updates.policy", `{"stack":"app"}`}} {
		if code, _ := call(t, srv, c[0], c[1]); code != 502 {
			t.Errorf("%s without its parameter: %d", c[0], code)
		}
	}
	if code, _ := call(t, srv, "plan", `{"stack":"app","restore":{"id":"d0"},"files":{}}`); code != 502 {
		t.Errorf("a restore with files: %d", code)
	}
	call(t, srv, "deploy", `{"stack":"app","planHash":"r","restore":{"id":"d0","data":true}}`)
	if got := ops.calls[len(ops.calls)-1]; got != "restore d0 true" {
		t.Errorf("restore not passed on: %v", ops.calls)
	}
	for _, c := range [][3]string{
		{"proposals", `{"stack":"app"}`, `{"result":{"proposals":[{"id":"p1","source":"git","commit":"c0ffee"`},
		{"proposal", `{"stack":"app","id":"p1"}`, `"files":{"compose.yaml":"x"}`},
		{"proposals.reject", `{"stack":"app","id":"p1"}`, `{"result":{}}`},
		{"plan", `{"stack":"app","proposal":"p1"}`, `"hash":"p"`},
		{"deploy", `{"stack":"app","planHash":"p","proposal":"p1"}`, `"outcome":"deployed"`},
	} {
		if code, body := call(t, srv, c[0], c[1]); code != 200 || !strings.Contains(body, c[2]) {
			t.Errorf("%s: %d %s", c[0], code, body)
		}
	}
	if got := strings.Join(ops.calls[len(ops.calls)-4:], "|"); got != "reject app p1|plan proposal app p1|deploy app p |proposal p1" {
		t.Errorf("proposal calls: %s", got)
	}
	for _, c := range [][3]string{
		{"git", `{"stack":"app"}`, `"publicKey":"ssh-ed25519 AAAA"`},
		{"git", `{"stack":"plain"}`, `{"result":null}`},
		{"git.link", `{"stack":"app","url":"git@example.com:a/b.git","branch":"main","path":"deploy","mode":"auto","interval":"10m"}`, `"url":"git@example.com:a/b.git"`},
		{"git.check", `{"stack":"app"}`, `"publicKey"`},
		{"git.unlink", `{"stack":"app"}`, `{"result":{}}`},
	} {
		if code, body := call(t, srv, c[0], c[1]); code != 200 || !strings.Contains(body, c[2]) {
			t.Errorf("%s: %d %s", c[0], code, body)
		}
	}
	if got := strings.Join(ops.calls[len(ops.calls)-3:], "|"); got != "link app git@example.com:a/b.git main deploy auto 10m|git check app true|unlink app" {
		t.Errorf("git calls: %s", got)
	}
	if code, body := call(t, srv, "hook", `{"stack":"app","mode":"auto"}`); code != 200 || ops.calls[len(ops.calls)-1] != "hook app auto" {
		t.Errorf("hook: %d %s", code, body)
	}
	for _, params := range []string{`{"stack":"app","proposal":"p1","files":{}}`, `{"stack":"app","proposal":"p1","restore":{"id":"d0"}}`} {
		if code, _ := call(t, srv, "plan", params); code != 502 {
			t.Errorf("plan %s: %d", params, code)
		}
	}
	for _, m := range []string{"proposal", "proposals.reject"} {
		if code, _ := call(t, srv, m, `{"stack":"app"}`); code != 502 {
			t.Errorf("%s without an id: %d", m, code)
		}
	}
	if code, body := call(t, srv, "deploy", `{"stack":"broken","planHash":"h"}`); code != 502 || !strings.Contains(body, "policy") {
		t.Errorf("failed deploy: %d %s", code, body)
	}
	if _, body := call(t, srv, "deploy.status", `{"stack":"broken"}`); !strings.Contains(body, `"error":"the plan breaks`) {
		t.Errorf("failed deploy status: %s", body)
	}
	// What API keys call.
	for _, c := range [][3]string{
		{"backups", `{"stack":"app"}`, `"health":"fresh"`},
		{"backups.redacted", `{"stack":"app"}`, `"health":"red"`},
		{"backups.run", `{"stack":"app","by":"u1"}`, `"running":"backup"`},
		{"backups.copies", `{"stack":"app"}`, `"key":"k1"`},
		{"backups.fetch", `{"stack":"app","key":"k1"}`, `"running":"fetch"`},
		{"drill", `{"stack":"app"}`, `"running":"drill"`},
		{"files.redacted", `{"stack":"app"}`, `__warpdock_hidden__`},
		{"plan.redacted", `{"stack":"app","files":{"compose.yaml":"x"}}`, `"hash":"rh"`},
		{"proposals.redacted", `{"stack":"app"}`, `"proposals":["red"]`},
		{"proposal.redacted", `{"stack":"app","id":"p1"}`, `"id":"p1"`},
		{"history.redacted", `{"stack":"app"}`, `"deploys":["red"]`},
		{"proposals.create", `{"stack":"app","author":"a · k","files":{"compose.yaml":"x"}}`, `"source":"api"`},
		{"logs.tail", `{"stack":"app","container":"c1","tail":5}`, `{"result":{"lines":["line"]}}`},
	} {
		if code, body := call(t, srv, c[0], c[1]); code != 200 || !strings.Contains(body, c[2]) {
			t.Errorf("%s: %d %s", c[0], code, body)
		}
	}
	if got := strings.Join(ops.calls[len(ops.calls)-3:], "|"); got != "plan redacted app 1 |propose app a · k 1|tail app c1 5" {
		t.Errorf("key calls: %s", got)
	}
	if code, body := call(t, srv, "deploy.redacted", `{"stack":"app","planHash":"h","by":"u1"}`); code != 200 || !strings.Contains(body, `"id":"safe"`) {
		t.Errorf("deploy.redacted: %d %s", code, body)
	}
	for _, params := range []string{`{"stack":"app","restore":{"id":"d0"}}`, `{"stack":"app","files":{"a":"__warpdock_hidden__"}}`} {
		if code, _ := call(t, srv, "deploy.redacted", params); code != 502 {
			t.Errorf("deploy.redacted %s: %d", params, code)
		}
	}
	for _, params := range []string{`{"stack":"app","restore":{"id":"d0"}}`, `{"stack":"app","proposal":"p1","files":{}}`} {
		if code, _ := call(t, srv, "plan.redacted", params); code != 502 {
			t.Errorf("plan.redacted %s: %d", params, code)
		}
	}
	for _, c := range [][2]string{{"explode", `{}`}, {"files", `{"stack":1}`}} {
		if code, _ := call(t, srv, c[0], c[1]); code != 502 {
			t.Errorf("%s %s: %d", c[0], c[1], code)
		}
	}
}

func TestSecondDeployDoesNotOverwriteTheStatus(t *testing.T) {
	ops := &fakeOps{slow: make(chan struct{})}
	_, srv := setup(t, ops)
	done := make(chan struct{})
	go func() {
		defer close(done)
		call(t, srv, "deploy", `{"stack":"slow","planHash":"h"}`)
	}()
	status := func() string { _, body := call(t, srv, "deploy.status", `{"stack":"slow"}`); return body }
	for range 100 {
		if strings.Contains(status(), `"running":true`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := call(t, srv, "deploy", `{"stack":"slow","planHash":"h"}`); code != 502 {
		t.Errorf("second deploy: %d", code)
	}
	if got := status(); !strings.Contains(got, `"running":true`) {
		t.Errorf("status: %s", got)
	}
	close(ops.slow)
	<-done
	if got := status(); !strings.Contains(got, `"outcome":"deployed"`) {
		t.Errorf("status after: %s", got)
	}
}

func TestReconnects(t *testing.T) {
	h, srv := setup(t, &fakeOps{})
	h.Close() // drops every agent connection
	time.Sleep(50 * time.Millisecond)
	waitOnline(t, srv)
	if code, _ := call(t, srv, "inventory", `{}`); code != 200 {
		t.Fatalf("after reconnecting: %d", code)
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"wss://dock.example.com/agent/ws":   true,
		"ws://localhost:8080/agent/ws":      true,
		"ws://127.0.0.1:8080/agent/ws":      true,
		"ws://[::1]:8080/agent/ws":          true,
		"ws://hub:8080/agent/ws":            true, // a Compose service on this host
		"ws://dock.example.com/agent/ws":    false,
		"ws://10.0.0.5/agent/ws":            false,
		"https://dock.example.com/agent/ws": false,
		"wss://dock.example.com/":           false,
	} {
		if err := CheckURL(raw); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// streamOf opens a browser stream through the hub, as the dashboard does.
func streamOf(t *testing.T, srv *httptest.Server, method, params string) *websocket.Conn {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/internal/streams", strings.NewReader(`{"agent":"agent-one","method":"`+method+`","params":`+params+`}`))
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var tk struct{ Ticket string }
	json.NewDecoder(res.Body).Decode(&tk)
	res.Body.Close()
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/stream?ticket="+tk.Ticket,
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://panel.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// A deploy's log arrives line by line, follows the deploy while it runs, and ends with it.
func TestDeployLogStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	os.WriteFile(path, []byte(`{"msg":"one"}`+"\n"+`{"msg":"two"}`+"\n"), 0o600)
	ops := &fakeOps{log: path, live: true}
	_, srv := setup(t, ops)
	ws := streamOf(t, srv, "deploy", `{"stack":"app"}`)
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next := func() string {
		typ, b, err := ws.Read(ctx)
		if err != nil || typ != websocket.MessageBinary {
			t.Fatalf("read: %v %v", typ, err)
		}
		return string(b)
	}
	if a, b := next(), next(); a != `{"msg":"one"}` || b != `{"msg":"two"}` {
		t.Fatalf("%s %s", a, b)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"msg":"three"}` + "\n")
	f.Close()
	ops.mu.Lock()
	ops.live = false
	ops.mu.Unlock()
	if c := next(); c != `{"msg":"three"}` {
		t.Fatalf("a line written while it ran: %s", c)
	}
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("the stream outlived the deploy: %v", err)
	}

	ops.log = ""
	bad := streamOf(t, srv, "deploy", `{"stack":"app"}`)
	defer bad.CloseNow()
	if typ, b, err := bad.Read(ctx); err != nil || typ != websocket.MessageText || !strings.Contains(string(b), "no deploy output") {
		t.Errorf("no log: %v %s %v", typ, b, err)
	}
}

// An event made while the hub is away reaches it once connected; each is stored and sent once,
// however often the agent resends it.
func TestEventsReachTheHubOnce(t *testing.T) {
	s := store.Test(t)
	s.AddAgent(t, "org", "one", "wda_one")
	var hooks atomic.Int32
	webhook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hooks.Add(1) }))
	t.Cleanup(webhook.Close)
	box := secrets.New(key)
	sealed, _ := box.Seal(`{"url":"` + webhook.URL + `"}`)
	s.DB.Exec(`INSERT INTO channels (id, organization_id, name, type, config, secret, created_at) VALUES ('c1', 'org', 'ops', 'webhook', '{}', ?, 0)`, sealed)
	h := hub.New(s, key, "https://panel.example", slog.New(slog.DiscardHandler))
	h.Notify = &notify.Sender{Secrets: box, HTTP: webhook.Client()}
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)

	outbox := t.TempDir()
	a := &Agent{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/ws", Token: "wda_one", Ops: &fakeOps{}, Outbox: outbox,
		Hello: proto.Hello{Hostname: "box"}, Log: slog.New(slog.DiscardHandler), MinBackoff: 10 * time.Millisecond}
	first := proto.Event{ID: "e1", Kind: "deploy.rolled-back", Stack: "web", Text: "A deploy of web was rolled back: x"}
	a.Emit(first) // no hub yet: kept on disk
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.Run(ctx)
	waitOnline(t, srv)

	rows := func() int {
		var n int
		s.DB.QueryRow(`SELECT count(*) FROM events WHERE organization_id = 'org' AND agent_id = 'agent-one'`).Scan(&n)
		return n
	}
	queued := func() int { f, _ := filepath.Glob(filepath.Join(outbox, "*.json")); return len(f) }
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for range 200 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: %d rows, %d queued, %d webhooks", what, rows(), queued(), hooks.Load())
	}
	eventually("the queued event arrives", func() bool { return rows() == 1 && queued() == 0 && hooks.Load() == 1 })
	a.Emit(proto.Event{Kind: "container.unhealthy", Stack: "web", Text: "web-app-1 turned unhealthy"})
	eventually("a live event arrives", func() bool { return rows() == 2 && queued() == 0 && hooks.Load() == 2 })

	// The ack got lost: the agent sends it again after reconnecting. Stored and sent once.
	a.queue(first)
	h.Close()
	eventually("resent and acknowledged again", func() bool { return queued() == 0 })
	time.Sleep(50 * time.Millisecond)
	if rows() != 2 || hooks.Load() != 2 {
		t.Errorf("a resent event counted twice: %d rows, %d webhooks", rows(), hooks.Load())
	}
	var text, stack string
	s.DB.QueryRow(`SELECT text, stack FROM events WHERE id = 'agent-one/e1'`).Scan(&text, &stack)
	if text != first.Text || stack != "web" {
		t.Errorf("stored %q %q", text, stack)
	}
}
