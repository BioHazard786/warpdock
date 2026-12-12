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
		"compose.yaml":     "services: {}\n",
		".env":             "A=1\n",
		"escape.env":       "->/etc/hostname",
		"conf/nginx.conf":  "server {}\n",
		".git/config":      "[core]\n",
		".data.failed-1/x": "left by a rollback\n",
	})
	os.WriteFile(filepath.Join(root, "app", "big.bin"), []byte(strings.Repeat("x", 1<<20+1)), 0o644)
	os.WriteFile(filepath.Join(root, "app", "blob"), []byte{0xff, 0xfe}, 0o644)
	m := &Manager{StacksDir: root}
	got, err := m.Files("app")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["compose.yaml"] != "services: {}\n" || got[".env"] != "A=1\n" || got["conf/nginx.conf"] != "server {}\n" {
		t.Errorf("got %v", got)
	}
	if got, err := m.Files("fresh"); err != nil || len(got) != 0 {
		t.Errorf("a stack without a directory: %v %v", got, err)
	}
	if _, err := m.Files("../app"); err == nil {
		t.Error("bad name accepted")
	}
}

// Directories a container writes to are its data, not the stack's config.
func TestFilesSkipsReadWriteBindDirectories(t *testing.T) {
	root := write(t, map[string]string{
		"compose.yaml":    "services:\n  db:\n    image: busybox\n    volumes: [./data:/var/lib/db, ./conf:/etc/db:ro, ./single.conf:/etc/x.conf]\n",
		"data/PG_VERSION": "17\n",
		"data/base/1":     "rows\n",
		"conf/db.conf":    "a=1\n",
		"single.conf":     "b=2\n",
	})
	got, err := (&Manager{StacksDir: root}).Files("app")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"compose.yaml", "conf/db.conf", "single.conf"} {
		if _, ok := got[want]; !ok {
			t.Errorf("%s missing", want)
		}
	}
	if len(got) != 3 {
		t.Errorf("got %v", got)
	}
}
