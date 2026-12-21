package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// A proposal is a set of files waiting on the host for a human to deploy or reject: a pushed
// commit, or the images a deploy hook pulled. It lives here, not in the panel, because stack
// files never enter the panel's database.
const (
	maxProposals = 10
	proposalFile = "proposal.json"
)

type Proposal struct {
	ID      string    `json:"id"`
	Source  string    `json:"source"` // git, hook or api
	Commit  string    `json:"commit,omitempty"`
	Message string    `json:"message,omitempty"` // the commit's first line
	Author  string    `json:"author,omitempty"`
	Created time.Time `json:"created"`
	Files   []string  `json:"files"`             // written
	Deletes []string  `json:"deletes,omitempty"` // removed
	// Pulled is what a deploy hook pulled: service → digest, held if its deploy rolls back.
	Pulled  map[string]string `json:"pulled,omitempty"`
	Outcome string            `json:"outcome,omitempty"` // a deploy of it rolled back
	Reason  string            `json:"reason,omitempty"`
	// SafeReason is Reason with the stack's secrets hidden, for API keys.
	SafeReason string `json:"safeReason,omitempty"`
}

// ProposalDetail is a proposal with its text files; Binary names the others.
type ProposalDetail struct {
	*Proposal
	Files  map[string]string `json:"files"`
	Binary []string          `json:"binary,omitempty"`
}

func (m *Manager) proposalsDir(stack string) string {
	return filepath.Join(m.DataDir, "proposals", stack)
}

// proposalDir checks the names before they become a path.
func (m *Manager) proposalDir(stack, id string) (string, error) {
	if !policy.StackName.MatchString(stack) || !FileName(id) {
		return "", fmt.Errorf("no proposal %q for stack %q", id, stack)
	}
	dir := filepath.Join(m.proposalsDir(stack), id)
	if _, err := os.Stat(filepath.Join(dir, proposalFile)); err != nil {
		return "", fmt.Errorf("no proposal %q for stack %q", id, stack)
	}
	return dir, nil
}

// Propose stores files (nil: delete) as a proposal. It replaces the waiting one from the same
// source (for API keys, the same author's), and the stack keeps at most maxProposals.
func (m *Manager) Propose(stack string, p Proposal, files map[string][]byte) (*Proposal, error) {
	return m.propose(stack, p, files, true)
}

// propose is Propose; without tell, nobody is alerted (it is about to be deployed anyway).
func (m *Manager) propose(stack string, p Proposal, files map[string][]byte, tell bool) (*Proposal, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if p.Source != "git" && p.Source != "hook" && p.Source != "api" {
		return nil, fmt.Errorf("unknown proposal source %q", p.Source)
	}
	p.ID, p.Created, p.Files, p.Deletes, p.Outcome, p.Reason = time.Now().UTC().Format("20060102T150405.000000"), time.Now().UTC(), []string{}, nil, "", ""
	p.SafeReason = ""
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !FilePath(name) {
			return nil, fmt.Errorf("%q is not a file name inside the stack directory", name)
		}
		if files[name] == nil {
			p.Deletes = append(p.Deletes, name)
		} else {
			p.Files = append(p.Files, name)
		}
	}
	base := m.proposalsDir(stack)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(base, ".new-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) // gone after the rename; left only by a failure
	for _, name := range p.Files {
		if err := snapFile(tmp, name, files[name]); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err := writeSync(filepath.Join(tmp, proposalFile), b); err != nil {
		return nil, err
	}
	old, _ := m.Proposals(stack)
	if err := os.Rename(tmp, filepath.Join(base, p.ID)); err != nil {
		return nil, err
	}
	for i, o := range old {
		// Keys never push out what Git or a hook left waiting.
		if (o.Source == p.Source && (p.Source != "api" || o.Author == p.Author)) ||
			(i >= maxProposals-1 && (p.Source != "api" || o.Source == "api")) {
			os.RemoveAll(filepath.Join(base, o.ID))
		}
	}
	what := "A deploy hook pulled new images for " + stack
	if p.Source == "api" {
		what = fmt.Sprintf("A change to %s from %s", stack, p.Author)
	}
	if p.Source == "git" {
		what = fmt.Sprintf("Commit %.7s for %s", p.Commit, stack)
		if p.Message != "" {
			what += ` ("` + p.Message + `")`
		}
	}
	if tell {
		m.notify("proposal.created", stack, "", "%s is waiting for approval", what)
	}
	return &p, nil
}

// PlanProposal shows what deploying a waiting proposal would do.
func (m *Manager) PlanProposal(ctx context.Context, stack, id string) (*Plan, error) {
	files, _, err := m.proposed(stack, id)
	if err != nil {
		return nil, err
	}
	return m.planFiles(ctx, stack, files, false)
}

// Proposals lists a stack's waiting proposals, newest first.
func (m *Manager) Proposals(stack string) ([]Proposal, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	entries, err := os.ReadDir(m.proposalsDir(stack))
	if errors.Is(err, fs.ErrNotExist) {
		return []Proposal{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Proposal{}
	for _, e := range slices.Backward(entries) {
		if !e.IsDir() || !FileName(e.Name()) || e.Name()[0] == '.' {
			continue
		}
		p, err := readProposal(filepath.Join(m.proposalsDir(stack), e.Name()))
		if err != nil {
			continue
		}
		p.ID = e.Name()
		out = append(out, *p)
	}
	return out, nil
}

func readProposal(dir string) (*Proposal, error) {
	b, err := os.ReadFile(filepath.Join(dir, proposalFile))
	if err != nil {
		return nil, err
	}
	var p Proposal
	return &p, json.Unmarshal(b, &p)
}

// proposed reads a proposal's files as a deploy takes them: nil for those it deletes.
func (m *Manager) proposed(stack, id string) (map[string][]byte, *Proposal, error) {
	dir, err := m.proposalDir(stack, id)
	if err != nil {
		return nil, nil, err
	}
	p, err := readProposal(dir)
	if err != nil {
		return nil, nil, err
	}
	p.ID = id
	files := map[string][]byte{}
	for _, name := range p.Files {
		if !FilePath(name) {
			return nil, nil, fmt.Errorf("proposal %s: bad file name %q", id, name)
		}
		if files[name], err = os.ReadFile(filepath.Join(dir, "files", filepath.FromSlash(name))); err != nil {
			return nil, nil, err
		}
	}
	for _, name := range p.Deletes {
		if !FilePath(name) {
			return nil, nil, fmt.Errorf("proposal %s: bad file name %q", id, name)
		}
		files[name] = nil
	}
	return files, p, nil
}

// ProposalFiles returns a proposal with its text files, for a human to review.
func (m *Manager) ProposalFiles(stack, id string) (*ProposalDetail, error) {
	files, p, err := m.proposed(stack, id)
	if err != nil {
		return nil, err
	}
	d := &ProposalDetail{Proposal: p, Files: map[string]string{}}
	for _, name := range p.Files {
		if utf8.Valid(files[name]) {
			d.Files[name] = string(files[name])
		} else {
			d.Binary = append(d.Binary, name)
		}
	}
	return d, nil
}

// Reject forgets a proposal.
func (m *Manager) Reject(stack, id string) error {
	dir, err := m.proposalDir(stack, id)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// settle ends a proposal after a deploy of it: gone once deployed, marked once rolled back.
func (m *Manager) settle(j *journal, outcome string) {
	dir, err := m.proposalDir(j.Stack, j.Proposal)
	if err != nil {
		return // rejected or replaced meanwhile
	}
	p, err := readProposal(dir)
	if err != nil {
		return
	}
	if outcome == "deployed" {
		if p.Source == "git" {
			m.gitDeployed(j.Stack, p.Commit, p.Files)
		}
		os.RemoveAll(dir)
		return
	}
	p.Outcome, p.Reason, p.SafeReason = outcome, j.Reason, j.SafeReason
	if b, err := json.Marshal(p); err == nil {
		err = writeSync(filepath.Join(dir, proposalFile), b)
		if err != nil {
			m.log().Error("marking a proposal", "stack", j.Stack, "error", err)
		}
	}
}
