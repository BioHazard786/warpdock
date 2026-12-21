//go:build docker

package stack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/compose/v5/pkg/api"

	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// A deploy an earlier release made can still be undone, data included, by this release.
func TestUpgradeUndo(t *testing.T) {
	for _, tag := range fixtureTags(t) {
		minor, _ := strconv.Atoi(tagMinor.FindStringSubmatch(tag + ".")[1])
		if minor < 2 { // v0.1 kept no history
			continue
		}
		t.Run(tag, func(t *testing.T) {
			data, stacks := extract(t, tag)
			g, err := guard.New("/var/run/docker.sock", &policy.File{Mode: "manage"}, stacks)
			if err != nil {
				t.Fatal(err)
			}
			m := &Manager{Guard: g, StacksDir: stacks, DataDir: data, Self: "warpdock", Window: 4 * time.Second}
			t.Cleanup(func() {
				if c, err := g.Client(fixtureStack); err == nil {
					if svc, _, err := newCompose(c, nil); err == nil {
						svc.Down(context.Background(), fixtureStack, api.DownOptions{Volumes: true, RemoveOrphans: true})
					}
				}
				g.Close()
				exec.Command("docker", "volume", "rm", "-f", fixtureStack+"_data").Run()
			})
			if err := m.CheckFormat(); err != nil {
				t.Fatal(err)
			}
			all, err := m.History(fixtureStack)
			if err != nil || len(all) < 2 {
				t.Fatalf("history: %+v, %v", all, err)
			}
			var h []Entry // the deploys: a backup (v0.5) is in the history too
			for _, e := range all {
				if e.Trigger != "backup" {
					h = append(h, e)
				}
			}
			// h[0] is the second deploy (v2); undoing it, data included, brings back v1.
			if r := restoreOK(t, m, fixtureStack, Restore{ID: h[0].ID, Data: true}); r.Outcome != "deployed" {
				t.Fatalf("undo of %s's second deploy: %+v", tag, r)
			}
			if b, _ := os.ReadFile(filepath.Join(stacks, fixtureStack, "compose.yaml")); !strings.Contains(string(b), "echo v1") {
				t.Errorf("compose.yaml after the undo:\n%s", b)
			}
			if got := sh(t, "exec", fixtureStack+"-app-1", "cat", "/data/v"); got != "v1" {
				t.Errorf("/data/v after the undo: %q", got)
			}
			if after, _ := m.History(fixtureStack); len(after) != len(all)+1 || after[0].Trigger != "restore" {
				t.Errorf("history after the undo: %+v", after)
			}
		})
	}
}
