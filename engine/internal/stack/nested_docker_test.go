//go:build docker

package stack

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A file in a subdirectory is written, put back by a rollback and by an undo, like a top-level one.
func TestNestedFiles(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	compose := "services:\n  app:\n    image: busybox:1.37\n    command: [\"sh\", \"-c\", \"[ \\\"$$V\\\" != bad ] && sleep 600\"]\n    env_file: conf/app.env\n"
	files := func(v string) map[string][]byte {
		return map[string][]byte{"compose.yaml": []byte(compose), "conf/app.env": []byte("V=" + v + "\n")}
	}
	run := func(f map[string][]byte) *Result {
		t.Helper()
		p, err := m.Plan(ctx, "wd-app", f)
		if err != nil {
			t.Fatal(err)
		}
		r, err := m.Deploy(ctx, "wd-app", f, p.Hash, DeployOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	env := func() string {
		b, _ := os.ReadFile(filepath.Join(m.StacksDir, "wd-app", "conf", "app.env"))
		return string(b)
	}
	if r := run(files("one")); r.Outcome != "deployed" {
		t.Fatalf("one: %+v", r)
	}
	if got, err := m.Files("wd-app"); err != nil || got["conf/app.env"] != "V=one\n" {
		t.Fatalf("files: %v %v", got, err)
	}
	if r := run(files("bad")); r.Outcome != "rolled-back" || env() != "V=one\n" {
		t.Fatalf("bad: %+v, conf/app.env %q", r, env())
	}
	if r := run(files("two")); r.Outcome != "deployed" || env() != "V=two\n" {
		t.Fatalf("two: %+v", r)
	}
	h, _ := m.History("wd-app")
	if r := restoreOK(t, m, "wd-app", Restore{ID: h[0].ID}); r.Outcome != "deployed" || env() != "V=one\n" {
		t.Fatalf("undo: %+v, conf/app.env %q", r, env())
	}
}
