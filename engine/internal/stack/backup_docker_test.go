//go:build docker

package stack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
)

func withBackups(t *testing.T, m *Manager, dest, host string) {
	t.Helper()
	cfg, err := backup.Parse([]byte("password: correct horse battery\ndestination: { folder: " + dest + " }\n"))
	if err != nil {
		t.Fatal(err)
	}
	m.EnableBackups(cfg, host)
}

func started(t *testing.T, stack string) {
	t.Helper()
	for range 40 {
		if sh(t, "exec", stack+"-app-1", "sh", "-c", "cat /data/v 2>/dev/null || true") != "" {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("the stack never wrote its data")
}

func TestBackupRestoreAndMoveToAnotherHost(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	dest := t.TempDir()
	withBackups(t, m, dest, "alpha")
	deploy(t, m, "wd-app", v1)
	started(t, "wd-app")

	r, err := m.BackupNow(ctx, "wd-app", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != "backed-up" {
		t.Fatalf("%+v", r)
	}
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-app-app-1"); got != "running" {
		t.Fatalf("after the backup the container is %s", got)
	}
	h, _ := m.History("wd-app")
	if h[0].ID != r.ID || h[0].Trigger != "backup" || !h[0].Data {
		t.Fatalf("history: %+v", h[0])
	}

	sh(t, "exec", "wd-app-app-1", "sh", "-c", "echo lost > /data/v; touch /data/extra; echo lost > /bind/v")
	if res := restoreOK(t, m, "wd-app", Restore{ID: r.ID, Data: true}); res.Outcome != "deployed" {
		t.Fatalf("restoring the backup: %+v", res)
	}
	v1Intact(t, m, "wd-app")

	if err := m.uploadPending(ctx, "wd-app"); err != nil {
		t.Fatal(err)
	}
	copies, err := m.Copies(ctx, "wd-app")
	if err != nil {
		t.Fatal(err)
	}
	key := ""
	for _, c := range copies {
		if c.ID == r.ID && c.Trigger == "backup" && c.Host == "alpha" {
			key = c.Key
		}
	}
	if key == "" {
		t.Fatalf("the backup is not among the copies: %+v", copies)
	}

	// The host is gone: nothing of the stack is left but the copy.
	sh(t, "rm", "-f", "wd-app-app-1")
	sh(t, "volume", "rm", "wd-app_data")
	m2 := newManager(t)
	withBackups(t, m2, dest, "bravo")
	id, err := m2.Fetch(ctx, "wd-app", key)
	if err != nil {
		t.Fatal(err)
	}
	if id != r.ID {
		t.Fatalf("fetched %s, want %s", id, r.ID)
	}
	if res := restoreOK(t, m2, "wd-app", Restore{ID: id, Data: true}); res.Outcome != "deployed" {
		t.Fatalf("restoring on the new host: %+v", res)
	}
	v1Intact(t, m2, "wd-app")
}

func TestBackupCrashRestartsWithoutDeploying(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	withBackups(t, m, t.TempDir(), "alpha")
	deploy(t, m, "wd-crash", v1)
	started(t, "wd-crash")
	// An edit nobody deployed yet. Coming back from a crashed backup must not apply it.
	if err := os.WriteFile(filepath.Join(m.StacksDir, "wd-crash", "compose.yaml"), []byte(v2), 0o644); err != nil {
		t.Fatal(err)
	}

	m.crashAt = crashStopped
	if _, err := m.BackupNow(ctx, "wd-crash", ""); !errors.Is(err, errCrash) {
		t.Fatalf("%v", err)
	}
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-crash-app-1"); got != "exited" {
		t.Fatalf("during the copy the container is %s", got)
	}
	before := sh(t, "inspect", "-f", "{{.Id}}", "wd-crash-app-1")
	m.crashAt = ""
	if err := m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, "inspect", "-f", "{{.Id}} {{.State.Status}}", "wd-crash-app-1"); got != before+" running" {
		t.Fatalf("after recovery: %s, want the same container running", got)
	}
	if got := sh(t, "exec", "wd-crash-app-1", "cat", "/data/v"); got != "v1" {
		t.Errorf("data: %q", got)
	}
	if _, err := os.Stat(m.journalPath("wd-crash")); !os.IsNotExist(err) {
		t.Errorf("the journal is still there: %v", err)
	}
	if h, _ := m.History("wd-crash"); len(h) != 1 {
		t.Errorf("a backup that never finished is in the history: %+v", h)
	}
}

func TestDrill(t *testing.T) {
	ctx := context.Background()
	m := newManager(t)
	withBackups(t, m, t.TempDir(), "alpha")
	// The published port is taken by the real stack, so a drill that kept it could not start.
	compose := `services:
  app:
    image: busybox:1.37
    command: ["sh", "-c", "test -f /data/v || echo v1 > /data/v; grep -q v1 /data/v && exec sleep 600; exit 3"]
    ports: ["127.0.0.1:18931:80"]
    stop_grace_period: 1s
    volumes: [data:/data]
volumes:
  data: {}
`
	deploy(t, m, "wd-app", compose)
	started(t, "wd-app")
	take := func() {
		t.Helper()
		if _, err := m.BackupNow(ctx, "wd-app", ""); err != nil {
			t.Fatal(err)
		}
		if err := m.uploadPending(ctx, "wd-app"); err != nil {
			t.Fatal(err)
		}
	}
	gone := func() {
		t.Helper()
		if got := sh(t, "ps", "-aq", "-f", "label=com.docker.compose.project=wddrill_wd-app"); got != "" {
			t.Errorf("the drill left containers: %s", got)
		}
		if got := sh(t, "volume", "ls", "-q", "-f", "label=com.docker.compose.project=wddrill_wd-app"); got != "" {
			t.Errorf("the drill left volumes: %s", got)
		}
		if _, err := os.Stat(filepath.Join(m.StacksDir, "wddrill_wd-app")); !os.IsNotExist(err) {
			t.Errorf("the drill left its folder: %v", err)
		}
	}

	take()
	if res := m.Drill(ctx, "wd-app"); !res.OK {
		t.Fatalf("a good copy: %+v", res)
	}
	gone()
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-app-app-1"); got != "running" {
		t.Fatalf("the real stack is %s after a drill", got)
	}

	// Data the app cannot start on. The drill only fails if it really booted on the copy's data.
	sh(t, "exec", "wd-app-app-1", "sh", "-c", "echo bad > /data/v")
	take()
	if res := m.Drill(ctx, "wd-app"); res.OK || res.Reason == "" {
		t.Fatalf("a copy that does not boot passed its drill: %+v", res)
	}
	gone()

	// The agent dies mid-drill: the next start cleans up.
	m.crashAt = "drill"
	m.Drill(ctx, "wd-app")
	m.crashAt = ""
	if got := sh(t, "ps", "-aq", "-f", "label=com.docker.compose.project=wddrill_wd-app"); got == "" {
		t.Fatal("the crash left nothing behind, so this checks nothing")
	}
	m.recoverDrills(ctx)
	gone()
}
