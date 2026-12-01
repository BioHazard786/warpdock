package stack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/cli/cli/command"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// A deploy runs plan → snapshot → apply → health gate, and rolls back on any failure. Each
// step is written to a journal on the host first, so a deploy the agent never finished is
// rolled back (or, before anything changed, resumed) by Recover when it starts again.
const (
	phaseSnapshot = "snapshot"
	phaseApply    = "apply"
	phaseGate     = "gate"
	phaseRollback = "rollback"

	keepSnapshots = 3
)

var (
	ErrPlanChanged = errors.New("the stack changed since it was planned; plan again")
	errCrash       = errors.New("simulated crash") // tests only
)

type Manager struct {
	Guard     *guard.Guard
	StacksDir string        // one directory per stack
	DataDir   string        // journals and snapshots
	Self      string        // the stack Warpdock itself runs in; never changed
	Window    time.Duration // health gate after a deploy; default 60s
	Log       *slog.Logger

	crashAt string // tests: stop right after this phase is journaled

	mu   sync.Mutex
	busy map[string]bool
}

type Plan struct {
	Stack      string       `json:"stack"`
	Hash       string       `json:"hash"` // Deploy refuses if this no longer matches
	Changes    []Change     `json:"changes"`
	Recreate   []string     `json:"recreate"` // services that get new containers
	Remove     []string     `json:"remove"`   // services whose containers go away
	Violations []Violation  `json:"violations"`
	Drift      bool         `json:"drift"` // planning the files on disk: Docker no longer matches them
	Snapshot   SnapshotPlan `json:"snapshot"`
}

type SnapshotPlan struct {
	Mounts    []Mount  `json:"mounts"`
	Stop      []string `json:"stop"` // services stopped while the snapshot is taken
	Bytes     int64    `json:"bytes"`
	FreeBytes int64    `json:"freeBytes"`
}

type DeployOptions struct {
	SkipSnapshot bool // no data snapshot: a rollback restores files and images only
}

type Result struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"` // deployed or rolled-back
	Reason  string `json:"reason,omitempty"`
}

type journal struct {
	ID      string            `json:"id"`
	Stack   string            `json:"stack"`
	Phase   string            `json:"phase"`
	Reason  string            `json:"reason,omitempty"`
	Started time.Time         `json:"started"`
	Files   map[string]bool   `json:"files"`  // file → existed before (old copy in the snapshot)
	Images  map[string]string `json:"images"` // service → image ID it ran before
	Mounts  []Mount           `json:"mounts"`
	Stop    []string          `json:"stop"`
	Data    bool              `json:"data"` // the data snapshot is complete
	Gate    []string          `json:"gate"`
}

func (m *Manager) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

func upOptions(p *types.Project) api.UpOptions {
	return api.UpOptions{Create: api.CreateOptions{RemoveOrphans: true, Inherit: true}, Start: api.StartOptions{Project: p}}
}

// state is a stack as it is now, and as it would be with the proposed files.
type state struct {
	c          *client.Client
	svc        api.Compose
	cli        *command.DockerCli
	cur, next  *types.Project // cur is nil for a stack without files yet
	containers []container.Summary
}

func (m *Manager) open(ctx context.Context, stack string, proposed map[string][]byte) (*state, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if err := os.MkdirAll(filepath.Join(m.StacksDir, stack), 0o755); err != nil {
		return nil, err
	}
	c, err := m.Guard.Client(stack)
	if err != nil {
		return nil, err
	}
	st := &state{c: c}
	if st.svc, st.cli, err = newCompose(c); err != nil {
		c.Close()
		return nil, err
	}
	if st.cur, _, err = loadWith(ctx, m.StacksDir, stack, nil); errors.Is(err, errNoCompose) {
		err = nil
	}
	st.next = st.cur
	if err == nil && proposed != nil {
		st.next, _, err = loadWith(ctx, m.StacksDir, stack, proposed)
	}
	if err == nil {
		st.containers, err = listStack(ctx, c, stack)
	}
	if err == nil && st.cur == nil && len(st.containers) > 0 {
		err = fmt.Errorf("stack %s already runs on this host but was started elsewhere, so it is read-only", stack)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return st, nil
}

// Plan shows what deploying the proposed files would do, without changing anything.
// With no files it plans the files on disk, which reports drift.
func (m *Manager) Plan(ctx context.Context, stack string, proposed map[string][]byte) (*Plan, error) {
	st, err := m.open(ctx, stack, proposed)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	return m.plan(ctx, stack, st, proposed == nil)
}

func (m *Manager) plan(ctx context.Context, stack string, st *state, drift bool) (*Plan, error) {
	if st.next == nil {
		return nil, fmt.Errorf("stack %s: %w", stack, errNoCompose)
	}
	pc, err := newPlanClient(st.c, st.cli, m.Guard.Check(stack))
	if err != nil {
		return nil, err
	}
	dry, _, err := newCompose(pc)
	if err != nil {
		return nil, err
	}
	if err := dry.Up(ctx, st.next, upOptions(st.next)); err != nil {
		return nil, fmt.Errorf("planning %s: %w", stack, err)
	}
	p := &Plan{Stack: stack, Changes: diff(st.cur, st.next), Recreate: slices.Sorted(slices.Values(pc.services)), Violations: pc.violations}
	for _, c := range st.containers {
		if s := c.Labels[api.ServiceLabel]; !slices.Contains(p.Remove, s) {
			if _, ok := st.next.Services[s]; !ok {
				p.Remove = append(p.Remove, s)
			}
		}
	}
	slices.Sort(p.Remove)
	p.Drift = drift && len(p.Recreate)+len(p.Remove) > 0
	if p.Snapshot.Mounts, p.Snapshot.Stop, err = m.dataMounts(ctx, stack, st.containers, append(slices.Clone(p.Recreate), p.Remove...)); err != nil {
		return nil, err
	}
	p.Snapshot.Bytes, p.Snapshot.FreeBytes = size(ctx, st.c, p.Snapshot.Mounts), free(m.DataDir)

	h := sha256.New()
	y, err := st.next.MarshalYAML()
	if err != nil {
		return nil, err
	}
	h.Write(y)
	cs := slices.SortedFunc(slices.Values(st.containers), func(a, b container.Summary) int { return strings.Compare(a.ID, b.ID) })
	for _, c := range cs {
		fmt.Fprintf(h, "%s %s\n", c.ID, c.ImageID)
	}
	p.Hash = hex.EncodeToString(h.Sum(nil))
	// Empty lists, not null, for the web app.
	p.Changes, p.Recreate, p.Remove, p.Violations = orEmpty(p.Changes), orEmpty(p.Recreate), orEmpty(p.Remove), orEmpty(p.Violations)
	p.Snapshot.Mounts, p.Snapshot.Stop = orEmpty(p.Snapshot.Mounts), orEmpty(p.Snapshot.Stop)
	return p, nil
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (m *Manager) acquire(stack string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[string]bool{}
	}
	if m.busy[stack] {
		return false
	}
	m.busy[stack] = true
	return true
}

func (m *Manager) release(stack string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.busy, stack)
}

// Deploy writes the proposed files and applies them, if the stack still matches planHash.
func (m *Manager) Deploy(ctx context.Context, stack string, proposed map[string][]byte, planHash string, opts DeployOptions) (*Result, error) {
	if stack == m.Self {
		return nil, fmt.Errorf("Warpdock does not change the stack it runs in (%s)", stack)
	}
	if !m.acquire(stack) {
		return nil, fmt.Errorf("stack %s is already being deployed", stack)
	}
	defer m.release(stack)
	if _, err := os.Stat(m.journalPath(stack)); err == nil {
		return nil, fmt.Errorf("stack %s has an unfinished deploy; Warpdock recovers it when it starts", stack)
	}
	st, err := m.open(ctx, stack, proposed)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	p, err := m.plan(ctx, stack, st, false)
	if err != nil {
		return nil, err
	}
	if p.Hash != planHash {
		return nil, ErrPlanChanged
	}
	if len(p.Violations) > 0 {
		return nil, fmt.Errorf("the plan breaks this host's policy: %s", p.Violations[0].Error())
	}
	if !opts.SkipSnapshot && p.Snapshot.Bytes > p.Snapshot.FreeBytes {
		return nil, fmt.Errorf("the snapshot needs %d bytes and %d are free; free some space or deploy without a snapshot", p.Snapshot.Bytes, p.Snapshot.FreeBytes)
	}
	if err := pullMissing(ctx, st, p.Recreate); err != nil {
		return nil, fmt.Errorf("pulling images (nothing was changed): %w", err)
	}

	// From here on the host changes: finish (or roll back) even if the caller goes away.
	ctx = context.WithoutCancel(ctx)
	j := &journal{ID: time.Now().UTC().Format("20060102T150405.000000"), Stack: stack, Phase: phaseSnapshot, Started: time.Now(),
		Files: map[string]bool{}, Images: map[string]string{}, Gate: p.Recreate}
	dir := m.snapshotDir(j)
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, stack))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	for name := range proposed {
		b, err := root.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			j.Files[name] = false
			continue
		}
		if err != nil {
			return nil, err
		}
		j.Files[name] = true
		if err := writeSync(filepath.Join(dir, "files", name), b); err != nil {
			return nil, err
		}
	}
	old := map[string]bool{}
	for _, c := range st.containers {
		old[c.ID] = true
		if c.Labels[api.OneoffLabel] != "True" {
			j.Images[c.Labels[api.ServiceLabel]] = c.ImageID
		}
	}
	if !opts.SkipSnapshot {
		j.Mounts, j.Stop = p.Snapshot.Mounts, p.Snapshot.Stop
	}
	if err := m.step(j, phaseSnapshot); err != nil {
		return nil, err
	}

	if len(j.Mounts) > 0 {
		if err := stopServices(ctx, st.c, st.containers, j.Stop); err != nil {
			return m.rollback(ctx, j, "stopping for the snapshot: "+err.Error())
		}
		if err := copyOut(ctx, st.c, j.Mounts, filepath.Join(dir, "data")); err != nil {
			os.RemoveAll(filepath.Join(dir, "data")) // useless, and it may be what filled the disk
			return m.rollback(ctx, j, "snapshot: "+err.Error())
		}
		j.Data = true
	}
	if err := m.step(j, phaseApply); err != nil {
		j.Data = false // nothing changed yet: just start the stack again
		return m.abort(ctx, j, err)
	}
	for name, b := range proposed {
		if err := writeFile(root, name, b); err != nil {
			return m.rollback(ctx, j, "writing "+name+": "+err.Error())
		}
	}
	if err := st.svc.Up(ctx, st.next, upOptions(st.next)); err != nil {
		return m.rollback(ctx, j, "deploy failed: "+err.Error())
	}
	if err := m.step(j, phaseGate); err != nil {
		return m.abort(ctx, j, err)
	}
	if err := m.gate(ctx, st.c, stack, j.Gate, old); err != nil {
		return m.rollback(ctx, j, err.Error())
	}
	m.finish(j)
	return &Result{ID: j.ID, Outcome: "deployed"}, nil
}

// pullMissing downloads images the host lacks while the old version still runs, so the downtime
// of the snapshot has no download in it and a failed pull changes nothing.
func pullMissing(ctx context.Context, st *state, services []string) error {
	var missing []string
	for _, name := range services {
		s := st.next.Services[name]
		if s.Image == "" || s.PullPolicy == types.PullPolicyNever {
			continue
		}
		if _, err := st.c.ImageInspect(ctx, s.Image); cerrdefs.IsNotFound(err) {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	p, err := st.next.WithSelectedServices(missing, types.IgnoreDependencies)
	if err != nil {
		return err
	}
	return st.svc.Pull(ctx, p, api.PullOptions{})
}

// abort rolls back because the journal could not be written (a full disk, most likely).
func (m *Manager) abort(ctx context.Context, j *journal, err error) (*Result, error) {
	if errors.Is(err, errCrash) {
		return nil, err
	}
	return m.rollback(ctx, j, "writing the deploy journal: "+err.Error())
}

// writeSync writes a file a rollback depends on, so it also survives a power cut.
func writeSync(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// step journals the phase before doing it.
func (m *Manager) step(j *journal, phase string) error {
	j.Phase = phase
	if err := os.MkdirAll(filepath.Dir(m.journalPath(j.Stack)), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	tmp := m.journalPath(j.Stack) + ".tmp"
	if err := writeSync(tmp, b); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.journalPath(j.Stack)); err != nil {
		return err
	}
	if m.crashAt == phase {
		return errCrash
	}
	return nil
}

func (m *Manager) journalPath(stack string) string {
	return filepath.Join(m.DataDir, "journal", stack+".json")
}

func (m *Manager) snapshotDir(j *journal) string {
	return filepath.Join(m.DataDir, "snapshots", j.Stack, j.ID)
}

// finish closes the journal and keeps the newest snapshots, with the failed data they hold.
func (m *Manager) finish(j *journal) {
	if err := os.Remove(m.journalPath(j.Stack)); err != nil {
		m.log().Error("closing the deploy journal", "stack", j.Stack, "error", err)
	}
	dirs, _ := os.ReadDir(filepath.Join(m.DataDir, "snapshots", j.Stack))
	if len(dirs) <= keepSnapshots {
		return
	}
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, j.Stack))
	if err != nil {
		m.log().Error("pruning old snapshots", "stack", j.Stack, "error", err)
		return
	}
	defer root.Close()
	for _, d := range dirs[:len(dirs)-keepSnapshots] {
		dir := filepath.Join(m.DataDir, "snapshots", j.Stack, d.Name())
		b, _ := os.ReadFile(filepath.Join(dir, "failed", asideList))
		for rel := range strings.SplitSeq(string(b), "\x00") {
			if rel == "" {
				continue
			}
			if err := root.RemoveAll(rel); err != nil {
				m.log().Warn("pruning a failed version's data", "stack", j.Stack, "path", rel, "error", err)
			}
		}
		os.RemoveAll(dir)
	}
}

func writeFile(root *os.Root, name string, b []byte) error {
	mode := os.FileMode(0o644)
	if strings.HasSuffix(name, ".env") {
		mode = 0o600 // secrets; an existing file keeps its own mode
	}
	return root.WriteFile(name, b, mode)
}

// gate watches the new containers (those not in old) for the window: any unhealthy, restarting or
// failed one fails the deploy. Containers with a healthcheck must turn healthy, and get their
// start_period on top of the window; the rest must keep running.
func (m *Manager) gate(ctx context.Context, c *client.Client, stack string, services []string, old map[string]bool) error {
	window := m.Window
	if window == 0 {
		window = 60 * time.Second
	}
	deadline := time.Now().Add(window)
	for {
		cs, err := listStack(ctx, c, stack)
		if err != nil {
			return err
		}
		waiting, allChecked, grace := "", true, time.Duration(0)
		for _, s := range cs {
			if old[s.ID] || !slices.Contains(services, s.Labels[api.ServiceLabel]) || s.Labels[api.OneoffLabel] == "True" {
				continue
			}
			res, err := c.ContainerInspect(ctx, s.ID, client.ContainerInspectOptions{})
			if err != nil {
				return err
			}
			ct, name := res.Container, strings.TrimPrefix(res.Container.Name, "/")
			st := ct.State
			switch {
			case st.Health != nil && st.Health.Status == container.Unhealthy:
				return fmt.Errorf("%s is unhealthy%s", name, lastProbe(st.Health))
			case st.Restarting || ct.RestartCount > 0:
				return fmt.Errorf("%s keeps restarting (exit code %d)", name, st.ExitCode)
			case st.Status == container.StateExited && (st.ExitCode != 0 || ct.HostConfig.RestartPolicy.IsAlways() || ct.HostConfig.RestartPolicy.IsUnlessStopped()):
				return fmt.Errorf("%s exited with code %d", name, st.ExitCode)
			case st.Status != container.StateRunning && st.Status != container.StateExited:
				return fmt.Errorf("%s is %s", name, st.Status)
			}
			if st.Health == nil {
				allChecked = false
			} else if st.Health.Status != container.Healthy {
				waiting = name
				if ct.Config != nil && ct.Config.Healthcheck != nil {
					grace = max(grace, ct.Config.Healthcheck.StartPeriod)
				}
			}
		}
		if allChecked && waiting == "" {
			return nil // every container proved itself healthy; no need to wait out the window
		}
		if time.Now().After(deadline.Add(grace)) {
			if waiting != "" {
				return fmt.Errorf("%s did not become healthy within %s", waiting, window+grace)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func lastProbe(h *container.Health) string {
	if len(h.Log) == 0 {
		return ""
	}
	out := strings.TrimSpace(h.Log[len(h.Log)-1].Output)
	if len(out) > 300 {
		out = out[:300]
	}
	if out == "" {
		return ""
	}
	return ": " + out
}

func (m *Manager) rollback(ctx context.Context, j *journal, reason string) (*Result, error) {
	j.Reason = reason
	if err := m.step(j, phaseRollback); errors.Is(err, errCrash) {
		return nil, err
	} else if err != nil { // the previous phase is still journaled, and recovers the same way
		m.log().Error("journaling a rollback", "stack", j.Stack, "error", err)
	}
	m.log().Warn("rolling back", "stack", j.Stack, "deploy", j.ID, "reason", reason)
	if err := m.undo(ctx, j); err != nil {
		return nil, fmt.Errorf("rolling back %s after %q: %w (Warpdock retries when it starts)", j.Stack, reason, err)
	}
	m.finish(j)
	return &Result{ID: j.ID, Outcome: "rolled-back", Reason: reason}, nil
}

// undo puts files, images and (when snapshotted) data back. It is safe to repeat.
func (m *Manager) undo(ctx context.Context, j *journal) error {
	dir := m.snapshotDir(j)
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, j.Stack))
	if err != nil {
		return err
	}
	defer root.Close()
	c, err := m.Guard.Client(j.Stack)
	if err != nil {
		return err
	}
	defer c.Close()
	svc, _, err := newCompose(c)
	if err != nil {
		return err
	}

	if j.Data { // keep the failed version's data before replacing it
		cs, err := listStack(ctx, c, j.Stack)
		if err != nil {
			return err
		}
		if err := stopServices(ctx, c, cs, nil); err != nil {
			return err
		}
		if err := m.keepFailed(ctx, c, root, cs, j); err != nil {
			return err
		}
	}

	for name, existed := range j.Files {
		if !existed {
			if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "files", name))
		if err != nil {
			return err
		}
		if err := writeFile(root, name, b); err != nil {
			return err
		}
	}

	prev, err := Load(ctx, m.StacksDir, j.Stack)
	if errors.Is(err, errNoCompose) { // a first deploy: there is nothing to go back to
		return svc.Down(ctx, j.Stack, api.DownOptions{RemoveOrphans: true})
	}
	if err != nil {
		return err
	}
	// A tag that has moved since must not bring back a different image.
	for name, id := range j.Images {
		s, ok := prev.Services[name]
		if !ok || id == "" {
			continue
		}
		if img, err := c.ImageInspect(ctx, s.Image); err != nil || img.ID != id {
			s.Image, s.PullPolicy = id, types.PullPolicyNever
			prev.Services[name] = s
		}
	}
	if !j.Data {
		return svc.Up(ctx, prev, upOptions(prev))
	}
	if err := svc.Down(ctx, j.Stack, api.DownOptions{Project: prev, RemoveOrphans: true}); err != nil {
		return err
	}
	restored := map[int]bool{}
	for i, mt := range j.Mounts {
		switch mt.Kind {
		case "volume":
			if _, err := c.VolumeRemove(ctx, mt.Name, client.VolumeRemoveOptions{Force: true}); err != nil && !strings.Contains(err.Error(), "no such volume") {
				return err
			}
		case "bind":
			rel, _ := filepath.Rel(root.Name(), mt.Name)
			if restored[i], err = restoreFile(root, rel, archive(dir, i)); err != nil {
				return fmt.Errorf("restoring %s: %w", mt.Name, err)
			}
			if restored[i] {
				continue
			}
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
		}
	}
	if err := svc.Create(ctx, prev, upOptions(prev).Create); err != nil {
		return err
	}
	if err := copyIn(ctx, c, j.Stack, j.Mounts, dir, restored); err != nil {
		return err
	}
	return svc.Start(ctx, j.Stack, api.StartOptions{Project: prev})
}

// keepFailed saves the data the failed version left: volumes as archives in the snapshot,
// bind directories renamed to a hidden sibling, .<name>.failed-<deploy> (a rename in place needs
// no write access to the directory itself, which a container often owns).
func (m *Manager) keepFailed(ctx context.Context, c *client.Client, root *os.Root, cs []container.Summary, j *journal) error {
	failed := filepath.Join(m.snapshotDir(j), "failed")
	if err := os.MkdirAll(failed, 0o700); err != nil {
		return err
	}
	for i, mt := range j.Mounts {
		switch mt.Kind {
		case "volume":
			file := filepath.Join(failed, strconv.Itoa(i)+".tar")
			if _, err := os.Stat(file); err == nil {
				continue // kept by an earlier attempt
			}
			if id := mounting(cs, mt); id != "" {
				if err := copyMount(ctx, c, id, mt.Destination, file); err != nil {
					m.log().Warn("could not keep the failed version's data", "volume", mt.Name, "error", err)
				}
			}
		case "bind":
			rel, _ := filepath.Rel(root.Name(), mt.Name)
			aside := filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+".failed-"+j.ID)
			if _, err := root.Lstat(aside); err == nil {
				continue
			}
			if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := root.Rename(rel, aside); err != nil {
				return err
			}
			if err := appendAside(filepath.Join(failed, asideList), aside); err != nil {
				m.log().Warn("the failed version's data will not be pruned", "path", aside, "error", err)
			}
		}
	}
	return nil
}

// asideList names the directories set aside for a failed version, so finish can prune them with its snapshot.
const asideList = "aside"

func appendAside(file, rel string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(rel + "\x00")
	return errors.Join(err, f.Close())
}

// Recover finishes deploys the agent stopped in the middle of: before anything changed it just
// starts the stack again, otherwise it rolls back.
func (m *Manager) Recover(ctx context.Context) error {
	paths, _ := filepath.Glob(filepath.Join(m.DataDir, "journal", "*.json"))
	var errs []error
	for _, path := range paths {
		stack := strings.TrimSuffix(filepath.Base(path), ".json")
		if !m.acquire(stack) {
			continue
		}
		if err := m.recoverOne(ctx, path); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		}
		m.release(stack)
	}
	return errors.Join(errs...)
}

// recoverOne reads the journal only now that the stack is ours: a deploy may have just closed it.
func (m *Manager) recoverOne(ctx context.Context, path string) error {
	var j journal
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	if j.Phase == phaseSnapshot { // files untouched; some services may be stopped
		return m.restart(ctx, &j)
	}
	reason := j.Reason
	if reason == "" {
		reason = "Warpdock stopped during the deploy"
	}
	_, err = m.rollback(ctx, &j, reason)
	return err
}

func (m *Manager) restart(ctx context.Context, j *journal) error {
	st, err := m.open(ctx, j.Stack, nil)
	if err != nil {
		return err
	}
	defer st.c.Close()
	if st.cur != nil {
		if err := st.svc.Up(ctx, st.cur, upOptions(st.cur)); err != nil {
			return err
		}
	}
	m.finish(j)
	return nil
}
