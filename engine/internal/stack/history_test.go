package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The newest keepData snapshots keep their data and the failed data set aside for them; the
// newest keepHistory keep their manifest; nothing else of the stack directory goes.
func TestFinishPrunes(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	dir := filepath.Join(m.StacksDir, "app")
	os.MkdirAll(filepath.Join(dir, "data"), 0o755)
	for i := 1; i <= keepHistory+2; i++ {
		id := fmt.Sprintf("%02d", i)
		snap := filepath.Join(m.DataDir, "snapshots", "app", id)
		os.MkdirAll(filepath.Join(snap, "data"), 0o755)
		os.MkdirAll(filepath.Join(snap, "failed"), 0o755)
		os.MkdirAll(filepath.Join(dir, ".data.failed-"+id, "sub"), 0o755)
		if err := appendAside(filepath.Join(snap, "failed", asideList), ".data.failed-"+id); err != nil {
			t.Fatal(err)
		}
		m.finish(&journal{ID: id, Stack: "app", Data: true}, "deployed")
	}
	snaps, _ := os.ReadDir(filepath.Join(m.DataDir, "snapshots", "app"))
	if len(snaps) != keepHistory || snaps[0].Name() != "03" {
		t.Fatalf("kept %d snapshots from %s", len(snaps), snaps[0].Name())
	}
	data, _ := filepath.Glob(filepath.Join(m.DataDir, "snapshots", "app", "*", "data"))
	failed, _ := filepath.Glob(filepath.Join(m.DataDir, "snapshots", "app", "*", "failed"))
	hidden, _ := filepath.Glob(filepath.Join(dir, ".data.failed-*"))
	if len(data) != keepData || len(failed) != keepData || len(hidden) != keepData || filepath.Base(hidden[0]) != ".data.failed-20" {
		t.Errorf("data %v, failed %v, set aside %v", data, failed, hidden)
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); err != nil {
		t.Error("pruning removed the stack's own data")
	}

	h, err := m.History("app")
	if err != nil || len(h) != keepHistory || h[0].ID != "22" || !h[0].Data || h[keepData].Data || h[0].Outcome != "deployed" {
		t.Fatalf("history: %v %+v", err, h)
	}
}

func TestHistory(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	os.MkdirAll(filepath.Join(m.StacksDir, "app"), 0o755)
	os.MkdirAll(filepath.Join(m.DataDir, "snapshots", "app", "0-from-v0.1"), 0o755) // no manifest
	j := &journal{ID: "1", Stack: "app", Trigger: "deploy", By: "u1", Reason: "x is unhealthy",
		Files: map[string]bool{"compose.yaml": true, ".env": false}, Changes: []Change{{Service: "x", Kind: "added"}}}
	m.finish(j, "rolled-back")
	m.finish(&journal{ID: "2", Stack: "app"}, "deployed")
	h, err := m.History("app")
	if err != nil || len(h) != 2 || h[0].ID != "2" {
		t.Fatalf("%v %+v", err, h)
	}
	e := h[1]
	if e.Outcome != "rolled-back" || e.Reason != "x is unhealthy" || e.By != "u1" || e.Trigger != "deploy" ||
		len(e.Changes) != 1 || len(e.Files) != 2 || e.Files[0] != ".env" || e.Data || e.Finished.IsZero() {
		t.Errorf("entry %+v", e)
	}
	if h[0].Changes == nil || h[0].Files == nil {
		t.Error("null lists reach the web app")
	}
	if h, err := m.History("fresh"); err != nil || len(h) != 0 {
		t.Errorf("a stack without deploys: %v %v", h, err)
	}
	if _, err := m.History("../app"); err == nil {
		t.Error("bad name accepted")
	}
}
