package guard

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakeDocker answers lookups from fixed data and records every other request it receives.
type fakeDocker struct {
	mu       sync.Mutex
	got      []string
	bodies   []string
	inspect  map[string]container.InspectResponse
	volumes  map[string]map[string]string // name -> labels
	networks map[string]map[string]string
	execs    map[string]string   // exec id -> container
	images   map[string][]string // image ID -> its repo tags and digests
}

var version = regexp.MustCompile(`^/v1\.\d+`)

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := version.ReplaceAllString(r.URL.Path, "")
	w.Header().Set("Api-Version", "1.57")
	seg := strings.Split(strings.TrimPrefix(p, "/"), "/")
	notFound := func() { w.WriteHeader(404); io.WriteString(w, `{"message":"no such object"}`) }
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch {
		case p == "/_ping":
			io.WriteString(w, "OK")
			return
		case len(seg) == 3 && seg[0] == "containers" && seg[2] == "json":
			c, ok := f.inspect[seg[1]]
			if !ok {
				notFound()
				return
			}
			json.NewEncoder(w).Encode(c)
			return
		case p == "/containers/json":
			var out []container.Summary
			for name, c := range f.inspect {
				s := container.Summary{ID: c.ID, Names: []string{"/" + name}}
				if s.ID == "" {
					s.ID = name
				}
				if c.Config != nil {
					s.Labels = c.Config.Labels
				}
				for _, m := range c.Mounts {
					s.Mounts = append(s.Mounts, m)
				}
				out = append(out, s)
			}
			json.NewEncoder(w).Encode(out)
			return
		case len(seg) == 2 && (seg[0] == "volumes" || seg[0] == "networks"):
			m := map[string]map[string]map[string]string{"volumes": f.volumes, "networks": f.networks}[seg[0]]
			labels, ok := m[seg[1]]
			if !ok {
				notFound()
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"Name": seg[1], "Labels": labels})
			return
		case len(seg) == 3 && seg[0] == "images" && seg[2] == "json":
			refs, ok := f.images[seg[1]]
			if !ok {
				notFound()
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"Id": seg[1], "RepoTags": refs})
			return
		case len(seg) == 3 && seg[0] == "exec" && seg[2] == "json":
			json.NewEncoder(w).Encode(map[string]any{"ID": seg[1], "ContainerID": f.execs[seg[1]]})
			return
		}
	}
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.got = append(f.got, r.Method+" "+p)
	f.bodies = append(f.bodies, string(body))
	f.mu.Unlock()
	if r.Header.Get("Upgrade") == "tcp" { // attach / exec start: echo whatever the client sends
		conn, rw, _ := w.(http.Hijacker).Hijack()
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		rw.Flush()
		line, _ := rw.ReadString('\n')
		rw.WriteString("echo:" + line)
		rw.Flush()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"Id":"abc"}`)
}

func (f *fakeDocker) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.got...)
}

func labels(stack string) map[string]string { return map[string]string{policy.ProjectLabel: stack} }

func setup(t *testing.T, policyYAML string) (*Guard, *fakeDocker, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "stacks", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDocker{
		inspect: map[string]container.InspectResponse{
			"app-web-1":   {Config: &container.Config{Labels: labels("app")}, HostConfig: &container.HostConfig{}},
			"app-priv-1":  {Config: &container.Config{Labels: labels("app")}, HostConfig: &container.HostConfig{Privileged: true}},
			"other-web-1": {Config: &container.Config{Labels: labels("other"), Image: "nginx:latest"}, HostConfig: &container.HostConfig{}},
		},
		images: map[string][]string{
			busyboxID: {"busybox:1.36", "busybox@sha256:" + strings.Repeat("c", 64)},
			nginxID:   {"nginx@sha256:" + strings.Repeat("d", 64)},
		},
		volumes:  map[string]map[string]string{"app_data": labels("app"), "other_data": labels("other")},
		networks: map[string]map[string]string{"app_default": labels("app"), "other_default": labels("other")},
		execs:    map[string]string{"e-app": "app-web-1", "e-other": "other-web-1"},
	}
	srv := &http.Server{Handler: f}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	pol, err := policy.Parse([]byte(policyYAML))
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(sock, pol, filepath.Join(dir, "stacks"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	return g, f, dir
}

// raw sends hand-made requests through the guard as the given stack.
func raw(g *Guard, stack, method, path, body string) (int, string) {
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return g.ln.dial(ctx, stack)
	}}}
	req, _ := http.NewRequest(method, "http://docker"+path, strings.NewReader(body))
	if req == nil {
		return 0, "unparseable"
	}
	req.URL.Opaque, _, _ = strings.Cut(path, "?") // send the path exactly as written
	req.Header.Set("Content-Type", "application/json")
	res, err := hc.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func createBody(stack string, hc container.HostConfig) string {
	b, _ := json.Marshal(container.CreateRequest{Config: &container.Config{Image: "busybox", Labels: labels(stack)}, HostConfig: &hc})
	return string(b)
}

func TestEndpointsOutsideTheAllowlistNeverReachDocker(t *testing.T) {
	g, f, _ := setup(t, "")
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1.57/build"},
		{"POST", "/v1.57/commit?container=app-web-1"},
		{"POST", "/v1.57/containers/app-web-1/update"},
		{"GET", "/v1.57/containers/app-web-1/export"},
		{"GET", "/v1.57/containers/other-web-1/archive?path=/"},
		{"POST", "/v1.57/swarm/init"},
		{"POST", "/v1.57/plugins/pull"},
		{"POST", "/v1.57/session"},
		{"POST", "/v1.57/grpc"}, // Compose jobs
		{"DELETE", "/v1.57/images/busybox"},
		{"POST", "/v1.57/images/load"},
		{"POST", "/v1.57/volumes/prune"},
		// non-canonical spellings of allowed endpoints
		{"POST", "/v1.57//containers/create"},
		{"POST", "/v1.57/containers/create/"},
		{"POST", "/v1.57/containers/../build"},
		{"POST", "/V1.57/containers/create"},
		{"POST", "/v1.57%2Fcontainers/create"},
		{"POST", "/v1.57/v1.57/containers/create"},
		{"POST", "/vfoo/containers/create"},
	} {
		code, body := raw(g, "app", c.method, c.path, createBody("app", container.HostConfig{}))
		if code != http.StatusForbidden || !strings.Contains(body, "warpdock") {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if got := f.requests(); len(got) != 0 {
		t.Fatalf("reached Docker: %v", got)
	}
}

func TestObserverCanOnlyLook(t *testing.T) {
	g, f, _ := setup(t, "")
	c, err := g.Client("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.ContainerInspect(ctx, "other-web-1", client.ContainerInspectOptions{}); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if _, err := c.ContainerList(ctx, client.ContainerListOptions{All: true}); err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, path := range []string{"/v1.57/containers/app-web-1/stop", "/v1.57/containers/create"} {
		if code, _ := raw(g, "", "POST", path, createBody("app", container.HostConfig{})); code != http.StatusForbidden {
			t.Errorf("%s: %d", path, code)
		}
	}
	if got := f.requests(); len(got) != 0 {
		t.Fatalf("reached Docker: %v", got)
	}
}

func TestContainerCreate(t *testing.T) {
	g, f, dir := setup(t, "")
	code, body := raw(g, "app", "POST", "/v1.57/containers/create?name=app-web-1", createBody("app", container.HostConfig{Privileged: true, Binds: []string{"/:/host"}}))
	if code != http.StatusForbidden || !strings.Contains(body, "privileged") || !strings.Contains(body, "/host") && !strings.Contains(body, "host path /") {
		t.Fatalf("privileged root bind: %d %s", code, body)
	}
	if code, body := raw(g, "app", "POST", "/v1.57/containers/create", createBody("other", container.HostConfig{})); code != http.StatusForbidden || !strings.Contains(body, "label-project") {
		t.Fatalf("creating for another stack: %d %s", code, body)
	}
	if len(f.requests()) != 0 {
		t.Fatalf("a refused create reached Docker: %v", f.requests())
	}

	good := createBody("app", container.HostConfig{Binds: []string{filepath.Join(dir, "stacks", "app", "conf") + ":/conf:ro", "app_data:/data"}})
	if code, body := raw(g, "app", "POST", "/v1.57/containers/create?name=app-web-1", good); code != http.StatusOK {
		t.Fatalf("clean create: %d %s", code, body)
	}
	if f.requests()[0] != "POST /containers/create" || f.bodies[0] != good {
		t.Fatalf("forwarded %v %q", f.requests(), f.bodies)
	}
}

// The agent's own container writes the stacks root by design; only other writers make a bind unsafe.
func TestAgentsOwnMountDoesNotBlockStackBinds(t *testing.T) {
	g, f, dir := setup(t, "")
	stacks := filepath.Join(dir, "stacks")
	f.inspect["warpdock-agent"] = container.InspectResponse{ID: "abc123def456789", Config: &container.Config{},
		Mounts: []container.MountPoint{{Type: "bind", Source: stacks, RW: true}}}
	create := createBody("app", container.HostConfig{Binds: []string{filepath.Join(stacks, "app", "data") + ":/data"}})
	if code, body := raw(g, "app", "POST", "/v1.57/containers/create", create); code != http.StatusForbidden || !strings.Contains(body, "bind-nested") {
		t.Fatalf("a writer of the stacks root that is not the agent: %d %s", code, body)
	}
	g.Self = "abc123def456789"
	if code, body := raw(g, "app", "POST", "/v1.57/containers/create", create); code != http.StatusOK {
		t.Fatalf("the agent's own mount: %d %s", code, body)
	}
}

func TestStacksOnlyTouchTheirOwnObjects(t *testing.T) {
	g, f, _ := setup(t, "")
	allowed := []struct{ method, path, body string }{
		{"POST", "/v1.57/containers/app-web-1/stop", ""},
		{"POST", "/v1.57/containers/app-web-1/rename?name=x", ""},
		{"DELETE", "/v1.57/containers/app-web-1?force=1", ""},
		{"DELETE", "/v1.57/volumes/app_data", ""},
		{"DELETE", "/v1.57/networks/app_default", ""},
		{"POST", "/v1.57/networks/app_default/connect", `{"Container":"app-web-1"}`},
		{"POST", "/v1.57/networks/create", `{"Name":"app_default","Labels":{"com.docker.compose.project":"app"}}`},
		{"POST", "/v1.57/volumes/create", `{"Name":"app_x","Labels":{"com.docker.compose.project":"app"}}`},
		{"POST", "/v1.57/images/create?fromImage=busybox&tag=1.37", ""},
	}
	for _, c := range allowed {
		if code, body := raw(g, "app", c.method, c.path, c.body); code != http.StatusOK {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	denied := []struct{ method, path, body string }{
		{"POST", "/v1.57/containers/other-web-1/stop", ""},
		{"POST", "/v1.57/containers/nope/start", ""},
		{"DELETE", "/v1.57/containers/other-web-1", ""},
		{"DELETE", "/v1.57/volumes/other_data", ""},
		{"DELETE", "/v1.57/networks/other_default", ""},
		{"POST", "/v1.57/networks/other_default/connect", `{"Container":"app-web-1"}`},
		{"POST", "/v1.57/networks/app_default/connect", `{"Container":"other-web-1"}`},
		{"POST", "/v1.57/networks/create", `{"Name":"x","Labels":{"com.docker.compose.project":"other"}}`},
		{"POST", "/v1.57/volumes/create", `{"Name":"x","Labels":{"com.docker.compose.project":"app"},"DriverOpts":{"type":"none","o":"bind","device":"/"}}`},
		{"POST", "/v1.57/images/create?fromSrc=-&repo=evil", ""},
		{"POST", "/v1.57/images/create", ""},
	}
	before := len(f.requests())
	for _, c := range denied {
		if code, body := raw(g, "app", c.method, c.path, c.body); code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if got := f.requests()[before:]; len(got) != 0 {
		t.Fatalf("reached Docker: %v", got)
	}
}

var (
	busyboxID = "sha256:" + strings.Repeat("a", 64)
	nginxID   = "sha256:" + strings.Repeat("b", 64)
)

// A stack may point its own tag back at an image of the same repository, and remove unused
// images by ID; nothing that changes what another stack runs.
func TestImageTagAndRemove(t *testing.T) {
	g, f, _ := setup(t, "")
	for _, path := range []string{
		"/v1.57/images/" + busyboxID + "/tag?repo=docker.io%2Flibrary%2Fbusybox&tag=1.37",
		"/v1.57/images/" + busyboxID + "/tag?repo=busybox&tag=latest",
	} {
		if code, body := raw(g, "app", "POST", path, ""); code != http.StatusOK {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, body := raw(g, "app", "DELETE", "/v1.57/images/"+busyboxID+"?noprune=1", ""); code != http.StatusOK {
		t.Errorf("remove: %d %s", code, body)
	}
	before := len(f.requests())
	for _, c := range []struct{ stack, method, path string }{
		{"app", "POST", "/v1.57/images/" + busyboxID + "/tag?repo=nginx&tag=latest"}, // another repository
		{"app", "POST", "/v1.57/images/" + nginxID + "/tag?repo=nginx&tag=latest"},   // another stack runs nginx:latest
		{"app", "POST", "/v1.57/images/" + nginxID + "/tag?repo=docker.io/library/nginx&tag=latest"},
		{"app", "POST", "/v1.57/images/busybox:1.36/tag?repo=busybox&tag=1.37"}, // by name
		{"app", "POST", "/v1.57/images/" + busyboxID + "/tag?repo=busybox"},     // no tag: latest
		{"app", "POST", "/v1.57/images/" + busyboxID + "/tag?repo=busybox@sha256:x&tag=1"},
		{"app", "POST", "/v1.57/images/sha256:" + strings.Repeat("e", 64) + "/tag?repo=busybox&tag=1"}, // unknown
		{"", "POST", "/v1.57/images/" + busyboxID + "/tag?repo=busybox&tag=1.37"},
		{"app", "DELETE", "/v1.57/images/" + busyboxID + "?force=1"},
		{"app", "DELETE", "/v1.57/images/" + busyboxID + "?force=true"},
		{"app", "DELETE", "/v1.57/images/sha256:abc"},
		{"", "DELETE", "/v1.57/images/" + busyboxID},
	} {
		if code, body := raw(g, c.stack, c.method, c.path, ""); code != http.StatusForbidden {
			t.Errorf("%q %s %s: %d %s", c.stack, c.method, c.path, code, body)
		}
	}
	if got := f.requests()[before:]; len(got) != 0 {
		t.Fatalf("reached Docker: %v", got)
	}
}

func TestExec(t *testing.T) {
	g, f, _ := setup(t, "stacks:\n  app:\n    privileged: true\n")
	if code, body := raw(g, "app", "POST", "/v1.57/containers/app-web-1/exec", `{"Cmd":["sh"]}`); code != http.StatusOK {
		t.Fatalf("plain exec: %d %s", code, body)
	}
	// Snapshots read a stack's data through the archive API.
	if code, body := raw(g, "app", "GET", "/v1.57/containers/app-web-1/archive?path=/data", ""); code != http.StatusOK {
		t.Fatalf("archive of a plain container: %d %s", code, body)
	}
	for name, c := range map[string]struct{ path, body string }{
		"into a privileged container": {"/v1.57/containers/app-priv-1/exec", `{"Cmd":["sh"]}`},
		"another stack":               {"/v1.57/containers/other-web-1/exec", `{"Cmd":["sh"]}`},
		"start another stack's exec":  {"/v1.57/exec/e-other/start", `{}`},
		"files into privileged":       {"/v1.57/containers/app-priv-1/archive?path=/", ""},
		"files out of privileged":     {"/v1.57/containers/app-priv-1/archive?path=/data", ""},
	} {
		method := "POST"
		if strings.HasSuffix(c.path, "path=/") {
			method = "PUT"
		} else if strings.HasSuffix(c.path, "path=/data") {
			method = "GET"
		}
		if code, body := raw(g, "app", method, c.path, c.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if got := f.requests(); len(got) != 2 {
		t.Fatalf("reached Docker: %v", got)
	}
}

// Snapshots copy a stack's own data even where shells are refused, and nothing else.
func TestArchiveOfOwnDataWithGrantedRights(t *testing.T) {
	g, f, dir := setup(t, "stacks:\n  app:\n    privileged: true\n    binds: [/srv/app]\n")
	c := f.inspect["app-priv-1"]
	c.Mounts = []container.MountPoint{
		{Type: "volume", Name: "app_data", Destination: "/data"},
		{Type: "volume", Name: "other_data", Destination: "/foreign"},
		{Type: "bind", Source: filepath.Join(dir, "stacks", "app", "conf"), Destination: "/conf"},
		{Type: "bind", Source: "/etc", Destination: "/host"},
		{Type: "volume", Name: "app_data", Destination: "/outer"},
		{Type: "bind", Source: "/etc", Destination: "/outer/host"},
		{Type: "bind", Source: "/srv/app/data", Destination: "/granted"},
	}
	f.inspect["app-priv-1"] = c
	for path, want := range map[string]int{
		"/data": 200, "/conf": 200, "/granted": 200, "/foreign": 403, "/host": 403, "/outer": 403, "/": 403, "/data/..": 403, "/data/x": 403,
	} {
		for _, method := range []string{"GET", "PUT"} {
			if code, body := raw(g, "app", method, "/v1.57/containers/app-priv-1/archive?path="+path, ""); code != want {
				t.Errorf("%s %s: %d %s", method, path, code, body)
			}
		}
	}
}

func TestHijackedStreamsGoThroughTheGuard(t *testing.T) {
	g, f, _ := setup(t, "")
	c, err := g.Client("app")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.ExecAttach(context.Background(), "e-app", client.ExecAttachOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	io.WriteString(res.Conn, "hello\n")
	line, err := bufio.NewReader(res.Reader).ReadString('\n')
	if err != nil || line != "echo:hello\n" {
		t.Fatalf("stream: %q %v", line, err)
	}
	if got := f.requests(); len(got) != 1 || got[0] != "POST /exec/e-app/start" {
		t.Fatalf("got %v", got)
	}
	// The same call for another stack's exec is refused before any stream opens.
	if _, err := c.ExecAttach(context.Background(), "e-other", client.ExecAttachOptions{}); err == nil {
		t.Fatal("attached to another stack's exec")
	}
}

func TestReadOnlyMode(t *testing.T) {
	g, f, _ := setup(t, "mode: read-only\n")
	if code, _ := raw(g, "app", "POST", "/v1.57/containers/app-web-1/stop", ""); code != http.StatusForbidden {
		t.Fatalf("stop on a read-only host: %d", code)
	}
	if code, _ := raw(g, "app", "GET", "/v1.57/containers/json", ""); code != http.StatusOK {
		t.Fatalf("list on a read-only host: %d", code)
	}
	if len(f.requests()) != 0 {
		t.Fatal(f.requests())
	}
}

// Compose probes engine extensions over gRPC before every down; through the guard they must look
// switched off (Unimplemented), not broken, or Compose warns about it each time.
func TestEngineExtensionsLookSwitchedOff(t *testing.T) {
	g, _, _ := setup(t, "")
	conn, err := grpc.NewClient("passthrough:///docker",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return g.ln.dial(ctx, "app") }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	err = conn.Invoke(t.Context(), "/moby.jobs.v0.Jobs/List", &emptypb.Empty{}, &emptypb.Empty{})
	if code := status.Code(err); code != codes.Unimplemented {
		t.Fatalf("got %v (%v), want Unimplemented", code, err)
	}
}
