package stack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/compose/v5/pkg/api"
)

// write creates a stack directory with the given files and returns the stacks root.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, "app", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(body, "->") {
			if err := os.Symlink(strings.TrimPrefix(body, "->"), p); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLoad(t *testing.T) {
	t.Setenv("WARPDOCK_SECRET", "agent-only")
	root := write(t, map[string]string{
		"compose.yaml": `name: someone-else
services:
  web:
    image: busybox:${TAG}
    env_file: [base.env, {path: extra.env, required: false}]
    environment:
      FROM_ENVIRONMENT: wins
      LEAK: ${WARPDOCK_SECRET:-none}
`,
		".env":     "TAG=1.37\n",
		"base.env": "A=1\nFROM_ENVIRONMENT=loses\nB=${TAG}\n",
	})
	p, err := Load(context.Background(), root, "app")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "app" {
		t.Errorf("project name %q: a compose file must not rename its stack", p.Name)
	}
	web := p.Services["web"]
	if web.Image != "busybox:1.37" {
		t.Errorf("image %q: .env interpolation", web.Image)
	}
	env := web.Environment
	for k, want := range map[string]string{"A": "1", "B": "1.37", "FROM_ENVIRONMENT": "wins", "LEAK": "none"} {
		if got := env[k]; got == nil || *got != want {
			t.Errorf("%s = %v, want %q", k, got, want)
		}
	}
	if web.CustomLabels[api.ProjectLabel] != "app" || web.CustomLabels[api.ServiceLabel] != "web" || web.CustomLabels[api.WorkingDirLabel] != filepath.Join(root, "app") {
		t.Errorf("labels %v", web.CustomLabels)
	}
}

func TestLoadRefusesAnythingOutsideTheStack(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.env")
	os.WriteFile(outside, []byte("STOLEN=1\n"), 0o644)
	svc := "services:\n  web:\n    image: busybox\n"
	cases := map[string]map[string]string{
		"env_file above":       {"compose.yaml": svc + "    env_file: ../secret.env\n"},
		"env_file absolute":    {"compose.yaml": svc + "    env_file: " + outside + "\n"},
		"env_file symlink":     {"compose.yaml": svc + "    env_file: link.env\n", "link.env": "->" + outside},
		"env_file through dir": {"compose.yaml": svc + "    env_file: d/secret.env\n", "d": "->" + filepath.Dir(outside)},
		"env_file variable":    {"compose.yaml": svc + "    env_file: ${HOME}/x.env\n"},
		"env_file in a merge":  {"compose.yaml": "x-c: &c\n  env_file: ../secret.env\nservices:\n  web:\n    <<: *c\n    image: busybox\n"},
		"compose symlink":      {"compose.yaml": "->" + outside},
		".env symlink":         {"compose.yaml": svc, ".env": "->" + outside},
		"include":              {"compose.yaml": "include: [other.yaml]\n" + svc, "other.yaml": svc},
		"extends another file": {"compose.yaml": svc + "    extends: {file: base.yaml, service: b}\n", "base.yaml": svc},
		"build":                {"compose.yaml": svc + "    build: .\n"},
		"provider":             {"compose.yaml": "services:\n  web:\n    provider: {type: x}\n"},
		"models":               {"compose.yaml": svc + "models:\n  m: {model: ai/x}\n"},
		"label_file":           {"compose.yaml": svc + "    label_file: l.txt\n", "l.txt": "a=b\n"},
		"override":             {"compose.yaml": svc, "compose.override.yaml": svc},
		"no compose file":      {"other.yaml": svc},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(context.Background(), write(t, files), "app")
			if err == nil {
				t.Fatal("loaded")
			}
			t.Log(err)
			if strings.Contains(err.Error(), "STOLEN") {
				t.Fatalf("error leaks the file: %v", err)
			}
		})
	}
}

func TestLoadAllowsExtendsInTheSameFile(t *testing.T) {
	root := write(t, map[string]string{"compose.yaml": "services:\n  base:\n    image: busybox\n  web:\n    extends: base\n"})
	if _, err := Load(context.Background(), root, "app"); err != nil {
		t.Fatal(err)
	}
}

// The CLI enables these; without them a deploy would remove the profile's containers as orphans.
func TestLoadEnablesComposeProfiles(t *testing.T) {
	root := write(t, map[string]string{
		"compose.yaml": "services:\n  web: {image: busybox}\n  on: {image: busybox, profiles: [a]}\n  off: {image: busybox, profiles: [b]}\n",
		".env":         "COMPOSE_PROFILES=x, a\n",
	})
	p, err := Load(context.Background(), root, "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Services["on"]; !ok || len(p.Services) != 2 {
		t.Errorf("services %v", p.ServiceNames())
	}
}

func TestLoadRejectsBadNames(t *testing.T) {
	for _, name := range []string{"", "..", "../app", "App", "a/b"} {
		if _, err := Load(context.Background(), t.TempDir(), name); err == nil {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestLoadWithProposedFiles(t *testing.T) {
	root := write(t, map[string]string{
		"compose.yaml": "services:\n  web:\n    image: busybox:${TAG}\n    env_file: app.env\n",
		".env":         "TAG=1.36\n",
		"app.env":      "A=1\n",
	})
	p, read, err := loadWith(context.Background(), root, "app", map[string][]byte{".env": []byte("TAG=1.37\n")})
	if err != nil {
		t.Fatal(err)
	}
	if p.Services["web"].Image != "busybox:1.37" {
		t.Errorf("proposed .env not used: %s", p.Services["web"].Image)
	}
	if string(read[".env"]) != "TAG=1.37\n" || string(read["app.env"]) != "A=1\n" || read["compose.yaml"] == nil || len(read) != 3 {
		t.Errorf("read %v", read)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "app", ".env")); string(b) != "TAG=1.36\n" {
		t.Error("planning wrote to disk")
	}
	for _, bad := range []string{"../x", "/etc/x", "sub/x", "", "."} {
		if _, _, err := loadWith(context.Background(), root, "app", map[string][]byte{bad: nil}); err == nil {
			t.Errorf("file name %q accepted", bad)
		}
	}
	// A new stack: nothing on disk yet.
	if err := os.MkdirAll(filepath.Join(root, "fresh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadWith(context.Background(), root, "fresh", map[string][]byte{"compose.yaml": []byte("services:\n  web:\n    image: busybox\n")}); err != nil {
		t.Errorf("new stack: %v", err)
	}
}
