//go:build docker

package stack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const breaks = "sleep 1; exit 3"

// A hardened container (read-only root) and a config file bound on its own must roll back too.
func TestRollbackReadOnlyRootAndFileBind(t *testing.T) {
	yaml := func(cmd string) string {
		return `services:
  app:
    image: busybox:1.37
    read_only: true
    command: ["sh", "-c", "` + cmd + `"]
    volumes: [data:/data, ./app.conf:/etc/app.conf]
volumes:
  data: {}
`
	}
	m := newManager(t)
	dir := filepath.Join(m.StacksDir, "wd-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "app.conf")
	if err := os.WriteFile(conf, []byte("v1"), 0o640); err != nil {
		t.Fatal(err)
	}
	if r := deploy(t, m, "wd-app", yaml("echo v1 > /data/v; ln /data/v /data/hard; chmod 0711 /data; sleep 600")); r.Outcome != "deployed" {
		t.Fatalf("v1: %+v", r)
	}
	if r := deploy(t, m, "wd-app", yaml("echo bad > /data/v; echo bad > /etc/app.conf; "+breaks)); r.Outcome != "rolled-back" {
		t.Fatalf("v2: %+v", r)
	}
	if got := sh(t, "exec", "wd-app-app-1", "sh", "-c", "cat /data/v /data/hard /etc/app.conf; stat -c %a /data"); strings.Join(strings.Fields(got), " ") != "v1 v1 v1 711" && strings.Join(strings.Fields(got), " ") != "v1 v1 v1711" {
		t.Errorf("after the rollback: %q", got)
	}
	if fi, err := os.Lstat(conf); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o640 {
		t.Errorf("app.conf: %v %v", fi, err)
	}
}

// A stack somebody started elsewhere is read-only, also when a new stack takes its name.
func TestDeployDoesNotTakeOverAnExternalStack(t *testing.T) {
	m := newManager(t)
	sh(t, "run", "-d", "--name", "wd-foreign-x-1", "--label", "com.docker.compose.project=wd-foreign", "busybox:1.37", "sleep", "600")
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "wd-foreign-x-1").Run() })
	if p, err := m.Plan(context.Background(), "wd-foreign", proposal(v1)); err == nil {
		t.Fatalf("planned over a stack started elsewhere: %+v", p)
	}
}

// Rights from policy.yaml refuse shells, not the deploy's own snapshot and restore.
func TestSnapshotOfAStackWithGrantedRights(t *testing.T) {
	yaml := func(cmd string) string {
		return `services:
  app:
    image: busybox:1.37
    cap_add: [NET_ADMIN]
    command: ["sh", "-c", "` + cmd + `"]
    volumes: [data:/data]
volumes:
  data: {}
`
	}
	m := newManagerWith(t, &policy.File{Mode: "manage", Stacks: map[string]policy.Allow{"wd-app": {CapAdd: []string{"NET_ADMIN"}}}})
	if r := deploy(t, m, "wd-app", yaml("[ -f /data/v ] || echo v1 > /data/v; sleep 600")); r.Outcome != "deployed" {
		t.Fatalf("v1: %+v", r)
	}
	if r := deploy(t, m, "wd-app", yaml("echo bad > /data/v; "+breaks)); r.Outcome != "rolled-back" || !strings.Contains(r.Reason, "code 3") {
		t.Fatalf("v2: %+v", r)
	}
	if got := sh(t, "exec", "wd-app-app-1", "cat", "/data/v"); got != "v1" {
		t.Errorf("data after the rollback: %q", got)
	}
	if r := deploy(t, m, "wd-app", yaml("sleep 601")); r.Outcome != "deployed" {
		t.Fatalf("v3: %+v", r)
	}
}

func TestGate(t *testing.T) {
	m := newManager(t)
	// A job that finishes is a success, whether or not it would be retried on failure.
	job := "services:\n  x:\n    image: busybox:1.37\n    command: ['true']\n    restart: on-failure\n"
	if r := deploy(t, m, "wd-sick", job); r.Outcome != "deployed" {
		t.Fatalf("finished job: %+v", r)
	}
	// Scaling up must not judge the replica that was already there by its past.
	one := "services:\n  x:\n    image: busybox:1.37\n    restart: always\n    command: ['sh', '-c', 'sleep 600; true']\n"
	if r := deploy(t, m, "wd-app", one); r.Outcome != "deployed" {
		t.Fatalf("one replica: %+v", r)
	}
	exec.Command("docker", "exec", "wd-app-x-1", "pkill", "sleep").Run()
	time.Sleep(2 * time.Second)
	if got := sh(t, "inspect", "-f", "{{.RestartCount}}", "wd-app-x-1"); got != "1" {
		t.Fatalf("restart count %s", got)
	}
	if r := deploy(t, m, "wd-app", strings.Replace(one, "    restart", "    scale: 2\n    restart", 1)); r.Outcome != "deployed" {
		t.Fatalf("two replicas: %+v", r)
	}
	// A container slow to turn healthy, within its own start_period.
	slow := "services:\n  x:\n    image: busybox:1.37\n    command: ['sh', '-c', 'sleep 6; touch /ok; sleep 600']\n" +
		"    healthcheck: {test: ['CMD', 'test', '-f', '/ok'], interval: 1s, retries: 1, start_period: 30s}\n"
	if r := deploy(t, m, "wd-drift", slow); r.Outcome != "deployed" {
		t.Fatalf("slow starter: %+v", r)
	}
}
