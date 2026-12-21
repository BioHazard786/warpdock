package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckFormat(t *testing.T) {
	read := func(dir string) string {
		b, _ := os.ReadFile(filepath.Join(dir, "format"))
		return strings.TrimSpace(string(b))
	}
	t.Run("a new DataDir gets the number", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		if err := (&Manager{DataDir: dir}).CheckFormat(); err != nil || read(dir) != "1" {
			t.Fatalf("err %v, format %q", err, read(dir))
		}
	})
	t.Run("an install from before the number is format 1 and keeps its files", func(t *testing.T) {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, "history", "app"), 0o700)
		if err := (&Manager{DataDir: dir}).CheckFormat(); err != nil || read(dir) != "1" {
			t.Fatalf("err %v, format %q", err, read(dir))
		}
		if _, err := os.Stat(filepath.Join(dir, "history", "app")); err != nil {
			t.Error("the existing state was touched")
		}
	})
	t.Run("again changes nothing", func(t *testing.T) {
		dir := t.TempDir()
		m := &Manager{DataDir: dir}
		m.CheckFormat()
		before, _ := os.Stat(filepath.Join(dir, "format"))
		if err := m.CheckFormat(); err != nil {
			t.Fatal(err)
		}
		after, _ := os.Stat(filepath.Join(dir, "format"))
		if !after.ModTime().Equal(before.ModTime()) {
			t.Error("the second start rewrote the file")
		}
	})
	t.Run("a newer format is refused and left alone", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "format"), []byte("99\n"), 0o600)
		err := (&Manager{DataDir: dir}).CheckFormat()
		if err == nil || !strings.Contains(err.Error(), "Downgrading is not supported") {
			t.Fatalf("err %v", err)
		}
		if read(dir) != "99" {
			t.Error("the newer file was rewritten")
		}
	})
	t.Run("garbage is refused", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "format"), []byte("x\n"), 0o600)
		if err := (&Manager{DataDir: dir}).CheckFormat(); err == nil {
			t.Fatal("accepted")
		}
	})
}
