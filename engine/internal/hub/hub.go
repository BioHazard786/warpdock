// Package hub keeps one WebSocket per connected agent, relays the web app's calls to them, and
// pairs browser streams (logs, terminals) with streams the agents dial back
// (protocol/PROTOCOL.md §3–5). It never touches Docker.
package hub

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	"github.com/BioHazard786/warpdock/engine/internal/proto"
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

	store  *store.Store
	key    string
	origin string
	log    *slog.Logger
	seq    atomic.Uint64

	mu      sync.Mutex
	conns   map[string]*conn
	tickets map[string]ticket
	streams map[string]*waiting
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
		TouchEvery: proto.PingEvery, StreamWait: 10 * time.Second, TicketTTL: 30 * time.Second,
		store: s, key: internalKey, origin: origin, log: log,
		conns: map[string]*conn{}, tickets: map[string]ticket{}, streams: map[string]*waiting{},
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
		if h.conns[a.ID] == c {
			delete(h.conns, a.ID)
		}
		h.mu.Unlock()
		ws.CloseNow()
		close(c.done)
		h.log.Info("agent disconnected", "agent", a.Name)
	}()
	if !h.touch(a.ID) {
		return
	}
	h.log.Info("agent connected", "agent", a.Name, "host", c.hello.Hostname, "version", c.hello.Version)
	go h.keepalive(c)
	for {
		var f proto.Frame
		rctx, cancel := context.WithTimeout(ctx, proto.ReadTimeout)
		err := wsjson.Read(rctx, ws, &f)
		cancel()
		if err != nil {
			return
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
	}
	h.mu.Lock()
	out := []agent{}
	for _, c := range h.conns {
		out = append(out, agent{c.agent.ID, c.hello, c.since.UnixMilli()})
	}
	h.mu.Unlock()
	slices.SortFunc(out, func(a, b agent) int { return strings.Compare(a.ID, b.ID) })
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

func (h *Hub) timeout(method string) time.Duration {
	switch {
	case h.CallTimeout > 0:
		return h.CallTimeout
	case method == "deploy":
		return 30 * time.Minute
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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || (req.Method != "logs" && req.Method != "exec") {
		fail(w, http.StatusBadRequest, "expected {agent, method: logs|exec, params}")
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
