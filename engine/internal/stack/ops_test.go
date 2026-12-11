package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
