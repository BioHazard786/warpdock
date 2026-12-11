//go:build docker

package stack

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/compose/v5/pkg/api"

	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// v1 writes its data once; v2 corrupts it, leaves an extra file and dies.
const (
	v1 = `services:
  app:
    image: busybox:1.37
    command: ["sh", "-c", "[ -f /data/v ] || { echo v1 > /data/v; echo v1 > /bind/v; chown 1234:1234 /data/v; }; sleep 600"]
    volumes: [data:/data, ./bind:/bind]
volumes:
  data: {}
`
	v2 = `services:
  app:
    image: busybox:1.37
    command: ["sh", "-c", "echo corrupt > /data/v; echo corrupt > /bind/v; touch /data/extra; sleep 1; exit 3"]
    volumes: [data:/data, ./bind:/bind]
volumes:
  data: {}
`
)

func newManager(t *testing.T) *Manager {
	t.Helper()
	return newManagerWith(t, &policy.File{Mode: "manage"})
}

func newManagerWith(t *testing.T, pol *policy.File) *Manager {
	t.Helper()
	stacks, data := t.TempDir(), t.TempDir()
	g, err := guard.New("/var/run/docker.sock", pol, stacks)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Guard: g, StacksDir: stacks, DataDir: data, Self: "warpdock", Window: 4 * time.Second}
	t.Cleanup(func() {
		for _, s := range []string{"wd-app", "wd-bad", "wd-drift", "wd-sick", "wd-crash"} {
			if c, err := g.Client(s); err == nil {
				if svc, _, err := newCompose(c, nil); err == nil {
					svc.Down(context.Background(), s, api.DownOptions{Volumes: true, RemoveOrphans: true})
				}
			}
		}
		g.Close()
		// Containers wrote root-owned files into the stacks; only Docker can delete them.
		exec.Command("docker", "run", "--rm", "-v", stacks+":/s", "busybox:1.37", "sh", "-c", "rm -rf /s/* /s/.[!.]*").Run()
	})
	return m
}

func proposal(compose string) map[string][]byte {
	return map[string][]byte{"compose.yaml": []byte(compose)}
}

func deploy(t *testing.T, m *Manager, stack, compose string) *Result {
	t.Helper()
	ctx := context.Background()
	p, err := m.Plan(ctx, stack, proposal(compose))
	if err != nil {
		t.Fatal(err)
	}
	r, err := m.Deploy(ctx, stack, proposal(compose), p.Hash, DeployOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func sh(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// v1Intact checks the stack runs v1 with v1's data and files.
func v1Intact(t *testing.T, m *Manager, stack string) {
	t.Helper()
	c := stack + "-app-1"
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", c); got != "running" {
		t.Errorf("container is %s", got)
	}
	if got := sh(t, "exec", c, "cat", "/data/v"); got != "v1" {
		t.Errorf("volume data: %q", got)
	}
	if got := sh(t, "exec", c, "stat", "-c", "%u", "/data/v"); got != "1234" {
		t.Errorf("owner lost: %s", got)
	}
	if out, _ := exec.Command("docker", "exec", c, "ls", "/data/extra").CombinedOutput(); !strings.Contains(string(out), "No such file") {
		t.Errorf("the failed version's file survived: %s", out)
	}
	if got := sh(t, "exec", c, "cat", "/bind/v"); got != "v1" {
		t.Errorf("bind data: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(m.StacksDir, stack, "compose.yaml")); string(b) != v1 {
		t.Errorf("compose.yaml not restored:\n%s", b)
	}
}

func TestDeployAndRollback(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()

	p, err := m.Plan(ctx, "wd-app", proposal(v1))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Changes) != 1 || p.Changes[0].Kind != "added" || len(p.Recreate) != 1 || len(p.Violations) != 0 {
		t.Fatalf("plan: %+v", p)
	}
	if out := sh(t, "ps", "-aq", "--filter", "label=com.docker.compose.project=wd-app"); out != "" {
		t.Fatal("planning created containers")
	}
	if r := deploy(t, m, "wd-app", v1); r.Outcome != "deployed" {
		t.Fatalf("v1: %+v", r)
	}
	if p, err := m.Plan(ctx, "wd-app", nil); err != nil || p.Drift || len(p.Changes) != 0 {
		t.Fatalf("unchanged stack: %+v %v", p, err)
	}

	os.WriteFile(filepath.Join(m.StacksDir, "wd-app", "notes.txt"), []byte("kept"), 0o644)
	p, err = m.Plan(ctx, "wd-app", proposal(v2))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Snapshot.Mounts) != 2 || p.Snapshot.Stop[0] != "app" {
		t.Fatalf("snapshot plan: %+v", p.Snapshot)
	}
	r, err := m.Deploy(ctx, "wd-app", proposal(v2), p.Hash, DeployOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != "rolled-back" || !strings.Contains(r.Reason, "code 3") {
		t.Fatalf("v2: %+v", r)
	}
	v1Intact(t, m, "wd-app")

	// The failed version's data is kept.
	failed, _ := filepath.Glob(filepath.Join(m.DataDir, "snapshots", "wd-app", "*", "failed", "*.tar"))
	aside, _ := filepath.Glob(filepath.Join(m.StacksDir, "wd-app", ".bind.failed-*", "v"))
	if len(failed) != 1 || len(aside) != 1 {
		t.Errorf("failed state not kept: %v %v", failed, aside)
	}
	if _, err := os.Stat(filepath.Join(m.DataDir, "journal", "wd-app.json")); !errors.Is(err, os.ErrNotExist) {
		t.Error("journal left behind")
	}

	h, err := m.History("wd-app")
	if err != nil || len(h) != 2 || h[0].Outcome != "rolled-back" || !h[0].Data || len(h[0].Changes) != 1 ||
		h[1].Outcome != "deployed" || h[1].Data || h[1].Changes[0].Kind != "added" {
		t.Fatalf("history: %v %+v", err, h)
	}
	if b, _ := os.ReadFile(filepath.Join(m.DataDir, "snapshots", "wd-app", h[0].ID, "files", "notes.txt")); string(b) != "kept" {
		t.Error("the stack's other files were not kept with the snapshot")
	}
}

func TestDeployRefusals(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	if _, err := m.Deploy(ctx, "wd-app", proposal(v1), "not-the-plan", DeployOptions{}); !errors.Is(err, ErrPlanChanged) {
		t.Errorf("stale plan: %v", err)
	}
	bad := "services:\n  x:\n    image: busybox:1.37\n    privileged: true\n"
	p, err := m.Plan(ctx, "wd-bad", proposal(bad))
	if err != nil || len(p.Violations) != 1 || p.Violations[0].Service != "x" || p.Violations[0].Allow != "privileged: true" {
		t.Fatalf("violations: %+v %v", p, err)
	}
	if _, err := m.Deploy(ctx, "wd-bad", proposal(bad), p.Hash, DeployOptions{}); err == nil {
		t.Error("deployed a plan that breaks the policy")
	}
	if _, err := m.Deploy(ctx, "warpdock", proposal(v1), "", DeployOptions{}); err == nil {
		t.Error("changed its own stack")
	}
}

func TestDrift(t *testing.T) {
	m := newManager(t)
	deploy(t, m, "wd-drift", v1)
	sh(t, "rm", "-f", "wd-drift-app-1")
	p, err := m.Plan(context.Background(), "wd-drift", nil)
	if err != nil || !p.Drift {
		t.Fatalf("a removed container is drift: %+v %v", p, err)
	}
}

func TestUnhealthyFirstDeployIsRemoved(t *testing.T) {
	m := newManager(t)
	sick := "services:\n  x:\n    image: busybox:1.37\n    command: [sleep, '600']\n    healthcheck: {test: ['CMD', 'false'], interval: 1s, retries: 1}\n"
	r := deploy(t, m, "wd-sick", sick)
	if r.Outcome != "rolled-back" || !strings.Contains(r.Reason, "unhealthy") {
		t.Fatalf("%+v", r)
	}
	if out := sh(t, "ps", "-aq", "--filter", "label=com.docker.compose.project=wd-sick"); out != "" {
		t.Error("a first deploy that failed left containers")
	}
	if _, err := os.Stat(filepath.Join(m.StacksDir, "wd-sick", "compose.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the new compose.yaml was kept")
	}
}

func TestRecoverAfterCrashAtEveryPhase(t *testing.T) {
	for _, phase := range []string{phaseSnapshot, phaseApply, phaseGate, phaseRollback} {
		t.Run(phase, func(t *testing.T) {
			m := newManager(t)
			ctx := context.Background()
			deploy(t, m, "wd-crash", v1)
			p, err := m.Plan(ctx, "wd-crash", proposal(v2))
			if err != nil {
				t.Fatal(err)
			}
			m.crashAt = phase
			if _, err := m.Deploy(ctx, "wd-crash", proposal(v2), p.Hash, DeployOptions{}); !errors.Is(err, errCrash) {
				t.Fatalf("crash: %v", err)
			}
			m.crashAt = ""
			if _, err := m.Plan(ctx, "wd-crash", proposal(v1)); err == nil {
				if _, err := m.Deploy(ctx, "wd-crash", proposal(v1), "", DeployOptions{}); err == nil || errors.Is(err, ErrPlanChanged) {
					t.Errorf("deployed over an unfinished deploy: %v", err)
				}
			}
			if err := m.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			v1Intact(t, m, "wd-crash")
		})
	}
}

// A dropped panel connection cancels the caller's context; the deploy must still finish.
func TestDeployOutlivesItsCaller(t *testing.T) {
	m := newManager(t)
	p, err := m.Plan(context.Background(), "wd-app", proposal(v1))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // shorter than the 4s gate
	defer cancel()
	r, err := m.Deploy(ctx, "wd-app", proposal(v1), p.Hash, DeployOptions{})
	if err != nil || r.Outcome != "deployed" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestInventoryAndActions(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	deploy(t, m, "wd-app", v1)
	sh(t, "run", "-d", "--name", "wd-foreign-x-1", "--label", "com.docker.compose.project=wd-foreign", "busybox:1.37", "sleep", "600")
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "wd-foreign-x-1").Run() })

	inv, err := m.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var app, foreign *StackInfo
	for i, s := range inv.Stacks {
		switch s.Name {
		case "wd-app":
			app = &inv.Stacks[i]
		case "wd-foreign":
			foreign = &inv.Stacks[i]
		}
	}
	if app == nil || !app.Managed || len(app.Containers) != 1 || app.Containers[0].State != "running" || app.Containers[0].Service != "app" || app.Containers[0].Health != "" {
		t.Fatalf("managed stack: %+v", app)
	}
	if foreign == nil || foreign.Managed {
		t.Fatalf("foreign stack: %+v", foreign)
	}

	if err := m.Action(ctx, "wd-app", "stop"); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-app-app-1"); got != "exited" {
		t.Errorf("after stop: %s", got)
	}
	if err := m.Action(ctx, "wd-app", "start"); err != nil {
		t.Fatal(err)
	}
	if err := m.ContainerAction(ctx, "wd-app-app-1", "restart"); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-app-app-1"); got != "running" {
		t.Errorf("after start and restart: %s", got)
	}
	for name, err := range map[string]error{
		"foreign stack":     m.Action(ctx, "wd-foreign", "stop"),
		"foreign container": m.ContainerAction(ctx, "wd-foreign-x-1", "stop"),
		"own stack":         m.Action(ctx, "warpdock", "down"),
		"unknown op":        m.Action(ctx, "wd-app", "explode"),
	} {
		if err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	if err := m.Action(ctx, "wd-app", "down"); err != nil {
		t.Fatal(err)
	}
	if out := sh(t, "ps", "-aq", "--filter", "label=com.docker.compose.project=wd-app"); out != "" {
		t.Error("down left containers")
	}
}

// The deploy log tells what happened, and never an environment value.
func TestDeployLog(t *testing.T) {
	m := newManager(t)
	files := map[string][]byte{
		"compose.yaml": []byte("services:\n  app:\n    image: busybox:1.37\n    command: [sleep, '600']\n    environment: [SECRET]\n"),
		".env":         []byte("SECRET=hunter2\n"),
	}
	ctx := context.Background()
	p, err := m.Plan(ctx, "wd-app", files)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := m.Deploy(ctx, "wd-app", files, p.Hash, DeployOptions{}); err != nil || r.Outcome != "deployed" {
		t.Fatalf("%+v %v", r, err)
	}
	path, live, err := m.DeployLog("wd-app", "")
	if err != nil || live() {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"Writing .env", "Writing compose.yaml", "Health gate", "Deployed."} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "hunter2") {
		t.Errorf("a secret reached the log:\n%s", b)
	}
	// A deploy that fails before it changed anything (here, saving the old copy of a "file" that is
	// a directory) leaves nothing behind: a leftover would take the place of a kept snapshot.
	os.Mkdir(filepath.Join(m.StacksDir, "wd-app", "sub"), 0o755)
	files["sub"] = []byte("x")
	if p, err = m.Plan(ctx, "wd-app", files); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Deploy(ctx, "wd-app", files, p.Hash, DeployOptions{}); err == nil {
		t.Fatal("deployed over a directory")
	}
	if dirs, _ := os.ReadDir(filepath.Join(m.DataDir, "snapshots", "wd-app")); len(dirs) != 1 {
		t.Errorf("snapshots left behind: %v", dirs)
	}
}
