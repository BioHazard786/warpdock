package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BioHazard786/warpdock/engine/internal/proto"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

type request struct{ method, path, body string }

// panel is a fake of the panel's API: answers by "METHOD path" and records what was asked.
type panel struct {
	version string // what the panel says it is, in X-Warpdock-Version
	answers map[string]string
	got     []request
	url     string
}

func newPanel(t *testing.T, answers map[string]string) *panel {
	p := &panel{answers: answers}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.version != "" {
			w.Header().Set("X-Warpdock-Version", p.version)
		}
		if r.Header.Get("Authorization") != "Bearer wdk_test" {
			http.Error(w, `{"error":"no key"}`, 401)
			return
		}
		path := strings.TrimPrefix(r.URL.RequestURI(), "/api/v1/")
		if path == "stacks" {
			io.WriteString(w, `{"hosts":[{"id":"h1","name":"prod","error":null,"stacks":[{"name":"web","containers":[{"state":"running"}]}]}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		p.got = append(p.got, request{r.Method, path, string(b)})
		answer, ok := p.answers[r.Method+" "+path]
		if !ok {
			http.Error(w, `{"error":"No such endpoint."}`, 404)
			return
		}
		io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

func (p *panel) run(args ...string) (code int, out string) {
	env := map[string]string{"WARPDOCK_URL": p.url, "WARPDOCK_API_KEY": "wdk_test"}
	var b strings.Builder
	code = Run(context.Background(), args, func(k string) string { return env[k] }, &b, &b)
	return code, b.String()
}

func dirWith(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMarker(t *testing.T) {
	if hidden != stack.Hidden {
		t.Fatalf("the CLI looks for %q, the agent writes %q", hidden, stack.Hidden)
	}
}

func TestAddress(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://dock.example.com": true, "http://localhost:3000": true, "http://127.0.0.1:3000": true,
		"http://[::1]:3000": true, "http://dock.example.com": false, "http://localhost.evil.com": false,
		"dock.example.com": false, "": false,
	} {
		_, err := newClient(func(k string) string {
			return map[string]string{"WARPDOCK_URL": address, "WARPDOCK_API_KEY": "wdk_test"}[k]
		})
		if (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}

func TestRedirectKeepsTheKey(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer srv.Close()
	p := &panel{url: srv.URL}
	if code, out := p.run("stacks"); code != 1 || !strings.Contains(out, "redirect") || asked {
		t.Fatalf("%d %s asked=%v", code, out, asked)
	}
}

func TestDeploy(t *testing.T) {
	const plan, deploy = "POST stacks/h1/web/plan", "POST stacks/h1/web/deploy"
	for _, c := range []struct {
		name, plan, deploy string
		code, requests     int
		says               string
	}{
		{"deployed", `{"hash":"abc"}`, `{"id":"d1","outcome":"deployed"}`, 0, 2, "deployed"},
		{"rolled back", `{"hash":"abc"}`, `{"id":"d1","outcome":"rolled-back","reason":"unhealthy"}`, 1, 2, "unhealthy"},
		{"interrupted", `{"hash":"abc"}`, `{"id":"d1","outcome":"interrupted"}`, 1, 2, "interrupted"},
		{"violation", `{"hash":"abc","violations":[{"rule":"privileged","detail":"not allowed"}]}`, ``, 1, 1, "privileged"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPanel(t, map[string]string{plan: c.plan, deploy: c.deploy})
			code, out := p.run("deploy", "prod/web", dirWith(t, map[string]string{"compose.yaml": "services: {}"}))
			if code != c.code || len(p.got) != c.requests || !strings.Contains(out, c.says) {
				t.Fatalf("code %d, requests %v, output:\n%s", code, p.got, out)
			}
			if c.requests == 2 {
				var sent struct {
					PlanHash string            `json:"planHash"`
					Files    map[string]string `json:"files"`
				}
				json.Unmarshal([]byte(p.got[1].body), &sent)
				if sent.PlanHash != "abc" || sent.Files["compose.yaml"] != "services: {}" {
					t.Fatalf("deployed %s", p.got[1].body)
				}
			}
		})
	}
}

func TestRefusedDeployIsNotCalledRunning(t *testing.T) {
	p := newPanel(t, map[string]string{"POST stacks/h1/web/plan": `{"hash":"abc"}`}) // the deploy answers 404
	if code, out := p.run("deploy", "prod/web"); code != 1 || strings.Contains(out, "had started") {
		t.Fatalf("%d\n%s", code, out)
	}
}

func TestPlanWhatTheHostHas(t *testing.T) {
	p := newPanel(t, map[string]string{"POST stacks/h1/web/plan": `{"hash":"abc","changes":[{"kind":"update","service":"api"}]}`})
	if code, out := p.run("plan", "h1/web"); code != 0 || !strings.Contains(out, "api") || p.got[0].body != "{}" {
		t.Fatalf("%d %v\n%s", code, p.got, out)
	}
}

func TestWhatIsSent(t *testing.T) {
	outside := dirWith(t, map[string]string{"id_rsa": "private"})
	dir := dirWith(t, map[string]string{
		"compose.yaml": "services: {}", "conf/app.ini": "a=1", ".env": "A=1", "prod.env": "B=2",
		".git/config": "git", "logo.png": "\x89PNG\x00\xff",
	})
	if err := os.Symlink(filepath.Join(outside, "id_rsa"), filepath.Join(dir, "key")); err != nil {
		t.Fatal(err)
	}
	p := newPanel(t, map[string]string{"POST stacks/h1/web/proposals": `{"id":"p1"}`})
	code, out := p.run("propose", "prod/web", dir)
	if code != 0 || !strings.Contains(out, "p1") {
		t.Fatalf("%d\n%s", code, out)
	}
	if want := `{"files":{"compose.yaml":"services: {}","conf/app.ini":"a=1"}}`; p.got[0].body != want {
		t.Fatalf("sent %s", p.got[0].body)
	}
}

func TestMarkerIsNotSent(t *testing.T) {
	p := newPanel(t, nil)
	dir := dirWith(t, map[string]string{"compose.yaml": "password: " + hidden})
	for _, command := range []string{"plan", "propose", "deploy"} {
		if code, out := p.run(command, "prod/web", dir); code != 1 || !strings.Contains(out, "compose.yaml") || len(p.got) != 0 {
			t.Fatalf("%s: %d %v\n%s", command, code, p.got, out)
		}
	}
}

func TestPull(t *testing.T) {
	p := newPanel(t, map[string]string{"GET stacks/h1/web/files": `{"files":{"compose.yaml":"services: {}","conf/app.ini":"a=1",".env":"A=__warpdock_hidden__\n"}}`})
	dir := filepath.Join(t.TempDir(), "web")
	if code, out := p.run("pull", "prod/web", dir); code != 0 || !strings.Contains(out, ".env") {
		t.Fatalf("%d\n%s", code, out)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "conf/app.ini")); err != nil || string(b) != "a=1" {
		t.Fatalf("%s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Fatal("wrote a file of hidden values")
	}
	if code, out := p.run("pull", "prod/web", dir); code != 1 || !strings.Contains(out, "not empty") {
		t.Fatalf("pulled over local files: %d\n%s", code, out)
	}
}

func TestPullStaysInItsFolder(t *testing.T) {
	p := newPanel(t, map[string]string{"GET stacks/h1/web/files": `{"files":{"../escaped":"x"}}`})
	parent := t.TempDir()
	if code, out := p.run("pull", "prod/web", filepath.Join(parent, "web")); code != 1 {
		t.Fatalf("%d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped")); !os.IsNotExist(err) {
		t.Fatal("wrote outside the folder")
	}
}

func TestHistoryAndLogs(t *testing.T) {
	p := newPanel(t, map[string]string{
		"GET stacks/h1/web/history":                   `{"deploys":[{"id":"d1","outcome":"deployed","by":"Ana"}]}`,
		"GET stacks/h1/web/logs?container=api&tail=5": `{"lines":["ready"]}`,
	})
	if code, out := p.run("history", "prod/web"); code != 0 || !strings.Contains(out, "Ana") {
		t.Fatalf("%d\n%s", code, out)
	}
	if code, out := p.run("logs", "prod/web", "api", "5"); code != 0 || out != "ready\n" {
		t.Fatalf("%d\n%s", code, out)
	}
}

func TestBackups(t *testing.T) {
	p := newPanel(t, map[string]string{
		"GET stacks/h1/web/backups": `{"configured":true,"health":"fresh","destination":"s3","lockDays":30,"lastCopy":"2026-12-16T02:10:00Z","drill":{"at":"2026-12-15T02:30:00Z","ok":true}}`,
	})
	code, out := p.run("backups", "prod/web")
	for _, want := range []string{"fresh", "s3, locked for 30 days", "2026-12-16T02:10:00Z", "never", "passed 2026-12-15T02:30:00Z"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("%d, want %q in\n%s", code, want, out)
		}
	}
}

func TestExitCodes(t *testing.T) {
	p := newPanel(t, nil)
	for args, want := range map[string]int{"": 2, "nonsense": 2, "propose prod/web": 2, "history other/web": 1, "history prod/web": 1} {
		if code, out := p.run(strings.Fields(args)...); code != want {
			t.Errorf("%q: exit %d, want %d\n%s", args, code, want, out)
		}
	}
}

func TestMCP(t *testing.T) {
	p := newPanel(t, map[string]string{"POST stacks/h1/web/proposals": `{"id":"p1"}`})
	c, err := newClient(func(k string) string {
		return map[string]string{"WARPDOCK_URL": p.url, "WARPDOCK_API_KEY": "wdk_test"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newMCP(c).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	// Exactly these: no deploy tool, a person approves in the panel.
	if want := []string{"backup_status", "history", "list_stacks", "logs", "plan", "propose", "read_files"}; !slices.Equal(names, want) {
		t.Fatalf("tools: %v", names)
	}

	propose := func(content string) (bool, string) {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "propose", Arguments: map[string]any{
			"stack": "prod/web", "files": map[string]string{"compose.yaml": content},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return res.IsError, res.Content[0].(*mcp.TextContent).Text
	}
	if failed, text := propose("password: " + hidden); !failed || len(p.got) != 0 {
		t.Fatalf("sent a hidden value: %v %s", p.got, text)
	}
	if failed, text := propose("services: {}"); failed || !strings.Contains(text, "p1") {
		t.Fatalf("propose: %s", text)
	}
}

// A CLI newer than the panel, or more than a minor release older, says so once and still does the work.
func TestVersionNotice(t *testing.T) {
	old := proto.Version
	proto.Version = "v0.6.0"
	t.Cleanup(func() { proto.Version = old })
	for _, c := range []struct{ panel, says string }{
		{"v0.9.0", "older than the panel (v0.9.0)"},
		{"v0.2.0", "newer than the panel (v0.2.0)"},
		{"v0.6.1", ""},
		{"v0.5.0", "newer than the panel (v0.5.0)"},
		{"v0.7.0", ""},
		{"", ""},
		{"dev", ""},
	} {
		p := newPanel(t, nil)
		p.version = c.panel
		code, out := p.run("stacks")
		if code != 0 || !strings.Contains(out, "prod") {
			t.Fatalf("panel %q: code %d, output:\n%s", c.panel, code, out)
		}
		if got := strings.Count(out, "warpdock v0.6.0 is"); (c.says == "") != (got == 0) || got > 1 || !strings.Contains(out, c.says) {
			t.Errorf("panel %q: notice %d times, want %q in:\n%s", c.panel, got, c.says, out)
		}
	}
}
