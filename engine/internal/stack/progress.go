package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/docker/compose/v5/pkg/api"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// A deploy writes what it does to log.jsonl in its snapshot directory, one Line per step or
// Compose event, so the panel can follow it live, pick it up after a reload, and read it later.
const logFile = "log.jsonl"

type Line struct {
	T     time.Time `json:"t"`
	Msg   string    `json:"msg"`
	Level string    `json:"level,omitempty"` // warn or error
}

// progress is the log of one deploy. Its methods do nothing on a nil progress, and errors writing
// it are ignored: the log must never be why a deploy fails.
type progress struct {
	mu   sync.Mutex
	f    *os.File
	last map[string]string // Compose resource → last text written, so byte counts are left out
}

func openProgress(dir string) *progress {
	f, err := os.OpenFile(filepath.Join(dir, logFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return &progress{f: f, last: map[string]string{}}
}

func (p *progress) write(level, msg string) {
	if p == nil {
		return
	}
	b, _ := json.Marshal(Line{T: time.Now().UTC(), Msg: msg, Level: level})
	p.mu.Lock()
	defer p.mu.Unlock()
	p.f.Write(append(b, '\n')) // one write per line: readers never see half of one
}

func (p *progress) Printf(format string, args ...any) { p.write("", fmt.Sprintf(format, args...)) }
func (p *progress) Warnf(format string, args ...any)  { p.write("warn", fmt.Sprintf(format, args...)) }
func (p *progress) Errorf(format string, args ...any) { p.write("error", fmt.Sprintf(format, args...)) }

func (p *progress) Close() {
	if p != nil {
		p.f.Close()
	}
}

// Start, On and Done make it Compose's api.EventProcessor.
func (p *progress) Start(context.Context, string) {}
func (p *progress) Done(string, bool)             {}

func (p *progress) On(events ...api.Resource) {
	if p == nil {
		return
	}
	for _, e := range events {
		text := e.Text
		if e.Status == api.Error || e.Status == api.Warning {
			text += " " + e.Details
		}
		p.mu.Lock()
		same := p.last[e.ID] == text
		p.last[e.ID] = text
		p.mu.Unlock()
		if same || text == "" {
			continue
		}
		level := map[api.EventStatus]string{api.Error: "error", api.Warning: "warn"}[e.Status]
		p.write(level, e.ID+": "+text)
	}
}

// setLive records the deploy a stack is running now; "" when none.
func (m *Manager) setLive(stack, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.live == nil {
		m.live = map[string]string{}
	}
	if id == "" {
		delete(m.live, stack)
	} else {
		m.live[stack] = id
	}
}

// DeployLog finds the log of deploy id of a stack: with id "", the one running now, or else the
// newest. live reports whether that deploy is still running, so a reader knows when it ends.
func (m *Manager) DeployLog(stack, id string) (path string, live func() bool, err error) {
	if !policy.StackName.MatchString(stack) || (id != "" && !FileName(id)) {
		return "", nil, fmt.Errorf("no deploy %q of stack %q", id, stack)
	}
	if id == "" {
		m.mu.Lock()
		id = m.live[stack]
		m.mu.Unlock()
	}
	base := filepath.Join(m.DataDir, "snapshots", stack)
	if id == "" {
		dirs, _ := os.ReadDir(base)
		for _, d := range slices.Backward(dirs) {
			if _, err := os.Stat(filepath.Join(base, d.Name(), logFile)); err == nil {
				id = d.Name()
				break
			}
		}
	}
	path = filepath.Join(base, id, logFile)
	if _, err := os.Stat(path); id == "" || errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("stack %s has no deploy output", stack)
	}
	return path, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.live[stack] == id
	}, nil
}
