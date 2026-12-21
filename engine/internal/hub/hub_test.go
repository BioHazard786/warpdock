package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/BioHazard786/warpdock/engine/internal/notify"
	"github.com/BioHazard786/warpdock/engine/internal/secrets"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

const key = "internal-key-internal-key-internal-key"

func setup(t *testing.T) (*Hub, *httptest.Server, *store.Store) {
	t.Helper()
	s := store.Test(t)
	s.AddAgent(t, "org", "one", "wda_one")
	s.AddAgent(t, "org", "two", "wda_two")
	h := New(s, key, "https://panel.example", slog.New(slog.DiscardHandler))
	h.TouchEvery, h.StreamWait = 50*time.Millisecond, 500*time.Millisecond
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(srv.Close)
	return h, srv, s
}

func wsURL(srv *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + path
}

func bearer(token string) http.Header { return http.Header{"Authorization": {"Bearer " + token}} }

// agent connects as a fake agent that answers calls with answer and streams with an echo.
func agent(t *testing.T, srv *httptest.Server, token string, answer func(proto.Frame) proto.Frame) *websocket.Conn {
	t.Helper()
	ctx := context.Background()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, "/agent/ws"), &websocket.DialOptions{HTTPHeader: bearer(token)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	wsjson.Write(ctx, ws, proto.Frame{Type: "hello", Hello: &proto.Hello{Version: "test", Hostname: "box-" + token}})
	go func() {
		for {
			var f proto.Frame
			if err := wsjson.Read(ctx, ws, &f); err != nil {
				return
			}
			switch f.Type {
			case "call":
				r := answer(f)
				r.Type, r.ID = "reply", f.ID
				wsjson.Write(ctx, ws, r)
			case "stream":
				go echoStream(srv, token, f.ID)
			}
		}
	}()
	waitFor(t, func() bool {
		_, body := internal(t, srv, "GET", "/internal/agents", "")
		return strings.Contains(body, "box-"+token)
	})
	return ws
}

func echoStream(srv *httptest.Server, token, id string) {
	ctx := context.Background()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, "/agent/stream/"+id), &websocket.DialOptions{HTTPHeader: bearer(token)})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		ws.Write(ctx, typ, append([]byte("echo:"), b...))
	}
}

func internal(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestAuth(t *testing.T) {
	_, srv, _ := setup(t)
	if _, res, err := websocket.Dial(context.Background(), wsURL(srv, "/agent/ws"), &websocket.DialOptions{HTTPHeader: bearer("wda_nope")}); err == nil || res.StatusCode != 401 {
		t.Errorf("unknown agent token: %v", err)
	}
	for _, auth := range []string{"", "Bearer wrong", "Bearer " + key + "x"} {
		req, _ := http.NewRequest("GET", srv.URL+"/internal/agents", nil)
		req.Header.Set("Authorization", auth)
		res, _ := http.DefaultClient.Do(req)
		if res.StatusCode != 401 {
			t.Errorf("internal API with %q: %d", auth, res.StatusCode)
		}
	}
}

func TestCall(t *testing.T) {
	_, srv, _ := setup(t)
	agent(t, srv, "wda_one", func(f proto.Frame) proto.Frame {
		if f.Method == "fail" {
			return proto.Frame{Error: "no such stack"}
		}
		return proto.Frame{Result: f.Params}
	})
	if code, body := internal(t, srv, "POST", "/internal/agents/agent-one/call", `{"method":"echo","params":{"stack":"app"}}`); code != 200 || body != `{"result":{"stack":"app"}}`+"\n" {
		t.Errorf("call: %d %s", code, body)
	}
	if code, body := internal(t, srv, "POST", "/internal/agents/agent-one/call", `{"method":"fail"}`); code != 502 || !strings.Contains(body, "no such stack") {
		t.Errorf("refused: %d %s", code, body)
	}
	if code, _ := internal(t, srv, "POST", "/internal/agents/agent-two/call", `{"method":"echo"}`); code != 503 {
		t.Errorf("offline: %d", code)
	}
	if code, _ := internal(t, srv, "POST", "/internal/agents/agent-one/call", `{"method":""}`); code != 400 {
		t.Errorf("no method: %d", code)
	}
}

// A frame over the limit would make the agent drop its connection.
func TestOversizedCallIsRefused(t *testing.T) {
	_, srv, _ := setup(t)
	agent(t, srv, "wda_one", func(f proto.Frame) proto.Frame { return proto.Frame{Result: json.RawMessage(`{}`)} })
	big := `{"method":"plan","params":{"x":"` + strings.Repeat("<", proto.MaxFrame/4) + `"}}` // 6 bytes each once escaped
	if code, body := internal(t, srv, "POST", "/internal/agents/agent-one/call", big); code != 413 {
		t.Errorf("oversized: %d %.100s", code, body)
	}
	if code, _ := internal(t, srv, "POST", "/internal/agents/agent-one/call", `{"method":"plan"}`); code != 200 {
		t.Errorf("the agent was dropped: %d", code)
	}
}

// An agent whose dial completes after the browser gave up must not be left with an open stream.
func TestLateStreamIsClosed(t *testing.T) {
	h, srv, _ := setup(t)
	h.streams["late"] = &waiting{agent: "agent-one", ch: make(chan *websocket.Conn, 1), gone: true}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, "/agent/stream/late"), &websocket.DialOptions{HTTPHeader: bearer("wda_one")})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Errorf("the stream stayed open: %v", err)
	}
}

func TestCallTimeout(t *testing.T) {
	h, srv, _ := setup(t)
	h.CallTimeout = 100 * time.Millisecond
	agent(t, srv, "wda_one", func(f proto.Frame) proto.Frame { time.Sleep(time.Second); return proto.Frame{} })
	if code, _ := internal(t, srv, "POST", "/internal/agents/agent-one/call", `{"method":"deploy"}`); code != 504 {
		t.Errorf("slow agent: %d", code)
	}
}

func TestRevokedAndReplacedConnectionsClose(t *testing.T) {
	_, srv, s := setup(t)
	answer := func(proto.Frame) proto.Frame { return proto.Frame{} }
	first := agent(t, srv, "wda_one", answer)
	agent(t, srv, "wda_one", answer)
	if _, _, err := first.Read(context.Background()); err == nil {
		t.Error("the replaced connection stayed open")
	}
	second := agent(t, srv, "wda_two", answer)
	s.DB.Exec(`DELETE FROM agents WHERE id = 'agent-two'`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		if _, _, err := second.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("a revoked agent stayed connected")
			}
			return
		}
	}
}

func newTicket(t *testing.T, srv *httptest.Server, agent string) string {
	t.Helper()
	code, body := internal(t, srv, "POST", "/internal/streams", `{"agent":"`+agent+`","method":"exec","params":{"container":"x"}}`)
	if code != 200 {
		t.Fatalf("ticket: %d %s", code, body)
	}
	var r struct{ Ticket string }
	json.Unmarshal([]byte(body), &r)
	return r.Ticket
}

func browser(srv *httptest.Server, ticket, origin string) (*websocket.Conn, error) {
	ws, _, err := websocket.Dial(context.Background(), wsURL(srv, "/stream?ticket="+ticket), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	return ws, err
}

func TestStream(t *testing.T) {
	_, srv, _ := setup(t)
	agent(t, srv, "wda_one", func(proto.Frame) proto.Frame { return proto.Frame{} })
	ctx := context.Background()

	if _, err := browser(srv, newTicket(t, srv, "agent-one"), "https://evil.example"); err == nil {
		t.Error("another origin opened a stream")
	}
	tk := newTicket(t, srv, "agent-one")
	ws, err := browser(srv, tk, "https://panel.example")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for _, typ := range []websocket.MessageType{websocket.MessageBinary, websocket.MessageText} {
		ws.Write(ctx, typ, []byte("hi"))
		got, b, err := ws.Read(ctx)
		if err != nil || got != typ || !bytes.Equal(b, []byte("echo:hi")) {
			t.Fatalf("round trip %v: %v %q %v", typ, got, b, err)
		}
	}
	if _, err := browser(srv, tk, "https://panel.example"); err == nil {
		t.Error("a ticket worked twice")
	}
	if _, err := browser(srv, "made-up", "https://panel.example"); err == nil {
		t.Error("a made-up ticket worked")
	}
	if code, _ := internal(t, srv, "POST", "/internal/streams", `{"agent":"agent-two","method":"exec"}`); code != 503 {
		t.Errorf("stream to an offline agent: %d", code)
	}
	if code, _ := internal(t, srv, "POST", "/internal/streams", `{"agent":"agent-one","method":"shell"}`); code != 400 {
		t.Errorf("unknown stream method: %d", code)
	}
}

func TestStreamTicketExpires(t *testing.T) {
	h, srv, _ := setup(t)
	h.TicketTTL = 10 * time.Millisecond
	agent(t, srv, "wda_one", func(proto.Frame) proto.Frame { return proto.Frame{} })
	tk := newTicket(t, srv, "agent-one")
	time.Sleep(50 * time.Millisecond)
	if _, err := browser(srv, tk, "https://panel.example"); err == nil {
		t.Error("an expired ticket worked")
	}
}

func TestOnlyTheAskedAgentOpensAStream(t *testing.T) {
	h, srv, _ := setup(t)
	ctx := context.Background()
	// agent one is asked but never dials back; agent two tries to take its stream.
	one, _, err := websocket.Dial(ctx, wsURL(srv, "/agent/ws"), &websocket.DialOptions{HTTPHeader: bearer("wda_one")})
	if err != nil {
		t.Fatal(err)
	}
	defer one.CloseNow()
	wsjson.Write(ctx, one, proto.Frame{Type: "hello", Hello: &proto.Hello{}})
	waitFor(t, func() bool {
		_, b := internal(t, srv, "GET", "/internal/agents", "")
		return strings.Contains(b, "agent-one")
	})
	streamID := make(chan string, 1)
	go func() {
		for {
			var f proto.Frame
			if wsjson.Read(ctx, one, &f) != nil {
				return
			}
			if f.Type == "stream" {
				streamID <- f.ID
			}
		}
	}()
	go browser(srv, newTicket(t, srv, "agent-one"), "https://panel.example")
	id := <-streamID
	if _, res, err := websocket.Dial(ctx, wsURL(srv, "/agent/stream/"+id), &websocket.DialOptions{HTTPHeader: bearer("wda_two")}); err == nil || res.StatusCode != 403 {
		t.Errorf("another agent took the stream: %v", err)
	}
	if _, res, err := websocket.Dial(ctx, wsURL(srv, "/agent/stream/nope"), &websocket.DialOptions{HTTPHeader: bearer("wda_one")}); err == nil || res.StatusCode != 404 {
		t.Errorf("unknown stream: %v", err)
	}
	_ = h
}

// A host whose agent stays away is reported once, and once more when it is back.
func TestHostOfflineAndBack(t *testing.T) {
	h, srv, s := setup(t)
	h.OfflineAfter = 30 * time.Millisecond
	kinds := func() string {
		rows, _ := s.DB.Query(`SELECT kind FROM events WHERE agent_id = 'agent-one' ORDER BY created_at, kind`)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var k string
			rows.Scan(&k)
			out = append(out, k)
		}
		return strings.Join(out, ",")
	}
	answer := func(proto.Frame) proto.Frame { return proto.Frame{} }
	ws := agent(t, srv, "wda_one", answer)
	ws.CloseNow()
	time.Sleep(150 * time.Millisecond)
	if got := kinds(); got != "host.offline" {
		t.Fatalf("after leaving: %q", got)
	}
	agent(t, srv, "wda_one", answer)
	time.Sleep(50 * time.Millisecond)
	if got := kinds(); got != "host.offline,host.online" {
		t.Errorf("after coming back: %q", got)
	}
	// A quick reconnect is no news, and a removed host is not reported.
	two := agent(t, srv, "wda_two", answer)
	two.CloseNow()
	agent(t, srv, "wda_two", answer).CloseNow()
	s.DB.Exec(`DELETE FROM agents WHERE id = 'agent-two'`)
	time.Sleep(150 * time.Millisecond)
	var n int
	s.DB.QueryRow(`SELECT count(*) FROM events WHERE agent_id = 'agent-two'`).Scan(&n)
	if n != 0 {
		t.Errorf("%d events about a removed host", n)
	}
}

func TestTestChannel(t *testing.T) {
	h, srv, s := setup(t)
	s.DB.Exec(`INSERT INTO channels (id, organization_id, name, type, config, created_at) VALUES ('c1', 'org', 'ops', 'ntfy', '{"server":"https://ntfy.invalid","topic":"x"}', 0)`)
	if code, _ := internal(t, srv, "POST", "/internal/channels/c1/test", ""); code != 503 {
		t.Errorf("without a sender: %d", code)
	}
	h.Notify = &notify.Sender{Secrets: secrets.New(key)}
	if code, body := internal(t, srv, "POST", "/internal/channels/c1/test", ""); code != 502 || !strings.Contains(body, "error") {
		t.Errorf("unreachable channel: %d %s", code, body)
	}
	if code, _ := internal(t, srv, "POST", "/internal/channels/nope/test", ""); code != 404 {
		t.Errorf("unknown channel: %d", code)
	}
}

func TestHook(t *testing.T) {
	_, srv, s := setup(t)
	sealed, _ := secrets.New(key).Seal("hook-secret")
	s.DB.Exec(`INSERT INTO hooks (id, organization_id, agent_id, stack, mode, secret, created_at) VALUES ('hk1', 'org', 'agent-one', 'web', 'auto', ?, 0)`, sealed)
	post := func(id string, body string, h http.Header) int {
		req, _ := http.NewRequest("POST", srv.URL+"/hooks/"+id, strings.NewReader(body))
		for k, v := range h {
			req.Header[k] = v
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	body := `{"ref":"refs/heads/main"}`
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write([]byte(body))
	github := http.Header{"X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(mac.Sum(nil))}}
	if code := post("hk1", body, github); code != 503 {
		t.Errorf("agent offline: %d", code)
	}

	release := make(chan struct{})
	calls := make(chan string, 10)
	agent(t, srv, "wda_one", func(f proto.Frame) proto.Frame {
		calls <- f.Method + " " + string(f.Params)
		<-release
		return proto.Frame{Result: json.RawMessage(`{}`)}
	})
	for name, c := range map[string]struct {
		id, body string
		h        http.Header
		want     int
	}{
		"unknown hook":  {"nope", body, github, 401},
		"bad signature": {"hk1", body, http.Header{"X-Hub-Signature-256": {"sha256=00"}}, 401},
		"no signature":  {"hk1", body, nil, 401},
		"wrong bearer":  {"hk1", body, bearer("nope"), 401},
		"too large":     {"hk1", strings.Repeat("x", 1<<20+1), bearer("hook-secret"), 413},
		"github hmac":   {"hk1", body, github, 202},
		"gitlab token":  {"hk1", body, http.Header{"X-Gitlab-Token": {"hook-secret"}}, 202},
		"bearer":        {"hk1", "", bearer("hook-secret"), 202},
		"body tampered": {"hk1", body + " ", github, 401},
	} {
		if code := post(c.id, c.body, c.h); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	// Three accepted while the first runs: one call now, and one more after it for the rest.
	if got := <-calls; got != `hook {"stack":"web","mode":"auto"}` {
		t.Errorf("call %s", got)
	}
	close(release)
	<-calls
	time.Sleep(100 * time.Millisecond)
	if len(calls) != 0 {
		t.Errorf("%d more calls; hooks in flight should coalesce", len(calls))
	}
	var used int64
	s.DB.QueryRow(`SELECT coalesce(last_used_at, 0) FROM hooks WHERE id = 'hk1'`).Scan(&used)
	if used == 0 {
		t.Error("last_used_at not written")
	}
}

// An API key's calls end in ".redacted" and take as long on the host as the panel's.
func TestTimeoutRedacted(t *testing.T) {
	h := &Hub{}
	for _, m := range []string{"deploy", "plan"} {
		if got, want := h.timeout(m+".redacted"), h.timeout(m); got != want {
			t.Errorf("%s.redacted: %s, want %s", m, got, want)
		}
	}
}

// An agent's version is reported against the hub's and never refused for it.
func TestAgentCompat(t *testing.T) {
	h, srv, _ := setup(t)
	h.Version = "v0.6.0"
	for _, c := range []struct{ token, version, want string }{
		{"wda_one", "v0.4.0", `"compat":"behind"`},
		{"wda_two", "v0.6.1", `"compat":"ok"`},
	} {
		ws, _, err := websocket.Dial(context.Background(), wsURL(srv, "/agent/ws"), &websocket.DialOptions{HTTPHeader: bearer(c.token)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.CloseNow() })
		wsjson.Write(context.Background(), ws, proto.Frame{Type: "hello", Hello: &proto.Hello{Version: c.version, Hostname: "box-" + c.token}})
		waitFor(t, func() bool {
			_, body := internal(t, srv, "GET", "/internal/agents", "")
			return strings.Contains(body, "box-"+c.token+`"`) && strings.Contains(body, c.want)
		})
	}
}
