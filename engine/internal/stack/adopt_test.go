package stack

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, s := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAdoptFilesKeepsDataWhereItIs(t *testing.T) {
	old := filepath.Join(t.TempDir(), "myapp")
	writeTree(t, old, map[string]string{
		"compose.yaml": `# my app
services:
  app:
    image: busybox:1.37
    env_file: conf/app.env
    volumes:
      - ./data:/data # the database
      - db:/db
      - type: bind
        source: ./conf
        target: /conf
        read_only: true
      - /srv/shared:/shared
volumes:
  db: {}
`,
		".env":         "TAG=1\n",
		"conf/app.env": "A=1\n",
		"data/big.db":  "not copied",
		"notes.txt":    "not read by compose, not copied",
	})
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	if err := m.adoptFiles("web", old); err != nil {
		t.Fatal(err)
	}
	got, err := m.Files("web")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(slices.Sorted(maps.Keys(got)), ",") != ".env,compose.yaml,conf/app.env" {
		t.Fatalf("copied %v", slices.Sorted(maps.Keys(got)))
	}
	c := got["compose.yaml"]
	for _, want := range []string{"# my app", old + "/data:/data", "source: " + old + "/conf", "- db:/db", "/srv/shared:/shared", "# the database"} {
		if !strings.Contains(c, want) {
			t.Errorf("compose.yaml lacks %q:\n%s", want, c)
		}
	}
	p, err := Load(t.Context(), m.StacksDir, "web")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "web" || p.Services["app"].Volumes[0].Source != filepath.Join(old, "data") {
		t.Errorf("loaded %s %+v", p.Name, p.Services["app"].Volumes)
	}
	// The stack exists now: adopting again is refused.
	if err := m.adoptFiles("web", old); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("adopted twice: %v", err)
	}
}

func TestAdoptFilesRefuses(t *testing.T) {
	for name, c := range map[string]struct{ stack, compose string }{
		// A path compose works out at load time would move with the files, and the data with it.
		"interpolated bind": {"web", "services:\n  app:\n    image: busybox\n    volumes: [\"${DIR:-./data}:/data\"]\n"},
		"bad stack name":    {"../web", "services:\n  app:\n    image: busybox\n"},
		"build":             {"web", "services:\n  app:\n    build: .\n"},
	} {
		t.Run(name, func(t *testing.T) {
			old := filepath.Join(t.TempDir(), "myapp")
			writeTree(t, old, map[string]string{"compose.yaml": c.compose})
			m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
			if err := m.adoptFiles(c.stack, old); err == nil {
				t.Fatal("adopted")
			}
			if entries, _ := os.ReadDir(m.StacksDir); len(entries) != 0 {
				t.Errorf("left %v behind", entries)
			}
		})
	}
}

func TestPolicyBlock(t *testing.T) {
	vs := []Violation{
		{Service: "app", Violation: policy.Violation{Rule: "bind", Detail: "/srv/shared", Allow: "binds: [/srv/shared]"}},
		{Service: "db", Violation: policy.Violation{Rule: "bind", Detail: "/srv/shared", Allow: "binds: [/srv/shared]"}},
		{Service: "app", Violation: policy.Violation{Rule: "cap_add", Detail: "NET_ADMIN", Allow: "cap_add: [NET_ADMIN]"}},
		{Service: "app", Violation: policy.Violation{Rule: "mount-type", Detail: "mount of type tmpfs"}},
	}
	want := "stacks:\n  web:\n    binds: [/srv/shared]\n    cap_add: [NET_ADMIN]\n"
	block, refused := policyBlock("web", vs)
	if block != want {
		t.Errorf("block:\n%s\nwant:\n%s", block, want)
	}
	if len(refused) != 1 || refused[0].Rule != "mount-type" {
		t.Errorf("refused %+v", refused)
	}
}
