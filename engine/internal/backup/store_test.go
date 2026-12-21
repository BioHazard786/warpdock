package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func snapshotDir(t *testing.T, rows string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"manifest.json": `{"id":"x"}`, "files/compose.yaml": "services: {}\n",
		"files/.kopiaignore": "*.env\n", "files/.env": "PASSWORD=hunter2\n", "data/0.tar": rows,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestStore(t *testing.T) {
	ctx := context.Background()
	dest := t.TempDir()
	cfg := &Config{Folder: dest, Password: "correct horse battery", Keep: Keep{Daily: 7}}
	a := NewStore(cfg, t.TempDir(), "alpha")

	if copies, err := a.List(ctx, "app"); err != nil || len(copies) != 0 {
		t.Fatalf("an empty destination has no copies: %v %v", copies, err)
	}
	if found, _ := filepath.Glob(filepath.Join(dest, "kopia.repository*")); len(found) != 0 {
		t.Fatal("looking at the destination must not create a repository in it")
	}

	taken := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	src := snapshotDir(t, "monday's rows")
	if err := a.Put(ctx, "app", "20261214T020000.000000", "backup", taken, src); err != nil {
		t.Fatal(err)
	}
	// The agent died after the upload and before it forgot the staged copy: the same Put again.
	if err := a.Put(ctx, "app", "20261214T020000.000000", "backup", taken, src); err != nil {
		t.Fatal(err)
	}
	if err := a.Put(ctx, "app", "20261215T020000.000000", "deploy", taken.Add(time.Minute), snapshotDir(t, "tuesday's rows")); err != nil {
		t.Fatal(err)
	}
	if err := a.Put(ctx, "other", "20261215T020000.000000", "backup", taken, snapshotDir(t, "not yours")); err != nil {
		t.Fatal(err)
	}

	// Another host with the same backup.yaml: a replacement for a dead one.
	b := NewStore(cfg, t.TempDir(), "bravo")
	copies, err := b.List(ctx, "app")
	if err != nil {
		t.Fatal(err)
	}
	if len(copies) != 2 || copies[0].ID != "20261215T020000.000000" || copies[0].Trigger != "deploy" ||
		copies[1].Host != "alpha" || !copies[1].Taken.Equal(taken) || copies[1].Bytes == 0 {
		t.Fatalf("%+v", copies)
	}
	out := filepath.Join(t.TempDir(), "fetched")
	if err := b.Fetch(ctx, "app", copies[1].Key, out); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"data/0.tar": "monday's rows", "files/.env": "PASSWORD=hunter2\n", "files/compose.yaml": "services: {}\n"} {
		if got, err := os.ReadFile(filepath.Join(out, name)); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if err := b.Fetch(ctx, "other", copies[1].Key, filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("a copy of app was fetched as a copy of other")
	}
	if err := b.Maintain(ctx); err != nil {
		t.Error(err)
	}
	if err := a.Maintain(ctx); err != nil {
		t.Error(err)
	}

	wrong := NewStore(&Config{Folder: dest, Password: "not the password", Keep: cfg.Keep}, t.TempDir(), "alpha")
	if _, err := wrong.List(ctx, "app"); err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("wrong password: %v", err)
	}
}

func TestStoreUnmountedFolder(t *testing.T) {
	cfg := &Config{Folder: filepath.Join(t.TempDir(), "nas"), Password: "correct horse battery", Keep: Keep{Daily: 7}}
	err := NewStore(cfg, t.TempDir(), "alpha").Put(context.Background(), "app", "1", "backup", time.Now(), snapshotDir(t, "x"))
	if err == nil || !strings.Contains(err.Error(), "mounted") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(cfg.Folder); err == nil {
		t.Fatal("the folder was created on the local disk")
	}
}
