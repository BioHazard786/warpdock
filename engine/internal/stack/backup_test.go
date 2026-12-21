package stack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A month of nightly backups must leave a stack's undo points where they were.
func TestBackupsDoNotEvictUndoPoints(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	os.MkdirAll(filepath.Join(m.StacksDir, "app"), 0o755)
	base := filepath.Join(m.DataDir, "snapshots", "app")
	add := func(id, trigger string) {
		b, _ := json.Marshal(manifest{journal: journal{ID: id, Stack: "app", Trigger: trigger, Data: true}, Outcome: "deployed"})
		put(t, filepath.Join(base, id, manifestFile), string(b))
		put(t, filepath.Join(base, id, "data", "0.tar"), "x")
	}
	for i := range 3 {
		add(fmt.Sprintf("20261101T00000%d", i), "deploy")
	}
	for i := range 30 {
		add(fmt.Sprintf("202611%02dT020000", i+2), triggerBackup)
	}
	m.prune("app")

	h, err := m.History("app")
	if err != nil {
		t.Fatal(err)
	}
	deploys, deployData, backups, backupData := 0, 0, 0, 0
	for _, e := range h {
		if e.Trigger == triggerBackup {
			backups++
			if e.Data {
				backupData++
			}
			continue
		}
		deploys++
		if e.Data {
			deployData++
		}
	}
	if deploys != 3 || deployData != 3 || backups != keepBackups || backupData != 1 {
		t.Errorf("deploys %d (%d with data), backups %d (%d with data)", deploys, deployData, backups, backupData)
	}
	if !h[0].Data {
		t.Error("the newest backup lost its data")
	}
}

func TestBackupDue(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	day, window := 24*time.Hour, "02:00-04:00"
	for _, c := range []struct {
		tried, now string
		every      time.Duration
		want       bool
	}{
		{"0001-01-01 00:00", "2026-12-16 02:10", day, true},
		{"0001-01-01 00:00", "2026-12-16 14:00", day, false}, // never tried, but it is daytime
		{"2026-12-15 03:50", "2026-12-16 02:00", day, true},  // late last night, early tonight
		{"2026-12-16 02:00", "2026-12-16 03:30", day, false}, // once per window
		{"2026-12-15 02:00", "2026-12-16 02:00", 2 * day, false},
		{"2026-12-14 02:00", "2026-12-16 02:00", 2 * day, true},
		{"2026-12-16 08:00", "2026-12-16 14:00", 6 * time.Hour, true}, // frequent ones ignore the window
		{"2026-12-16 09:00", "2026-12-16 14:00", 6 * time.Hour, false},
	} {
		if got := backupDue(at(c.tried), c.every, window, at(c.now)); got != c.want {
			t.Errorf("tried %s, now %s, every %s: %t", c.tried, c.now, c.every, got)
		}
	}
}

func TestVolumeSizesAreCached(t *testing.T) {
	var v volumeSizes
	asked := 0
	ask := func() (map[string]int64, error) {
		asked++
		return map[string]int64{"pg": 7}, nil
	}
	now := time.Now()
	for _, c := range []struct {
		names []string
		after time.Duration
		asked int
	}{
		{nil, 0, 0},                           // no volumes: Docker is not asked
		{[]string{"pg"}, 0, 1},                // first time
		{[]string{"pg"}, 9 * time.Minute, 1},  // cached
		{[]string{"new"}, 9 * time.Minute, 2}, // a volume it has not seen
		{[]string{"pg"}, 30 * time.Minute, 3}, // too old
	} {
		v.of(c.names, now.Add(c.after), ask)
		if asked != c.asked {
			t.Fatalf("%v after %s: asked %d times, want %d", c.names, c.after, asked, c.asked)
		}
	}
}
