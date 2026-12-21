// Package hub keeps one WebSocket per connected agent, relays the web app's calls to them, and
// pairs browser streams (logs, terminals) with streams the agents dial back
// (protocol/PROTOCOL.md §3–5). It never touches Docker.
package hub

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/BioHazard786/warpdock/engine/internal/notify"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/secrets"
	"github.com/BioHazard786/warpdock/engine/internal/store"
)

const writeTimeout = 10 * time.Second

var (
	errOffline = errors.New("agent not connected")
	errTimeout = errors.New("the agent did not answer in time")
)

type Hub struct {
	TouchEvery  time.Duration // liveness write and ping; default 20s
	CallTimeout time.Duration // overrides the per-method timeouts (tests)
	StreamWait  time.Duration // how long an agent has to dial a stream back; default 10s
	TicketTTL   time.Duration // default 30s
	// Notify delivers events to the workspace's channels; nil stores them without sending.
	Notify       *notify.Sender
	OfflineAfter time.Duration // a host gone this long is reported offline; default 2m
	Version      string        // what agents' versions are compared with; default proto.Version

	store  *store.Store
	key    string
	origin string
	public string // the dashboard's URL, for links in alerts
	log    *slog.Logger
	seq    atomic.Uint64

	mu      sync.Mutex
	conns   map[string]*conn
	tickets map[string]ticket
	streams map[string]*waiting
	offline map[string]bool // agents reported offline, to report them back
	hooks   map[string]bool // hook calls in flight; true when another is queued behind it
}

type conn struct {
	agent store.Agent
	hello proto.Hello
	since time.Time
	ws    *websocket.Conn // safe for concurrent writes
	done  chan struct{}

	mu      sync.Mutex
	pending map[string]chan proto.Frame
}

type ticket struct {
	agent, method string
	params        json.RawMessage
	expires       time.Time
}

type waiting struct {
	agent string
	ch    chan *websocket.Conn
	gone  bool // the browser gave up; guarded by Hub.mu
}

// New returns a hub. publicURL is the dashboard's address; only pages from it may open streams.
func New(s *store.Store, internalKey, publicURL string, log *slog.Logger) *Hub {
	origin := publicURL
	if u, err := url.Parse(publicURL); err == nil {
		origin = u.Scheme + "://" + u.Host
	}
	return &Hub{
		Version: proto.Version, TouchEvery: proto.PingEvery, StreamWait: 10 * time.Second, TicketTTL: 30 * time.Second, OfflineAfter: 2 * time.Minute,
		store: s, key: internalKey, origin: origin, public: strings.TrimRight(publicURL, "/"), log: log,
		conns: map[string]*conn{}, tickets: map[string]ticket{}, streams: map[string]*waiting{}, offline: map[string]bool{}, hooks: map[string]bool{},
	}
}

func (h *Hub) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/ws", h.agentSocket)
	mux.HandleFunc("GET /agent/stream/{id}", h.agentStream)
	mux.HandleFunc("GET /stream", h.browserStream)
	mux.HandleFunc("GET /internal/agents", h.internal(h.listAgents))
	mux.HandleFunc("POST /internal/agents/{id}/call", h.internal(h.call))
	mux.HandleFunc("POST /internal/streams", h.internal(h.newTicket))
	mux.HandleFunc("POST /internal/channels/{id}/test", h.internal(h.testChannel))
	mux.HandleFunc("POST /hooks/{id}", h.hook)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return mux
}

// Close drops every agent; they reconnect with backoff. Hijacked connections are not closed by
// http.Server.Shutdown, so register it with RegisterOnShutdown.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.conns {
		c.ws.CloseNow()
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// authAgent resolves the bearer token of an agent request.
func (h *Hub) authAgent(w http.ResponseWriter, r *http.Request) (store.Agent, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a, err := h.store.AgentByToken(r.Context(), token)
	switch {
	case !ok || token == "" || errors.Is(err, sql.ErrNoRows):
		http.Error(w, "unknown agent token", http.StatusUnauthorized)
		return a, false
	case err != nil:
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return a, false
	}
	return a, true
}

func (h *Hub) internal(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + h.key)
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			fail(w, http.StatusUnauthorized, "bad internal key")
			return
		}
		next(w, r)
	}
}

func (h *Hub) agentSocket(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authAgent(w, r)
	if !ok {
		return
	}
	// Agents are not browsers and authenticate with a bearer token, so Origin is irrelevant.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(proto.MaxFrame)
	ctx := r.Context()
	var hello proto.Frame
	rctx, cancel := context.WithTimeout(ctx, proto.ReadTimeout)
	err = wsjson.Read(rctx, ws, &hello)
	cancel()
	if err != nil || hello.Type != "hello" || hello.Hello == nil {
		ws.Close(websocket.StatusPolicyViolation, "the first frame must be hello")
		return
	}
	c := &conn{agent: a, hello: *hello.Hello, since: time.Now(), ws: ws, done: make(chan struct{}), pending: map[string]chan proto.Frame{}}
	h.mu.Lock()
	if old := h.conns[a.ID]; old != nil {
		old.ws.CloseNow() // the same agent reconnected; keep the newest connection
	}
	h.conns[a.ID] = c
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		gone := h.conns[a.ID] == c // not replaced by a newer connection
		if gone {
			delete(h.conns, a.ID)
		}
		h.mu.Unlock()
		ws.CloseNow()
		close(c.done)
		h.log.Info("agent disconnected", "agent", a.Name)
		if gone {
			time.AfterFunc(h.OfflineAfter, func() { h.checkOffline(a) })
		}
	}()
	if !h.touch(a.ID) {
		return
	}
	h.mu.Lock()
	back := h.offline[a.ID]
	delete(h.offline, a.ID)
	h.mu.Unlock()
	if back {
		h.hostEvent(a, "host.online", a.Name+" is back online")
	}
	h.log.Info("agent connected", "agent", a.Name, "host", c.hello.Hostname, "version", c.hello.Version)
	if compat := proto.Compat(c.hello.Version, h.Version); compat == proto.CompatBehind || compat == proto.CompatAhead {
		h.log.Warn("agent version differs from the hub's", "agent", a.Name, "agentVersion", c.hello.Version, "hubVersion", h.Version, "compat", compat)
	}
	go h.keepalive(c)
	for {
		var f proto.Frame
		rctx, cancel := context.WithTimeout(ctx, proto.ReadTimeout)
		err := wsjson.Read(rctx, ws, &f)
		cancel()
		if err != nil {
			return
		}
		if f.Type == "event" && f.Event != nil {
			h.event(c, *f.Event)
			continue
		}
		if f.Type != "reply" {
			continue
		}
		c.mu.Lock()
		ch := c.pending[f.ID]
		delete(c.pending, f.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- f // buffered; never blocks
		}
	}
}

// event stores what an agent reports, acknowledges it, and sends it on once. Without an ack the
// agent sends it again later, so a failed write is never acknowledged.
func (h *Hub) event(c *conn, e proto.Event) {
	if e.ID == "" || len(e.ID) > 64 || strings.ContainsRune(e.ID, '/') {
		return
	}
	added, err := h.store.AddEvent(context.Background(), c.agent, e)
	if err != nil {
		h.log.Error("storing an event", "agent", c.agent.Name, "kind", e.Kind, "error", err)
		return
	}
	c.send(proto.Frame{Type: "ack", ID: e.ID})
	if added {
		go h.deliver(c.agent, e)
	}
}

// checkOffline reports an agent that has not come back, once, unless it was removed.
func (h *Hub) checkOffline(a store.Agent) {
	h.mu.Lock()
	skip := h.conns[a.ID] != nil || h.offline[a.ID]
	if !skip {
		h.offline[a.ID] = true
	}
	h.mu.Unlock()
	if !skip && h.store.AgentExists(context.Background(), a.ID) {
		h.hostEvent(a, "host.offline", fmt.Sprintf("%s is offline: its agent has not reconnected for %s", a.Name, h.OfflineAfter))
	}
}

func (h *Hub) hostEvent(a store.Agent, kind, text string) {
	now := time.Now().UTC()
	e := proto.Event{ID: "hub-" + strconv.FormatInt(now.UnixMilli(), 10) + "-" + kind, Kind: kind, Text: text, At: now}
	if added, err := h.store.AddEvent(context.Background(), a, e); err != nil {
		h.log.Error("storing an event", "agent", a.Name, "kind", kind, "error", err)
	} else if added {
		h.deliver(a, e)
	}
}

var labels = map[string]string{
	"deploy.rolled-back": "deploy rolled back", "deploy.stuck": "rollback failed",
	"update.deployed": "updated", "update.rolled-back": "update rolled back", "update.skipped": "update skipped", "update.failed": "update failed",
	"container.unhealthy": "container unhealthy", "container.crashing": "container keeps restarting",
	"host.offline": "host offline", "host.online": "host back online",
}

// deliver sends an event to every channel of the agent's workspace, retrying each a few times.
func (h *Hub) deliver(a store.Agent, e proto.Event) {
	if h.Notify == nil {
		return
	}
	chs, err := h.store.Channels(context.Background(), a.OrgID)
	if err != nil {
		h.log.Error("reading alert channels", "error", err)
		return
	}
	where, link := a.Name, h.public+"/agents"
	if e.Stack != "" {
		where += "/" + e.Stack
		link = h.public + "/stacks/" + url.PathEscape(a.ID) + "/" + url.PathEscape(e.Stack) + "?tab=history"
	}
	m := notify.Message{Kind: e.Kind, Title: where + ": " + cmp.Or(labels[e.Kind], e.Kind), Body: e.Text, Host: a.Name, Stack: e.Stack, URL: link, Timestamp: e.At}
	for _, ch := range chs {
		go func() {
			for i, wait := range []time.Duration{0, 10 * time.Second, time.Minute} {
				time.Sleep(wait)
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				err := h.Notify.Send(ctx, notify.Channel{Type: ch.Type, Config: ch.Config, Secret: ch.Secret}, m)
				cancel()
				if err == nil {
					return
				}
				h.log.Warn("sending an alert", "channel", ch.Name, "attempt", i+1, "error", err)
			}
		}()
	}
}

// testChannel sends a test alert to one channel; the web app checks it belongs to the caller.
func (h *Hub) testChannel(w http.ResponseWriter, r *http.Request) {
	ch, err := h.store.Channel(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "no such channel")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.Notify == nil {
		fail(w, http.StatusServiceUnavailable, "this hub does not send alerts")
		return
	}
	m := notify.Message{Kind: "test", Title: "Warpdock test alert", Body: "Alerts from your hosts arrive here.", URL: h.public, Timestamp: time.Now().UTC()}
	if err := h.Notify.Send(r.Context(), notify.Channel{Type: ch.Type, Config: ch.Config, Secret: ch.Secret}, m); err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// keepalive pings the agent and records last_seen_at; it closes the connection once the agent
// has been deleted in the dashboard.
func (h *Hub) keepalive(c *conn) {
	t := time.NewTicker(h.TouchEvery)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			if !h.touch(c.agent.ID) || c.send(proto.Frame{Type: "ping"}) != nil {
				c.ws.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) touch(id string) bool {
	ok, err := h.store.TouchAgent(context.Background(), id, time.Now())
	if err != nil {
		h.log.Error("recording agent last seen failed", "agent", id, "error", err)
		return true // a busy database is no reason to drop a healthy agent
	}
	return ok
}

func (c *conn) send(f proto.Frame) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return wsjson.Write(ctx, c.ws, f)
}

func (c *conn) request(ctx context.Context, f proto.Frame, timeout time.Duration) (proto.Frame, error) {
	ch := make(chan proto.Frame, 1)
	c.mu.Lock()
	c.pending[f.ID] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, f.ID)
		c.mu.Unlock()
	}()
	if err := c.send(f); err != nil {
		return proto.Frame{}, errOffline
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r, nil
	case <-c.done:
		return proto.Frame{}, errOffline
	case <-ctx.Done():
		return proto.Frame{}, ctx.Err()
	case <-t.C:
		return proto.Frame{}, errTimeout
	}
}

func (h *Hub) conn(id string) *conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[id]
}

func (h *Hub) nextID() string { return strconv.FormatUint(h.seq.Add(1), 10) }

func (h *Hub) listAgents(w http.ResponseWriter, _ *http.Request) {
	type agent struct {
		ID          string      `json:"id"`
		Hello       proto.Hello `json:"hello"`
		ConnectedAt int64       `json:"connectedAt"`
		Compat      string      `json:"compat"`
	}
	h.mu.Lock()
	out := []agent{}
	for _, c := range h.conns {
		out = append(out, agent{c.agent.ID, c.hello, c.since.UnixMilli(), proto.Compat(c.hello.Version, h.Version)})
	}
	h.mu.Unlock()
	slices.SortFunc(out, func(a, b agent) int { return strings.Compare(a.ID, b.ID) })
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (h *Hub) timeout(method string) time.Duration {
	method = strings.TrimSuffix(method, ".redacted") // an API key's call takes as long
	switch {
	case h.CallTimeout > 0:
		return h.CallTimeout
	case method == "deploy" || method == "updates.pull" || method == "hook":
		return 30 * time.Minute
	case method == "updates.check" || method == "git.check":
		return 5 * time.Minute // one registry lookup per image; a Git fetch
	case method == "plan":
		return 10 * time.Minute // may resolve images in registries
	case method == "action" || method == "container":
		return 5 * time.Minute // every container gets its stop_grace_period
	}
	return time.Minute
}

func (h *Hub) call(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, proto.MaxFrame)).Decode(&req); err != nil || req.Method == "" {
		fail(w, http.StatusBadRequest, "expected {method, params}")
		return
	}
	c := h.conn(r.PathValue("id"))
	if c == nil {
		fail(w, http.StatusServiceUnavailable, errOffline.Error())
		return
	}
	f := proto.Frame{Type: "call", ID: h.nextID(), Method: req.Method, Params: req.Params}
	// The agent drops a connection that sends more than MaxFrame (which counts JSON's escapes).
	if b, err := json.Marshal(f); err != nil || len(b) >= proto.MaxFrame {
		fail(w, http.StatusRequestEntityTooLarge, "the files are too large to send to the host")
		return
	}
	reply, err := c.request(r.Context(), f, h.timeout(req.Method))
	switch {
	case errors.Is(err, errOffline):
		fail(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, errTimeout):
		fail(w, http.StatusGatewayTimeout, err.Error())
	case err != nil:
		fail(w, http.StatusServiceUnavailable, err.Error())
	case reply.Error != "":
		fail(w, http.StatusBadGateway, reply.Error)
	default:
		writeJSON(w, http.StatusOK, map[string]json.RawMessage{"result": reply.Result})
	}
}

// hook is the public deploy-hook URL a CI or Git host calls. It only asks the agent to check the
// stack's configured sources; nothing in the request reaches the agent.
func (h *Hub) hook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "the body is too large")
		return
	}
	id := r.PathValue("id")
	hk, err := h.store.Hook(r.Context(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	secret := ""
	if err == nil {
		secret, _ = secrets.New(h.key).Open(hk.Secret)
	}
	if secret == "" || !hookSigned(r.Header, body, secret) {
		fail(w, http.StatusUnauthorized, "unknown hook or bad signature")
		return
	}
	if h.conn(hk.AgentID) == nil {
		fail(w, http.StatusServiceUnavailable, errOffline.Error())
		return
	}
	h.mu.Lock()
	_, running := h.hooks[id]
	h.hooks[id] = running // a call in flight takes one more turn after it; more coalesce into that
	h.mu.Unlock()
	if !running {
		go h.runHook(hk)
	}
	writeJSON(w, http.StatusAccepted, struct{}{})
}

func (h *Hub) runHook(hk store.Hook) {
	params, _ := json.Marshal(struct {
		Stack string `json:"stack"`
		Mode  string `json:"mode"`
	}{hk.Stack, hk.Mode})
	for {
		f := proto.Frame{Type: "call", ID: h.nextID(), Method: "hook", Params: params}
		reply, err := proto.Frame{}, errOffline
		if c := h.conn(hk.AgentID); c != nil { // looked up each time: the agent may have reconnected
			reply, err = c.request(context.Background(), f, h.timeout("hook"))
		}
		if err != nil || reply.Error != "" {
			h.log.Warn("hook", "id", hk.ID, "stack", hk.Stack, "err", cmp.Or(reply.Error, fmt.Sprint(err)))
		}
		if err := h.store.TouchHook(context.Background(), hk.ID, time.Now()); err != nil {
			h.log.Warn("hook", "id", hk.ID, "err", err)
		}
		h.mu.Lock()
		again := h.hooks[hk.ID]
		if again {
			h.hooks[hk.ID] = false
		} else {
			delete(h.hooks, hk.ID)
		}
		h.mu.Unlock()
		if !again {
			return
		}
	}
}

// hookSigned accepts GitHub/Gitea/Forgejo's HMAC of the body, GitLab's token, or a bearer token.
func hookSigned(hd http.Header, body []byte, secret string) bool {
	if sig, ok := strings.CutPrefix(hd.Get("X-Hub-Signature-256"), "sha256="); ok {
		want := hmac.New(sha256.New, []byte(secret))
		want.Write(body)
		got, err := hex.DecodeString(sig)
		return err == nil && hmac.Equal(got, want.Sum(nil))
	}
	token := hd.Get("X-Gitlab-Token")
	if t, ok := strings.CutPrefix(hd.Get("Authorization"), "Bearer "); ok {
		token = t
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (h *Hub) newTicket(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Agent  string          `json:"agent"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || !slices.Contains([]string{"logs", "exec", "deploy", "stats"}, req.Method) {
		fail(w, http.StatusBadRequest, "expected {agent, method: logs|exec|deploy|stats, params}")
		return
	}
	if h.conn(req.Agent) == nil {
		fail(w, http.StatusServiceUnavailable, errOffline.Error())
		return
	}
	t, now := random(), time.Now()
	h.mu.Lock()
	for k, v := range h.tickets {
		if now.After(v.expires) {
			delete(h.tickets, k)
		}
	}
	h.tickets[t] = ticket{req.Agent, req.Method, req.Params, now.Add(h.TicketTTL)}
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"ticket": t})
}

func (h *Hub) takeTicket(t string) (ticket, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tk, ok := h.tickets[t]
	delete(h.tickets, t)
	return tk, ok && time.Now().Before(tk.expires)
}

func (h *Hub) browserStream(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != h.origin {
		http.Error(w, "streams open only from the dashboard", http.StatusForbidden)
		return
	}
	tk, ok := h.takeTicket(r.URL.Query().Get("ticket"))
	if !ok {
		http.Error(w, "unknown or expired ticket", http.StatusForbidden)
		return
	}
	c := h.conn(tk.agent)
	if c == nil {
		http.Error(w, errOffline.Error(), http.StatusServiceUnavailable)
		return
	}
	// The exact Origin was checked above; the library's own check compares it with Host,
	// which differs when the dashboard and the hub sit behind one proxy.
	browser, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(1 << 16)

	id := random()
	wt := &waiting{agent: tk.agent, ch: make(chan *websocket.Conn, 1)}
	h.mu.Lock()
	h.streams[id] = wt
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.streams, id)
		wt.gone = true
		h.mu.Unlock()
		select { // an agent that dialled just as we gave up must not be left open
		case late := <-wt.ch:
			late.CloseNow()
		default:
		}
	}()
	if err := c.send(proto.Frame{Type: "stream", ID: id, Method: tk.method, Params: tk.params}); err != nil {
		browser.Close(websocket.StatusInternalError, "the agent is not connected")
		return
	}
	t := time.NewTimer(h.StreamWait)
	defer t.Stop()
	select {
	case agent := <-wt.ch:
		pipe(browser, agent)
	case <-t.C:
		browser.Close(websocket.StatusInternalError, "the agent did not open the stream")
	case <-c.done:
		browser.Close(websocket.StatusInternalError, "the agent disconnected")
	}
}

func (h *Hub) agentStream(w http.ResponseWriter, r *http.Request) {
	a, ok := h.authAgent(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	h.mu.Lock()
	wt := h.streams[id]
	if wt != nil && wt.agent == a.ID {
		delete(h.streams, id) // one dial per stream
	}
	h.mu.Unlock()
	switch {
	case wt == nil:
		http.Error(w, "unknown stream", http.StatusNotFound)
		return
	case wt.agent != a.ID:
		http.Error(w, "this stream was asked of another agent", http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	h.mu.Lock()
	defer h.mu.Unlock()
	if wt.gone { // while the socket was being accepted
		go ws.CloseNow()
		return
	}
	wt.ch <- ws // buffered, and only one dial gets here
}

// pipe copies frames both ways, keeping their type, until either side closes or stops answering
// pings. The pings also keep proxies from cutting a stream that is just quiet.
func pipe(a, b *websocket.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	copy := func(dst, src *websocket.Conn) {
		defer cancel()
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				return
			}
			if dst.Write(ctx, typ, data) != nil {
				return
			}
		}
	}
	go func() {
		t := time.NewTicker(proto.PingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			for _, ws := range []*websocket.Conn{a, b} {
				pctx, done := context.WithTimeout(ctx, proto.ReadTimeout)
				err := ws.Ping(pctx)
				done()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	go copy(a, b)
	copy(b, a)
	a.Close(websocket.StatusNormalClosure, "")
	b.Close(websocket.StatusNormalClosure, "")
}
