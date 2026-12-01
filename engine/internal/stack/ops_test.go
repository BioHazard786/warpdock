package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Old snapshots go together with the failed data set aside for them, and nothing else does.
func TestFinishPrunes(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	dir := filepath.Join(m.StacksDir, "app")
	for i, id := range []string{"1", "2", "3", "4"} {
		failed := filepath.Join(m.DataDir, "snapshots", "app", id, "failed")
		os.MkdirAll(failed, 0o755)
		os.MkdirAll(filepath.Join(dir, ".data.failed-"+id, "sub"), 0o755)
		if err := appendAside(filepath.Join(failed, asideList), ".data.failed-"+id); err != nil {
			t.Fatal(i, err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "data"), 0o755)
	if err := m.step(&journal{Stack: "app"}, phaseGate); err != nil {
		t.Fatal(err)
	}
	m.finish(&journal{Stack: "app"})
	left, _ := os.ReadDir(dir)
	hidden, _ := filepath.Glob(filepath.Join(dir, ".data.failed-*"))
	snaps, _ := os.ReadDir(filepath.Join(m.DataDir, "snapshots", "app"))
	if len(left) != 4 || len(hidden) != 3 || len(snaps) != 3 || snaps[0].Name() != "2" || filepath.Base(hidden[0]) != ".data.failed-2" {
		t.Errorf("left %v %v %v", left, hidden, snaps)
	}
}

func TestFilesLeavesOutTheLargestFirst(t *testing.T) {
	root := write(t, map[string]string{"compose.yaml": "services: {}\n"})
	for _, n := range []string{"a.log", "b.log", "c.log", "d.log", "e.log"} {
		os.WriteFile(filepath.Join(root, "app", n), []byte(strings.Repeat("x", 1<<20)), 0o644)
	}
	got, err := (&Manager{StacksDir: root}).Files("app")
	if err != nil || got["compose.yaml"] == "" || len(got) != 4 {
		t.Errorf("%d files, %v", len(got), err)
	}
}

func TestFiles(t *testing.T) {
	root := write(t, map[string]string{
		"compose.yaml": "services: {}\n",
		".env":         "A=1\n",
		"escape.env":   "->/etc/hostname",
		"data/x":       "not top level",
	})
	os.WriteFile(filepath.Join(root, "app", "big.bin"), []byte(strings.Repeat("x", 1<<20+1)), 0o644)
	os.WriteFile(filepath.Join(root, "app", "blob"), []byte{0xff, 0xfe}, 0o644)
	m := &Manager{StacksDir: root}
	got, err := m.Files("app")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["compose.yaml"] != "services: {}\n" || got[".env"] != "A=1\n" {
		t.Errorf("got %v", got)
	}
	if got, err := m.Files("fresh"); err != nil || len(got) != 0 {
		t.Errorf("a stack without a directory: %v %v", got, err)
	}
	if _, err := m.Files("../app"); err == nil {
		t.Error("bad name accepted")
	}
}
