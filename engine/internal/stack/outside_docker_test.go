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

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// outsideStack is v1 and v2 with their bind moved to a folder outside the stack directory that the
// policy grants, as an adopted stack has it.
type outsideStack struct {
	m                   *Manager
	out, v1, v2, v1next string
}

func newOutsideStack(t *testing.T, skip ...string) outsideStack {
	t.Helper()
	out, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out = filepath.Join(out, "data")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	// Removed before the manager's own cleanup: containers write root-owned files.
	m := newManagerWith(t, &policy.File{Mode: "manage", Stacks: map[string]policy.Allow{
		"wd-crash": {Binds: []string{out}, SkipSnapshot: skip},
	}})
	t.Cleanup(func() {
		exec.Command("docker", "run", "--rm", "-v", out+":/s", "busybox:1.37", "sh", "-c", "rm -rf /s/* /s/.[!.]*").Run()
	})
	move := strings.NewReplacer("./bind:/bind", out+":/bind", "touch /data/extra;", "touch /data/extra /bind/extra;")
	return outsideStack{m: m, out: out, v1: move.Replace(v1), v2: move.Replace(v2), v1next: strings.Replace(move.Replace(v1), "    image:", "    labels: [next=1]\n    image:", 1)}
}

func (s outsideStack) has(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.out, name))
	if errors.Is(err, os.ErrNotExist) {
		return "(none)"
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func (s outsideStack) write(t *testing.T, name, content string) {
	t.Helper()
	sh(t, "run", "--rm", "-v", s.out+":/s", "busybox:1.37", "sh", "-c", "echo "+content+" > /s/"+name)
}

// A failed deploy and an undo with data put a granted folder back as it was.
func TestOutsideFolderRollbackAndUndo(t *testing.T) {
	s := newOutsideStack(t)
	ctx := context.Background()
	deploy(t, s.m, "wd-crash", s.v1)
	if r := deploy(t, s.m, "wd-crash", s.v2); r.Outcome != "rolled-back" {
		t.Fatalf("outcome: %+v", r)
	}
	if v, extra := s.has(t, "v"), s.has(t, "extra"); v != "v1" || extra != "(none)" {
		t.Fatalf("after the rollback: v=%q extra=%q", v, extra)
	}

	if r := deploy(t, s.m, "wd-crash", s.v1next); r.Outcome != "deployed" {
		t.Fatalf("outcome: %+v", r)
	}
	s.write(t, "later", "written-after")
	s.write(t, "v", "changed")
	h, err := s.m.History("wd-crash")
	if err != nil {
		t.Fatal(err)
	}
	r := Restore{ID: h[0].ID, Data: true}
	p, err := s.m.PlanRestore(ctx, "wd-crash", r)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Snapshot.Skipped) != 0 {
		t.Fatalf("skipped: %+v", p.Snapshot.Skipped)
	}
	if res, err := s.m.Deploy(ctx, "wd-crash", nil, p.Hash, DeployOptions{Restore: &r}); err != nil || res.Outcome != "deployed" {
		t.Fatalf("undo: %+v %v", res, err)
	}
	if v, later := s.has(t, "v"), s.has(t, "later"); v != "v1" || later != "(none)" {
		t.Errorf("after the undo: v=%q later=%q", v, later)
	}
}

// Killed while rolling back, the agent finishes the job when it starts again.
func TestOutsideFolderCrashInRollback(t *testing.T) {
	s := newOutsideStack(t)
	ctx := context.Background()
	deploy(t, s.m, "wd-crash", s.v1)
	p, err := s.m.Plan(ctx, "wd-crash", proposal(s.v2))
	if err != nil {
		t.Fatal(err)
	}
	s.m.crashAt = phaseRollback
	if _, err := s.m.Deploy(ctx, "wd-crash", proposal(s.v2), p.Hash, DeployOptions{}); !errors.Is(err, errCrash) {
		t.Fatalf("crash: %v", err)
	}
	s.m.crashAt = ""
	if err := s.m.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if v, extra := s.has(t, "v"), s.has(t, "extra"); v != "v1" || extra != "(none)" {
		t.Errorf("after recovering: v=%q extra=%q", v, extra)
	}
}

// What is not this stack's alone, or the policy leaves out, is never emptied.
func TestOutsideFolderLeftAlone(t *testing.T) {
	for name, c := range map[string]struct {
		share bool
		want  string
	}{
		"shared":        {true, "mounts it too"},
		"skip_snapshot": {false, "skip_snapshot"},
	} {
		t.Run(name, func(t *testing.T) {
			var s outsideStack
			if c.share {
				s = newOutsideStack(t)
				sh(t, "run", "-d", "--name", "wd-shares-1", "-v", s.out+":/s:ro", "busybox:1.37", "sleep", "600")
				t.Cleanup(func() { exec.Command("docker", "rm", "-f", "wd-shares-1").Run() })
			} else {
				tmp, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				s = newOutsideStack(t, filepath.Dir(tmp)) // above every folder of this test
			}
			deploy(t, s.m, "wd-crash", s.v1)
			p, err := s.m.Plan(context.Background(), "wd-crash", proposal(s.v2))
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Snapshot.Skipped) != 1 || p.Snapshot.Skipped[0].Path != s.out || !strings.Contains(p.Snapshot.Skipped[0].Reason, c.want) {
				t.Fatalf("skipped: %+v", p.Snapshot.Skipped)
			}
			if r := deploy(t, s.m, "wd-crash", s.v2); r.Outcome != "rolled-back" {
				t.Fatalf("outcome: %+v", r)
			}
			if v, extra := s.has(t, "v"), s.has(t, "extra"); v != "corrupt" || extra == "(none)" {
				t.Errorf("a folder left out was touched: v=%q extra=%q", v, extra)
			}
		})
	}
}
