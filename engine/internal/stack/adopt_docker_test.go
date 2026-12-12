//go:build docker

package stack

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A project started with the docker compose CLI is adopted without recreating anything: same
// name, same volumes, its bind mounts where they were.
func TestAdoptARunningProject(t *testing.T) {
	const image = "busybox:1.35" // not on the host: compose pulls it
	exec.Command("docker", "rmi", image).Run()
	t.Cleanup(func() { exec.Command("docker", "rmi", image).Run() })
	old := filepath.Join(t.TempDir(), "myapp")
	writeTree(t, old, map[string]string{
		"compose.yaml": "services:\n  app:\n    image: " + image + "\n    command: [sleep, '600']\n    env_file: conf/app.env\n    volumes: [./data:/data, db:/db, ./conf:/conf:ro]\nvolumes:\n  db: {}\n",
		"conf/app.env": "A=1\n",
		"data/keep":    "x",
	})
	up := exec.Command("docker", "compose", "-p", "wd-app", "up", "-d", "--quiet-pull")
	up.Dir = old
	if out, err := up.CombinedOutput(); err != nil {
		t.Fatalf("compose up: %v %s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "compose", "-p", "wd-app", "down", "-v").Run() })
	m := newManager(t)
	ctx := context.Background()
	running, err := m.Unmanaged(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range running {
		found = found || (r.Project == "wd-app" && r.WorkingDir == old && r.Containers == 1)
	}
	if !found {
		t.Fatalf("not listed: %+v", running)
	}
	var out bytes.Buffer
	if err := m.Adopt(ctx, "wd-app", old, &out); err != nil {
		t.Fatal(err)
	}
	t.Log(out.String())
	// The binds outside the stack directory now need the policy's leave.
	for _, want := range []string{"nothing to recreate", "stacks:\n  wd-app:\n    binds: [", filepath.Join(old, "data")} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	// The writable bind outside the stack directory is named, with what snapshots need; the read-only one is not.
	if want := "Outside the stack directory: " + filepath.Join(old, "data") + ". "; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	if running, _ := m.Unmanaged(ctx); len(running) != 0 && running[0].Project == "wd-app" {
		t.Error("still listed as unmanaged")
	}
}
