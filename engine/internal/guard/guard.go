// Package guard is the only way Warpdock reaches Docker. It is an in-process reverse proxy in
// front of the Docker socket: every request from Warpdock's own clients, Compose included,
// passes an endpoint allowlist and the host's policy before Docker sees it. Clients reach it
// through an in-memory pipe, so there is no extra socket to protect, and hijacked streams
// (exec, attach) take the same path as everything else.
package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const maxBody = 1 << 20

type Guard struct {
	// Self is the ID of the container the agent runs in, if any. It writes the stacks root by
	// design, so its mounts never make a stack's bind unsafe. Set it before serving requests.
	Self string

	policy    *policy.File
	stacksDir string
	docker    *client.Client // straight to the socket; used for read-only lookups
	proxy     *httputil.ReverseProxy
	ln        *pipeListener
	srv       *http.Server
}

type stackKey struct{}

// New starts a guard in front of the Docker socket at socket. stacksDir holds one directory per stack.
func New(socket string, pol *policy.File, stacksDir string) (*Guard, error) {
	docker, err := client.New(client.WithHost("unix://" + socket))
	if err != nil {
		return nil, err
	}
	up := &url.URL{Scheme: "http", Host: "docker"}
	g := &Guard{policy: pol, stacksDir: stacksDir, docker: docker, ln: newPipeListener()}
	g.proxy = &httputil.ReverseProxy{
		Rewrite:       func(pr *httputil.ProxyRequest) { pr.SetURL(up) },
		FlushInterval: -1, // logs and events stream
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			deny(w, http.StatusBadGateway, "docker: "+err.Error())
		},
	}
	g.srv = &http.Server{Handler: g, ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		if t, ok := c.(*taggedConn); ok {
			return context.WithValue(ctx, stackKey{}, t.stack)
		}
		return ctx
	}}
	// HTTP/2 only so Compose's gRPC probe for engine extensions gets an answer (see ServeHTTP).
	g.srv.Protocols = new(http.Protocols)
	g.srv.Protocols.SetHTTP1(true)
	g.srv.Protocols.SetUnencryptedHTTP2(true)
	go g.srv.Serve(g.ln)
	return g, nil
}

func (g *Guard) Close() error {
	return errors.Join(g.srv.Close(), g.docker.Close())
}

// Client returns a Docker client that can only reach Docker through the guard, with the rights
// of one stack. The empty stack can only look.
func (g *Guard) Client(stack string) (*client.Client, error) {
	if stack != "" && !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("guard: %q is not a stack name", stack)
	}
	return client.New(
		client.WithHost("unix:///warpdock-guard.sock"), // only names the host; the dialer below is used
		client.WithDialContext(func(ctx context.Context, _, _ string) (net.Conn, error) { return g.ln.dial(ctx, stack) }),
	)
}

// Elevated reports whether the policy gives the stack rights beyond the default.
func (g *Guard) Elevated(stack string) bool { return g.policy.Elevated(stack) }

// SameFolders lists the host folders the agent's own container mounts writable at the same path:
// the ones it sees as Docker does.
func (g *Guard) SameFolders(ctx context.Context) ([]string, error) {
	res, err := g.docker.ContainerInspect(ctx, g.Self, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range res.Container.Mounts {
		if m.Type == "bind" && m.RW && m.Source == m.Destination {
			out = append(out, m.Source)
		}
	}
	return out, nil
}

// GrantedToOther reports whether the policy lets another stack bind something that overlaps path.
func (g *Guard) GrantedToOther(stack, path string) bool { return g.policy.GrantedToOther(stack, path) }

// Owners answers the policy's lookups straight from Docker.
func (g *Guard) Owners() policy.Owners { return owners{g.docker, g.Self} }

// Check is the policy for one stack, as the guard applies it.
func (g *Guard) Check(stack string) policy.Check { return g.policy.For(stack, g.stacksDir, g.Owners()) }

func deny(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": "warpdock: " + msg})
}

// refusal is a reason to stop a request, with its HTTP status.
type refusal struct {
	code int
	msg  string
}

func refuse(format string, args ...any) *refusal {
	return &refusal{http.StatusForbidden, fmt.Sprintf(format, args...)}
}

var versioned = regexp.MustCompile(`^/v1\.\d+(/.*)$`)

// segments splits a canonical API path, without its version prefix. Anything that is spelled
// differently from what a Docker client sends is refused rather than normalised.
func segments(u *url.URL) ([]string, bool) {
	p := u.Path
	if u.RawPath != "" || !strings.HasPrefix(p, "/") || path.Clean(p) != p {
		return nil, false
	}
	if m := versioned.FindStringSubmatch(p); m != nil {
		p = m[1]
	}
	return strings.Split(p[1:], "/"), true
}

// matcher reports whether the path is exactly the pattern; "*" is one non-empty segment.
func matcher(s []string) func(p ...string) bool {
	return func(p ...string) bool {
		if len(p) != len(s) {
			return false
		}
		for i := range p {
			if s[i] == "" || (p[i] != "*" && p[i] != s[i]) {
				return false
			}
		}
		return true
	}
}

func isRead(method string, s []string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	is := matcher(s)
	// Image references contain slashes: /images/ghcr.io/org/app:1/json.
	image := func(first string) bool { return len(s) >= 3 && s[0] == first && s[len(s)-1] == "json" }
	return is("_ping") || is("version") || is("info") || is("events") || is("system", "df") ||
		is("containers", "json") || is("containers", "*", "json") || is("containers", "*", "logs") ||
		is("containers", "*", "stats") || is("containers", "*", "top") ||
		is("images", "json") || image("images") || image("distribution") ||
		is("networks") || is("networks", "*") || is("volumes") || is("volumes", "*") || is("exec", "*", "json")
}

func (g *Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 2 {
		refuseHTTP2(w, r)
		return
	}
	stack, _ := r.Context().Value(stackKey{}).(string)
	s, ok := segments(r.URL)
	switch {
	case !ok:
		deny(w, http.StatusForbidden, "non-canonical path "+r.URL.EscapedPath())
		return
	case isRead(r.Method, s):
	case stack == "":
		deny(w, http.StatusForbidden, "this client can only look")
		return
	case g.policy.ReadOnly():
		deny(w, http.StatusForbidden, "this host is read-only (mode in policy.yaml)")
		return
	default:
		if rf := g.mutation(r, stack, s); rf != nil {
			deny(w, rf.code, rf.msg)
			return
		}
	}
	g.proxy.ServeHTTP(w, r)
}

// refuseHTTP2 answers what comes over HTTP/2, which the Docker API itself never uses: Compose's
// gRPC calls to engine extensions (scheduled jobs). The policy does not cover them, so they get
// gRPC's Unimplemented, which Compose reads as the extension being off. A dropped connection
// instead reads as an extension that is broken, and Compose warns about it on every down.
func refuseHTTP2(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
		deny(w, http.StatusHTTPVersionNotSupported, "HTTP/2 is only answered for engine extensions")
		return
	}
	w.Header().Set("Content-Type", "application/grpc")
	w.WriteHeader(http.StatusOK)
	w.Header().Set(http.TrailerPrefix+"Grpc-Status", "12") // codes.Unimplemented
	w.Header().Set(http.TrailerPrefix+"Grpc-Message", "warpdock: engine extensions are not allowed")
}

var lifecycle = []string{"start", "stop", "restart", "kill", "pause", "unpause", "wait", "rename", "resize"}

func (g *Guard) mutation(r *http.Request, stack string, s []string) *refusal {
	ctx, chk, is := r.Context(), g.Check(stack), matcher(s)
	own := func(kind, name string) *refusal {
		owner, found, err := chk.Owners.Owner(ctx, kind, name)
		if err != nil {
			return &refusal{http.StatusBadGateway, "looking up " + kind + " " + name + ": " + err.Error()}
		}
		if !found || owner != stack {
			return refuse("%s %s is not in stack %s", kind, name, stack)
		}
		return nil
	}
	post, del := r.Method == http.MethodPost, r.Method == http.MethodDelete

	switch {
	case post && is("containers", "create"):
		var req container.CreateRequest
		if rf := readJSON(r, &req); rf != nil {
			return rf
		}
		vs, err := chk.Container(ctx, req.Config, req.HostConfig, req.NetworkingConfig)
		return violations(stack, vs, err)
	case post && len(s) == 3 && s[0] == "containers" && slices.Contains(lifecycle, s[2]), del && is("containers", "*"):
		return own("container", s[1])
	case post && is("containers", "*", "exec"):
		var req container.ExecCreateRequest
		if rf := readJSON(r, &req); rf != nil {
			return rf
		}
		return g.inside(ctx, chk, s[1], req.Privileged)
	case post && is("containers", "*", "attach"):
		return g.inside(ctx, chk, s[1], false)
	case is("containers", "*", "archive"): // GET/HEAD read files, PUT writes them
		return g.archive(ctx, chk, s[1], r.URL.Query().Get("path"))
	case post && (is("exec", "*", "start") || is("exec", "*", "resize")):
		e, err := g.docker.ExecInspect(ctx, s[1], client.ExecInspectOptions{})
		if err != nil {
			return refuse("exec %s: %v", s[1], err)
		}
		return g.inside(ctx, chk, e.ContainerID, false)
	case post && is("images", "create"):
		if q := r.URL.Query(); q.Get("fromImage") == "" || q.Has("fromSrc") {
			return refuse("only pulling an image by name is allowed")
		}
		return nil
	case post && is("images", "*", "tag"):
		return g.imageTag(ctx, stack, s[1], r.URL.Query())
	case del && is("images", "*"):
		// Docker refuses, without force, to delete an image any container uses.
		if q := r.URL.Query(); !imageID.MatchString(s[1]) || (q.Has("force") && q.Get("force") != "0" && q.Get("force") != "false") {
			return refuse("only removing an unused image by its ID is allowed")
		}
		return nil
	case post && is("networks", "create"):
		var req network.CreateRequest
		if rf := readJSON(r, &req); rf != nil {
			return rf
		}
		return violations(stack, chk.NetworkCreate(req), nil)
	case post && (is("networks", "*", "connect") || is("networks", "*", "disconnect")):
		var req struct{ Container string }
		if rf := readJSON(r, &req); rf != nil {
			return rf
		}
		if rf := own("network", s[1]); rf != nil {
			return rf
		}
		return own("container", req.Container)
	case del && is("networks", "*"):
		return own("network", s[1])
	case post && is("volumes", "create"):
		var req volume.CreateRequest
		if rf := readJSON(r, &req); rf != nil {
			return rf
		}
		vs, err := chk.VolumeCreate(ctx, req)
		return violations(stack, vs, err)
	case del && is("volumes", "*"):
		return own("volume", s[1])
	}
	return refuse("%s %s is not allowed", r.Method, "/"+strings.Join(s, "/"))
}

var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// imageTag lets a stack point a tag back at an image it ran before, after an update it rolls back
// or undoes: only an image from the same repository, and only a tag no other stack's container
// was created from, so no other stack ends up running different code.
func (g *Guard) imageTag(ctx context.Context, stack, source string, q url.Values) *refusal {
	if !imageID.MatchString(source) || q.Get("repo") == "" || q.Get("tag") == "" {
		return refuse("only tagging an image by its ID, with a repository and a tag, is allowed")
	}
	repo, err := reference.ParseNormalizedNamed(q.Get("repo"))
	if err != nil || !reference.IsNameOnly(repo) {
		return refuse("bad repository %q", q.Get("repo"))
	}
	target, err := reference.WithTag(repo, q.Get("tag"))
	if err != nil {
		return refuse("bad tag %q", q.Get("tag"))
	}
	img, err := g.docker.ImageInspect(ctx, source)
	if err != nil {
		return refuse("image %s: %v", source, err)
	}
	same := false
	for _, r := range append(img.RepoTags, img.RepoDigests...) {
		if n, err := reference.ParseNormalizedNamed(r); err == nil && n.Name() == repo.Name() {
			same = true
		}
	}
	if !same {
		return refuse("image %s is not from %s", source, repo.Name())
	}
	res, err := g.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return &refusal{http.StatusBadGateway, "listing containers: " + err.Error()}
	}
	for _, c := range res.Items {
		if c.Labels[policy.ProjectLabel] == stack {
			continue
		}
		// The summary shows an image ID once the tag has moved; the config keeps the name.
		ins, err := g.docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil || ins.Container.Config == nil {
			return &refusal{http.StatusBadGateway, "inspecting container " + c.ID}
		}
		if n, err := reference.ParseNormalizedNamed(ins.Container.Config.Image); err == nil && reference.TagNameOnly(n).String() == target.String() {
			return refuse("%s is also used outside stack %s", reference.FamiliarString(target), stack)
		}
	}
	return nil
}

// inside guards anything that runs code or writes files inside an existing container.
func (g *Guard) inside(ctx context.Context, chk policy.Check, id string, privileged bool) *refusal {
	c, rf := g.container(ctx, chk, id)
	if rf != nil {
		return rf
	}
	vs, err := chk.Exec(ctx, c.Config, c.HostConfig, privileged)
	return violations(chk.Stack, vs, err)
}

// container inspects a container of the stack.
func (g *Guard) container(ctx context.Context, chk policy.Check, id string) (container.InspectResponse, *refusal) {
	res, err := g.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return res.Container, refuse("container %s: %v", id, err)
	}
	if c := res.Container; c.Config == nil || c.Config.Labels[policy.ProjectLabel] != chk.Stack {
		return c, refuse("container %s is not in stack %s", id, chk.Stack)
	}
	return res.Container, nil
}

// archive guards copying files out of and into a container. Where a shell is refused because the
// container holds rights from policy.yaml, snapshots may still copy the stack's own data.
func (g *Guard) archive(ctx context.Context, chk policy.Check, id, path string) *refusal {
	c, rf := g.container(ctx, chk, id)
	if rf != nil {
		return rf
	}
	vs, err := chk.Exec(ctx, c.Config, c.HostConfig, false)
	if err == nil && len(vs) > 0 && ownData(ctx, chk, c, path) {
		return nil
	}
	return violations(chk.Stack, vs, err)
}

// ownData reports whether path is exactly where the container mounts the stack's own volume, its
// own directory or a folder policy.yaml grants it, with nothing else mounted below it.
func ownData(ctx context.Context, chk policy.Check, c container.InspectResponse, path string) bool {
	own := false
	for _, m := range c.Mounts {
		if strings.HasPrefix(m.Destination, path+"/") {
			return false
		}
		if m.Destination != path {
			continue
		}
		switch m.Type {
		case "volume":
			owner, found, err := chk.Owners.Owner(ctx, "volume", m.Name)
			own = err == nil && found && owner == chk.Stack
		case "bind":
			own = chk.InStack(m.Source) || chk.Granted(m.Source)
		}
	}
	return own
}

func violations(stack string, vs []policy.Violation, err error) *refusal {
	if err != nil {
		return &refusal{http.StatusBadGateway, "checking the policy: " + err.Error()}
	}
	if len(vs) == 0 {
		return nil
	}
	msgs := make([]string, len(vs))
	for i, v := range vs {
		msgs[i] = v.Error()
		if v.Allow != "" {
			msgs[i] += fmt.Sprintf(" (to allow it, add %q under stacks.%s in policy.yaml)", v.Allow, stack)
		}
	}
	return refuse("policy: %s", strings.Join(msgs, "; "))
}

// readJSON decodes the body and puts it back untouched for Docker.
func readJSON(r *http.Request, v any) *refusal {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return &refusal{http.StatusBadRequest, err.Error()}
	}
	if len(body) > maxBody {
		return &refusal{http.StatusRequestEntityTooLarge, "request body too large"}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return &refusal{http.StatusBadRequest, "bad request body: " + err.Error()}
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return nil
}

type owners struct {
	c    *client.Client
	self string // container ID left out of Binds
}

func (o owners) Owner(ctx context.Context, kind, name string) (string, bool, error) {
	var labels map[string]string
	var err error
	switch kind {
	case "container":
		var r client.ContainerInspectResult
		if r, err = o.c.ContainerInspect(ctx, name, client.ContainerInspectOptions{}); err == nil && r.Container.Config != nil {
			labels = r.Container.Config.Labels
		}
	case "volume":
		var r client.VolumeInspectResult
		r, err = o.c.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
		labels = r.Volume.Labels
	case "network":
		var r client.NetworkInspectResult
		r, err = o.c.NetworkInspect(ctx, name, client.NetworkInspectOptions{})
		labels = r.Network.Labels
	default:
		return "", false, fmt.Errorf("guard: unknown kind %q", kind)
	}
	if cerrdefs.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return labels[policy.ProjectLabel], true, nil
}

func (o owners) Binds(ctx context.Context) ([]policy.Bind, error) {
	res, err := o.c.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	var out []policy.Bind
	for _, c := range res.Items {
		if o.self != "" && c.ID == o.self {
			continue
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		for _, m := range c.Mounts {
			if m.Type == "bind" {
				out = append(out, policy.Bind{Container: name, Stack: c.Labels[policy.ProjectLabel], Source: m.Source, RW: m.RW})
			}
		}
	}
	return out, nil
}

// pipeListener hands the guard's HTTP server in-memory connections, each tagged with the
// stack whose client dialled it.
type pipeListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

type taggedConn struct {
	net.Conn
	stack string
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.UnixAddr{Name: "warpdock-guard", Net: "unix"} }

func (l *pipeListener) dial(ctx context.Context, stack string) (net.Conn, error) {
	srv, cli := net.Pipe()
	select {
	case l.ch <- &taggedConn{Conn: srv, stack: stack}:
		return cli, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.done:
		return nil, net.ErrClosed
	}
}
