//go:build docker

package stack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// v2good overwrites v1's data and keeps running: a deploy that goes through and that someone
// later wants undone.
const v2good = `services:
  app:
    image: busybox:1.37
    command: ["sh", "-c", "echo v2 > /data/v; echo v2 > /bind/v; sleep 600"]
    volumes: [data:/data, ./bind:/bind]
volumes:
  data: {}
`

func restoreOK(t *testing.T, m *Manager, stack string, r Restore) *Result {
	t.Helper()
	ctx := context.Background()
	p, err := m.PlanRestore(ctx, stack, r)
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Deploy(ctx, stack, nil, p.Hash, DeployOptions{Restore: &r})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// v2Data checks the stack runs with v2's data.
func v2Data(t *testing.T, stack string) {
	t.Helper()
	for _, f := range []string{"/data/v", "/bind/v"} {
		if got := sh(t, "exec", stack+"-app-1", "cat", f); got != "v2" {
			t.Errorf("%s: %q", f, got)
		}
	}
}

func TestRestore(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	deploy(t, m, "wd-app", v1)
	if r := deploy(t, m, "wd-app", v2good); r.Outcome != "deployed" {
		t.Fatalf("v2: %+v", r)
	}
	h, _ := m.History("wd-app")
	v2 := h[0].ID

	// Files and images only: v1 runs again on v2's data.
	if r := restoreOK(t, m, "wd-app", Restore{ID: v2}); r.Outcome != "deployed" {
		t.Fatalf("restore: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(m.StacksDir, "wd-app", "compose.yaml")); string(b) != v1 {
		t.Errorf("compose.yaml:\n%s", b)
	}
	v2Data(t, "wd-app")

	// With data: v1 and its data, as before v2.
	p, err := m.PlanRestore(ctx, "wd-app", Restore{ID: v2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Deploy(ctx, "wd-app", nil, p.Hash, DeployOptions{Restore: &Restore{ID: v2, Data: true}}); !errors.Is(err, ErrPlanChanged) {
		t.Errorf("a plan without data deployed with data: %v", err)
	}
	if r := restoreOK(t, m, "wd-app", Restore{ID: v2, Data: true}); r.Outcome != "deployed" {
		t.Fatalf("restore with data: %+v", r)
	}
	v1Intact(t, m, "wd-app")

	// And undo that: v2's data is back.
	h, _ = m.History("wd-app")
	if h[0].Trigger != "restore" || !h[0].Data {
		t.Fatalf("history: %+v", h[0])
	}
	if r := restoreOK(t, m, "wd-app", Restore{ID: h[0].ID, Data: true}); r.Outcome != "deployed" {
		t.Fatalf("undoing the restore: %+v", r)
	}
	v2Data(t, "wd-app")

	first := h[len(h)-1].ID // the first deploy: nothing ran before it, so no data
	for name, err := range map[string]error{
		"no data kept":   m.restoreErr(ctx, "wd-app", Restore{ID: first, Data: true}, DeployOptions{}),
		"skip snapshot":  m.restoreErr(ctx, "wd-app", Restore{ID: v2, Data: true}, DeployOptions{SkipSnapshot: true}),
		"unknown deploy": m.restoreErr(ctx, "wd-app", Restore{ID: "nope"}, DeployOptions{}),
		"path":           m.restoreErr(ctx, "wd-app", Restore{ID: "../wd-app/" + v2}, DeployOptions{}),
		"other stack":    m.restoreErr(ctx, "wd-other", Restore{ID: v2}, DeployOptions{}),
	} {
		if err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	if err := m.restoreErr(ctx, "wd-app", Restore{ID: first}, DeployOptions{}); !errors.Is(err, errFirstDeploy) {
		t.Errorf("undoing the first deploy: %v", err)
	}
	if _, err := m.Deploy(ctx, "wd-app", proposal(v1), "", DeployOptions{Restore: &Restore{ID: v2}}); err == nil {
		t.Error("a restore with files of its own was allowed")
	}
}

// restoreErr plans and deploys a restore, and returns the first error.
func (m *Manager) restoreErr(ctx context.Context, stack string, r Restore, o DeployOptions) error {
	p, err := m.PlanRestore(ctx, stack, r)
	if err != nil {
		return err
	}
	o.Restore = &r
	_, err = m.Deploy(ctx, stack, nil, p.Hash, o)
	return err
}

func TestRestoreRolledBackIsRefused(t *testing.T) {
	m := newManager(t)
	deploy(t, m, "wd-app", v1)
	deploy(t, m, "wd-app", v2) // rolls back
	h, _ := m.History("wd-app")
	if h[0].Outcome != "rolled-back" {
		t.Fatalf("%+v", h[0])
	}
	if _, err := m.PlanRestore(context.Background(), "wd-app", Restore{ID: h[0].ID}); err == nil {
		t.Error("undoing a deploy that changed nothing was allowed")
	}
}

func TestRestoreRecoversAfterCrashAtEveryPhase(t *testing.T) {
	for _, phase := range []string{phaseSnapshot, phaseApply, phaseGate, phaseRollback} {
		t.Run(phase, func(t *testing.T) {
			m := newManager(t)
			ctx := context.Background()
			deploy(t, m, "wd-crash", v1)
			deploy(t, m, "wd-crash", v2good)
			h, _ := m.History("wd-crash")
			r := Restore{ID: h[0].ID, Data: true}
			if phase == phaseRollback { // only a restore that fails rolls back: bring back v2, which dies
				os.WriteFile(filepath.Join(m.DataDir, "snapshots", "wd-crash", r.ID, "files", "compose.yaml"), []byte(v2), 0o600)
			}
			p, err := m.PlanRestore(ctx, "wd-crash", r)
			if err != nil {
				t.Fatal(err)
			}
			m.crashAt = phase
			if _, err := m.Deploy(ctx, "wd-crash", nil, p.Hash, DeployOptions{Restore: &r}); !errors.Is(err, errCrash) {
				t.Fatalf("crash: %v", err)
			}
			m.crashAt = ""
			if err := m.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			v2Data(t, "wd-crash")
			if b, _ := os.ReadFile(filepath.Join(m.StacksDir, "wd-crash", "compose.yaml")); string(b) != v2good {
				t.Errorf("compose.yaml:\n%s", b)
			}
		})
	}
}
