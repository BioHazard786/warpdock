package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/compose/v5/pkg/api"
)

func TestProgressAndDeployLog(t *testing.T) {
	m := &Manager{DataDir: t.TempDir()}
	for _, id := range []string{"1", "2"} {
		dir := filepath.Join(m.DataDir, "snapshots", "app", id)
		os.MkdirAll(dir, 0o700)
		p := openProgress(dir)
		p.Printf("deploy %s", id)
		p.On(api.Resource{ID: "img", Text: "Downloading", Current: 1}, api.Resource{ID: "img", Text: "Downloading", Current: 2},
			api.Resource{ID: "app-1", Text: "Error", Details: "boom", Status: api.Error})
		p.Close()
	}
	var nilProgress *progress
	nilProgress.Printf("ignored")
	nilProgress.On(api.Resource{ID: "x", Text: "y"})

	path, live, err := m.DeployLog("app", "")
	if err != nil || !strings.HasSuffix(path, filepath.Join("2", logFile)) || live() {
		t.Fatalf("newest: %s %v", path, err)
	}
	b, _ := os.ReadFile(path)
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 3 ||
		!strings.Contains(lines[1], `"img: Downloading"`) || !strings.Contains(lines[2], `"level":"error"`) || !strings.Contains(lines[2], "boom") {
		t.Errorf("log:\n%s", b)
	}
	m.setLive("app", "1")
	if path, live, err := m.DeployLog("app", ""); err != nil || !strings.HasSuffix(path, filepath.Join("1", logFile)) || !live() {
		t.Errorf("running: %s %v", path, err)
	}
	for _, c := range [][2]string{{"app", "../x"}, {"app", "9"}, {"../app", ""}, {"none", ""}} {
		if _, _, err := m.DeployLog(c[0], c[1]); err == nil {
			t.Errorf("%v: found", c)
		}
	}
}
