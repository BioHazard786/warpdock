//go:build docker

// Hub, agent, stack manager and guard together against real Docker:
// go test -tags docker ./internal/agent/
package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/hub"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

const compose = `services:
  app:
    image: busybox:1.37
    command: ["sh", "-c", "echo ready-to-serve; sleep 600"]
`

func TestEndToEnd(t *testing.T) {
	stacks := t.TempDir()
	g, err := guard.New("/var/run/docker.sock", &policy.File{Mode: "manage"}, stacks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	look, _ := g.Client("")
	m := &stack.Manager{Guard: g, StacksDir: stacks, DataDir: t.TempDir(), Window: 2 * time.Second}

	s := store.Test(t)
	s.AddAgent(t, "org", "one", "wda_one")
	h := hub.New(s, key, "https://panel.example", slog.New(slog.DiscardHandler))
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &Agent{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/ws", Token: "wda_one", Ops: m, Docker: look,
		Hello: proto.Hello{Hostname: "box"}, Log: slog.New(slog.DiscardHandler)}
	go a.Run(ctx)
	waitOnline(t, srv)
	t.Cleanup(func() {
		if err := m.Action(context.Background(), "wd-e2e", "down"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	exec.Command("docker", "run", "-d", "--name", "wd-e2e-loose", "busybox:1.37", "sleep", "600").Run()
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "wd-e2e-loose").Run() })

	files, _ := json.Marshal(map[string]string{"compose.yaml": compose})
	code, body := call(t, srv, "plan", `{"stack":"wd-e2e","files":`+string(files)+`}`)
	var plan struct{ Result stack.Plan }
	if code != 200 || json.Unmarshal([]byte(body), &plan) != nil {
		t.Fatalf("plan: %d %s", code, body)
	}
	if code, body := call(t, srv, "deploy", `{"stack":"wd-e2e","files":`+string(files)+`,"planHash":"`+plan.Result.Hash+`"}`); code != 200 || !strings.Contains(body, `"outcome":"deployed"`) {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if _, body := call(t, srv, "inventory", `{}`); !strings.Contains(body, `"name":"wd-e2e","managed":true`) {
		t.Fatalf("inventory: %s", body)
	}

	logs := open(t, srv, "logs", `{"container":"wd-e2e-app-1"}`)
	if out := readUntil(t, logs, "ready-to-serve"); !strings.Contains(out, "ready-to-serve") {
		t.Fatalf("logs: %q", out)
	}
	logs.Close(websocket.StatusNormalClosure, "")

	logs = open(t, srv, "logs", `{"container":"wd-e2e-app-1","timestamps":true}`)
	if out := readUntil(t, logs, "ready-to-serve"); !regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT[\d:.]+Z ready-to-serve`).MatchString(out) {
		t.Fatalf("logs with timestamps: %q", out)
	}
	logs.Close(websocket.StatusNormalClosure, "")

	sh := open(t, srv, "exec", `{"container":"wd-e2e-app-1"}`)
	sh.Write(ctx, websocket.MessageText, []byte(`{"resize":[100,30]}`))
	sh.Write(ctx, websocket.MessageBinary, []byte("echo $((6*7))-from-the-shell\n"))
	if out := readUntil(t, sh, "42-from-the-shell"); !strings.Contains(out, "42-from-the-shell") {
		t.Fatalf("exec: %q", out)
	}
	sh.Write(ctx, websocket.MessageBinary, []byte("sleep 300\n")) // busy in the foreground when the browser leaves
	time.Sleep(300 * time.Millisecond)
	sh.Close(websocket.StatusNormalClosure, "")
	for i := 0; ; i++ {
		out, err := exec.Command("docker", "exec", "wd-e2e-app-1", "ps", "-o", "args").Output()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), "\nsh\n") && !strings.Contains(string(out), "sleep 300") {
			break
		}
		if i == 20 {
			t.Fatalf("the shell outlived its browser:\n%s", out)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// A container no stack owns is read-only: the agent refuses a shell into it.
	loose := open(t, srv, "exec", `{"container":"wd-e2e-loose"}`)
	if out := readUntil(t, loose, "error"); !strings.Contains(out, "read-only") {
		t.Fatalf("shell into a loose container: %q", out)
	}
}

func open(t *testing.T, srv *httptest.Server, method, params string) *websocket.Conn {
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

// readUntil collects frames until one contains want, the stream ends or 10 s pass.
func readUntil(t *testing.T, ws *websocket.Conn, want string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out strings.Builder
	for !strings.Contains(out.String(), want) {
		_, b, err := ws.Read(ctx)
		if err != nil {
			break
		}
		out.Write(b)
	}
	return out.String()
}
