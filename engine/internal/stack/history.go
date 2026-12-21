package stack

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// Every deploy leaves its snapshot directory behind as history: the files from before it, a
// manifest, and (for the newest keepData deploys) the data. Older ones lose their data first,
// then everything once keepHistory newer ones exist.
const (
	keepData    = 3
	keepHistory = 20
	// Backups are counted apart from deploys, or a week of nightly ones would push out every undo
	// point. Only the newest keeps its data on the host; the rest live at the destination.
	keepBackups    = 10
	keepBackupData = 1
	manifestFile   = "manifest.json"
)

// manifest is the journal of a finished deploy, with how it ended.
type manifest struct {
	journal
	Outcome  string    `json:"outcome"` // deployed, rolled-back or interrupted (nothing changed)
	Finished time.Time `json:"finished"`
}

// Entry is one deploy in a stack's history.
type Entry struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	// SafeReason is Reason with the stack's secrets hidden; HistoryRedacted shows it instead.
	SafeReason string    `json:"-"`
	Trigger    string    `json:"trigger"`
	By         string    `json:"by,omitempty"`
	Started    time.Time `json:"started"`
	Finished   time.Time `json:"finished"`
	Changes    []Change  `json:"changes"`
	Files      []string  `json:"files"` // the files the deploy wrote
	Data       bool      `json:"data"`  // the data from before the deploy is still on the host
	Commit     string    `json:"commit,omitempty"`
	Message    string    `json:"message,omitempty"`
	Proposal   string    `json:"proposal,omitempty"`
}

// History lists a stack's deploys, newest first. Snapshots without a manifest (made before
// Warpdock kept history) are left out.
func (m *Manager) History(stack string) ([]Entry, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	base := filepath.Join(m.DataDir, "snapshots", stack)
	dirs, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return []Entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, d := range slices.Backward(dirs) {
		mf, err := readManifest(filepath.Join(base, d.Name()))
		if err != nil {
			continue
		}
		e := Entry{ID: mf.ID, Outcome: mf.Outcome, Reason: mf.Reason, SafeReason: mf.SafeReason, Trigger: mf.Trigger, By: mf.By,
			Started: mf.Started, Finished: mf.Finished, Changes: orEmpty(mf.Changes), Files: []string{},
			Commit: mf.Commit, Message: mf.Message, Proposal: mf.Proposal}
		for name := range mf.Files {
			e.Files = append(e.Files, name)
		}
		slices.Sort(e.Files)
		if _, err := os.Stat(filepath.Join(base, d.Name(), "data")); err == nil {
			e.Data = mf.Data
		}
		out = append(out, e)
	}
	return out, nil
}

func readManifest(dir string) (*manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		return nil, err
	}
	var mf manifest
	return &mf, json.Unmarshal(b, &mf)
}

// finish records how the deploy ended, closes its journal and prunes old snapshots. It is safe
// to repeat: a crash before the journal is gone just runs it again.
func (m *Manager) finish(j *journal, outcome string) {
	dir := m.snapshotDir(j)
	b, err := json.Marshal(manifest{journal: *j, Outcome: outcome, Finished: time.Now()})
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		err = writeSync(filepath.Join(dir, manifestFile+".tmp"), b)
	}
	if err == nil {
		err = os.Rename(filepath.Join(dir, manifestFile+".tmp"), filepath.Join(dir, manifestFile))
	}
	if err != nil {
		m.log().Error("recording the deploy in the stack's history", "stack", j.Stack, "error", err)
	}
	if err := os.Remove(m.journalPath(j.Stack)); err != nil {
		m.log().Error("closing the deploy journal", "stack", j.Stack, "error", err)
	}
	what := map[string]string{"update": "The update of ", "restore": "The undo on "}[j.Trigger]
	switch {
	case outcome == "rolled-back" && j.Trigger == "update":
		m.notify("update.rolled-back", j.Stack, j.ID, "%s%s was rolled back: %s", what, j.Stack, j.Reason)
	case outcome == "rolled-back":
		m.notify("deploy.rolled-back", j.Stack, j.ID, "%s%s was rolled back: %s", cmp.Or(what, "A deploy of "), j.Stack, j.Reason)
	case outcome == "deployed" && j.Trigger == "update":
		m.notify("update.deployed", j.Stack, j.ID, "%s was updated: %s", j.Stack, strings.Join(slices.Sorted(maps.Keys(j.Pulled)), ", "))
	}
	// Auto-update never installs again what rolled back or was undone.
	if j.Pulled != nil && outcome == "rolled-back" {
		m.hold(j.Stack, j.Pulled)
	}
	if j.Trigger == "restore" && outcome == "deployed" {
		if undone, err := readManifest(filepath.Join(m.DataDir, "snapshots", j.Stack, j.Undid)); err == nil && undone.Pulled != nil {
			m.hold(j.Stack, undone.Pulled)
		}
	}
	if j.Proposal != "" {
		m.settle(j, outcome)
	}
	m.stage(j, outcome)
	m.prune(j.Stack)
}

// prune drops the data of all but the newest snapshots, with what failed versions left in the
// stack directory, and every snapshot beyond what the history keeps.
func (m *Manager) prune(stack string) {
	base := filepath.Join(m.DataDir, "snapshots", stack)
	dirs, _ := os.ReadDir(base)
	var deploys, backups []string
	for _, d := range dirs {
		if mf, err := readManifest(filepath.Join(base, d.Name())); err == nil && mf.Trigger == triggerBackup {
			backups = append(backups, d.Name())
		} else {
			deploys = append(deploys, d.Name())
		}
	}
	m.pruneKind(stack, deploys, keepData, keepHistory)
	m.pruneKind(stack, backups, keepBackupData, keepBackups)
}

// pruneKind keeps the data of the newest data snapshots of ids (oldest first) and the newest history of them at all.
func (m *Manager) pruneKind(stack string, ids []string, data, history int) {
	if len(ids) <= data {
		return
	}
	base := filepath.Join(m.DataDir, "snapshots", stack)
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, stack))
	if err != nil {
		m.log().Error("pruning old snapshots", "stack", stack, "error", err)
		return
	}
	defer root.Close()
	var images []string // what removed deploys could go back to
	for i, id := range ids[:len(ids)-data] {
		dir := filepath.Join(base, id)
		b, _ := os.ReadFile(filepath.Join(dir, "failed", asideList))
		for rel := range strings.SplitSeq(string(b), "\x00") {
			if rel == "" {
				continue
			}
			if err := root.RemoveAll(rel); err != nil {
				m.log().Warn("pruning a failed version's data", "stack", stack, "path", rel, "error", err)
			}
		}
		os.RemoveAll(filepath.Join(dir, "failed"))
		os.RemoveAll(filepath.Join(dir, "data"))
		if len(ids)-i > history {
			if mf, err := readManifest(dir); err == nil {
				images = slices.AppendSeq(images, maps.Values(mf.Images))
			}
			os.RemoveAll(dir)
		}
	}
	m.removeImages(stack, images)
}
