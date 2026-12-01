package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/hub"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

const key = "internal-key-internal-key-internal-key"

type fakeOps struct {
	mu    sync.Mutex
	calls []string
	files map[string][]byte
	slow  chan struct{} // holds back a deploy of the stack "slow"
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
func (f *fakeOps) Deploy(_ context.Context, s string, _ map[string][]byte, hash string, o stack.DeployOptions) (*stack.Result, error) {
	f.record("deploy " + s + " " + hash)
	if s == "slow" {
		<-f.slow
	}
	if s == "broken" {
		return nil, errors.New("the plan breaks this host's policy")
	}
	return &stack.Result{ID: "d1", Outcome: "deployed"}, nil
}
func (f *fakeOps) Action(_ context.Context, s, op string) error {
	f.record("action " + s + " " + op)
	return nil
}
func (f *fakeOps) ContainerAction(_ context.Context, id, op string) error {
	f.record("container " + id + " " + op)
	return nil
}
func (f *fakeOps) ContainerClient(context.Context, string) (*client.Client, error) {
	return nil, errors.New("no Docker in unit tests")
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
		{"deploy", `{"stack":"app","planHash":"h"}`, `"outcome":"deployed"`},
		{"deploy.status", `{"stack":"app"}`, `"running":false,"last":{"id":"d1"`},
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
	want := []string{"deploy app h", "action app restart", "container c1 stop"}
	if strings.Join(ops.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls %v", ops.calls)
	}

	// Planning the files on disk: no files at all, not an empty set.
	call(t, srv, "plan", `{"stack":"app"}`)
	if ops.files != nil {
		t.Errorf("plan without files got %v", ops.files)
	}
	if code, body := call(t, srv, "deploy", `{"stack":"broken","planHash":"h"}`); code != 502 || !strings.Contains(body, "policy") {
		t.Errorf("failed deploy: %d %s", code, body)
	}
	if _, body := call(t, srv, "deploy.status", `{"stack":"broken"}`); !strings.Contains(body, `"error":"the plan breaks`) {
		t.Errorf("failed deploy status: %s", body)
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
