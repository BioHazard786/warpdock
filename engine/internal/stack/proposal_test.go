package stack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

func TestProposals(t *testing.T) {
	var events []proto.Event
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir(), Notify: func(e proto.Event) { events = append(events, e) }}
	files := map[string][]byte{"compose.yaml": []byte("services: {}\n"), "conf/app.env": []byte("A=1\n"), "old.env": nil, "logo.png": {0xff, 0xd8}}
	p, err := m.Propose("app", Proposal{Source: "git", Commit: "a1b2c3d4", Message: "bump nginx", Author: "Ada"}, files)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.Files, ",") != "compose.yaml,conf/app.env,logo.png" || strings.Join(p.Deletes, ",") != "old.env" {
		t.Errorf("files %v deletes %v", p.Files, p.Deletes)
	}
	if len(events) != 1 || events[0].Kind != "proposal.created" || events[0].Stack != "app" || !strings.Contains(events[0].Text, "a1b2c3d") {
		t.Errorf("events %+v", events)
	}
	d, err := m.ProposalFiles("app", p.ID)
	if err != nil || d.Files["conf/app.env"] != "A=1\n" || d.Commit != "a1b2c3d4" || strings.Join(d.Binary, ",") != "logo.png" || d.Files["logo.png"] != "" {
		t.Fatalf("detail %+v %v", d, err)
	}
	got, _, err := m.proposed("app", p.ID)
	if err != nil || string(got["conf/app.env"]) != "A=1\n" || got["old.env"] != nil || len(got) != 4 {
		t.Fatalf("proposed %v %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(m.DataDir, "proposals", "app", p.ID, "files", "conf", "app.env")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("stored file: %v %v", info, err)
	}

	// A newer commit replaces the waiting one; a hook's proposal lives beside it.
	time.Sleep(2 * time.Millisecond)
	p2, _ := m.Propose("app", Proposal{Source: "git", Commit: "e5f6"}, files)
	time.Sleep(2 * time.Millisecond)
	p3, _ := m.Propose("app", Proposal{Source: "hook"}, map[string][]byte{})
	list, err := m.Proposals("app")
	if err != nil || len(list) != 2 || list[0].ID != p3.ID || list[1].ID != p2.ID {
		t.Fatalf("list %+v %v", list, err)
	}
	if err := m.Reject("app", p2.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.Proposals("app"); len(list) != 1 {
		t.Errorf("after reject: %+v", list)
	}
	if list, err := m.Proposals("fresh"); err != nil || len(list) != 0 {
		t.Errorf("a stack without proposals: %v %v", list, err)
	}

	for name, err := range map[string]error{
		"bad stack": func() error { _, err := m.Propose("../x", Proposal{Source: "git"}, files); return err }(),
		"bad file": func() error {
			_, err := m.Propose("app", Proposal{Source: "git"}, map[string][]byte{"../x": nil})
			return err
		}(),
		"bad source":   func() error { _, err := m.Propose("app", Proposal{Source: "panel"}, files); return err }(),
		"unknown id":   m.Reject("app", "nope"),
		"path as id":   m.Reject("app", "../../snapshots"),
		"detail of ..": func() error { _, err := m.ProposalFiles("app", ".."); return err }(),
	} {
		if err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
}

func TestProposalsAreCapped(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	// Proposals from distinct sources do not replace each other: make them by hand.
	for i := range maxProposals + 3 {
		dir := filepath.Join(m.DataDir, "proposals", "app", fmt.Sprintf("2026010%dT000000.%06d", 1, i))
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, proposalFile), []byte(`{"source":"x"}`), 0o600)
	}
	if _, err := m.Propose("app", Proposal{Source: "hook"}, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.Proposals("app"); len(list) != maxProposals || list[0].Source != "hook" {
		t.Errorf("%d kept, newest %+v", len(list), list[0])
	}
}

// A deployed proposal is done; one that rolled back waits again, saying so.
func TestFinishSettlesTheProposal(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	files := map[string][]byte{"compose.yaml": []byte("services: {}\n")}
	for _, outcome := range []string{"rolled-back", "deployed"} {
		p, err := m.Propose("app", Proposal{Source: "git", Commit: "c0ffee", Message: "x"}, files)
		if err != nil {
			t.Fatal(err)
		}
		j := &journal{ID: "d-" + outcome, Stack: "app", Trigger: "git", Proposal: p.ID, Commit: p.Commit, Message: p.Message, Reason: "health", Files: map[string]bool{}}
		os.MkdirAll(filepath.Dir(m.journalPath("app")), 0o700)
		m.finish(j, outcome)
		list, _ := m.Proposals("app")
		switch outcome {
		case "rolled-back":
			if len(list) != 1 || list[0].Outcome != "rolled-back" || list[0].Reason != "health" {
				t.Errorf("rolled back: %+v", list)
			}
		case "deployed":
			if len(list) != 0 {
				t.Errorf("deployed: still waiting %+v", list)
			}
		}
	}
	h, _ := m.History("app")
	if len(h) != 2 || h[0].Commit != "c0ffee" || h[0].Message != "x" || h[0].Proposal == "" || h[0].Trigger != "git" {
		t.Errorf("history %+v", h)
	}
}

func TestDeployRefusesAProposalWithOtherFiles(t *testing.T) {
	m := &Manager{StacksDir: t.TempDir(), DataDir: t.TempDir()}
	ctx := context.Background()
	if _, err := m.Deploy(ctx, "app", map[string][]byte{"compose.yaml": nil}, "h", DeployOptions{Proposal: "p"}); err == nil {
		t.Error("files with a proposal")
	}
	if _, err := m.Deploy(ctx, "app", nil, "h", DeployOptions{Proposal: "p", Restore: &Restore{ID: "d"}}); err == nil {
		t.Error("an undo with a proposal")
	}
	if _, err := m.Deploy(ctx, "app", nil, "h", DeployOptions{Proposal: "nope"}); err == nil {
		t.Error("an unknown proposal")
	}
}
