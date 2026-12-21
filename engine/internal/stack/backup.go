// Scheduled and off-site backups. A backup is a deploy's snapshot without the deploy: the same
// directory, manifest and history entry, so restoring one is the ordinary undo. What runs, where
// it goes and for how long it is kept comes from backup.yaml on the host, never from the panel.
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
	"strings"
	"time"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const (
	triggerBackup   = "backup"
	outcomeBackedUp = "backed-up"
	crashStopped    = "backup-stopped" // tests: stop once the services are stopped for a backup
	// How many finished snapshots wait for an unreachable destination before the oldest is given up.
	maxStaged = 3
)

var errNoBackups = errors.New("backups are not set up on this host; see /etc/warpdock/backup.yaml in the docs")

// EnableBackups turns backups on. host is what this host's copies are filed under, unless
// backup.yaml names one.
func (m *Manager) EnableBackups(cfg *backup.Config, host string) {
	m.Backups = cfg
	if cfg != nil && cfg.Offsite() {
		m.store = backup.NewStore(cfg, filepath.Join(m.DataDir, "kopia"), host)
	}
}

// backupState is what the host remembers about a stack's backups between runs.
type backupState struct {
	Tried     time.Time    `json:"tried,omitzero"`
	OK        time.Time    `json:"ok,omitzero"`    // the last local backup that finished
	Since     time.Time    `json:"since,omitzero"` // when the scheduler first saw the stack
	Told      time.Time    `json:"told,omitzero"`  // when it last said the backups are stale
	Error     string       `json:"error,omitempty"`
	Outage    float64      `json:"outage,omitempty"` // seconds the services were stopped last time
	LastCopy  time.Time    `json:"lastCopy,omitzero"`
	CopyError string       `json:"copyError,omitempty"`
	Fetched   *backup.Copy `json:"fetched,omitempty"`
	FetchErr  string       `json:"fetchError,omitempty"`
	Drill     *DrillResult `json:"drill,omitempty"`
}

func (m *Manager) backupPath(stack string) string {
	return filepath.Join(m.DataDir, "backups", stack+".json")
}

func (m *Manager) readBackups(stack string) backupState {
	var st backupState
	if b, err := os.ReadFile(m.backupPath(stack)); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

func (m *Manager) changeBackups(stack string, fn func(*backupState)) {
	m.bmu.Lock()
	defer m.bmu.Unlock()
	st := m.readBackups(stack)
	fn(&st)
	b, err := json.Marshal(st)
	path := m.backupPath(stack)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		if err = writeSync(path+".tmp", b); err == nil {
			err = os.Rename(path+".tmp", path)
		}
	}
	if err != nil {
		m.log().Error("saving the backup state", "stack", stack, "error", err)
	}
}

// BackupNow snapshots a stack's files and data as they are. The services that write the data are
// stopped for the copy and then started again, as they were: nothing is deployed.
func (m *Manager) BackupNow(ctx context.Context, stack, by string) (*Result, error) {
	if m.Backups == nil {
		return nil, errNoBackups
	}
	if !m.acquire(stack) {
		return nil, fmt.Errorf("stack %s is %w", stack, errBusy)
	}
	defer m.release(stack)
	if err := m.changeable(stack); err != nil {
		return nil, err
	}
	st, err := m.open(ctx, stack, nil)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	if st.cur == nil {
		return nil, fmt.Errorf("stack %s: %w", stack, errNoCompose)
	}
	var services, running []string
	for _, c := range st.containers {
		if s := c.Labels[api.ServiceLabel]; c.Labels[api.OneoffLabel] != "True" && !slices.Contains(services, s) {
			services = append(services, s)
		}
	}
	mounts, stop, _, err := m.dataMounts(ctx, stack, st.containers, services)
	if err != nil {
		return nil, err
	}
	for _, c := range st.containers {
		if s := c.Labels[api.ServiceLabel]; c.State == container.StateRunning && slices.Contains(stop, s) && !slices.Contains(running, s) {
			running = append(running, s)
		}
	}
	if need, have := m.size(ctx, st.c, mounts), free(m.DataDir); need > have {
		return nil, fmt.Errorf("the backup needs %d bytes and %d are free", need, have)
	}

	j := &journal{ID: time.Now().UTC().Format("20060102T150405.000000"), Stack: stack, Dir: filepath.Join(m.StacksDir, stack),
		Phase: phaseSnapshot, Started: time.Now(), Files: map[string]bool{}, Images: map[string]string{}, Digests: map[string]string{},
		Trigger: triggerBackup, By: by, Mounts: mounts, Stop: running}
	dir := m.snapshotDir(j)
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	finished := false
	defer func() {
		if !finished && m.crashAt == "" {
			os.RemoveAll(dir)
		}
	}()
	files, err := m.Files(stack)
	if err != nil {
		return nil, err
	}
	for name, b := range files {
		if err := snapFile(dir, name, []byte(b)); err != nil {
			return nil, err
		}
		j.Kept = append(j.Kept, name)
	}
	slices.Sort(j.Kept)
	for _, c := range st.containers {
		if c.Labels[api.OneoffLabel] != "True" {
			j.Images[c.Labels[api.ServiceLabel]] = c.ImageID
			if img, err := st.c.ImageInspect(ctx, c.ImageID); err == nil && len(img.RepoDigests) > 0 {
				j.Digests[c.Labels[api.ServiceLabel]] = img.RepoDigests[0]
			}
		}
	}

	j.prog = openProgress(dir)
	defer j.prog.Close()
	m.setLive(stack, j.ID)
	defer m.setLive(stack, "")
	if err := m.step(j, phaseSnapshot); err != nil {
		os.Remove(m.journalPath(stack))
		return nil, err
	}
	ctx = context.WithoutCancel(ctx) // services are about to stop: they are started again whoever goes away
	stopped := time.Now()
	var copyErr error
	if len(mounts) > 0 {
		if len(running) > 0 {
			j.prog.Printf("Stopping %s for the backup", strings.Join(running, ", "))
			copyErr = stopServices(ctx, st.c, st.containers, running)
		}
		if m.crashAt == crashStopped {
			return nil, errCrash
		}
		if copyErr == nil {
			copyErr = copyOut(ctx, st.c, mounts, filepath.Join(dir, "data"), j.prog)
		}
	}
	startErr := startAgain(ctx, st.svc, stack, running)
	outage := time.Since(stopped)
	if startErr != nil {
		m.notify("backup.failed", stack, j.ID, "%s was stopped for its backup and did not start again: %s", stack, startErr)
	}
	if copyErr != nil {
		os.Remove(m.journalPath(stack))
		return nil, errors.Join(copyErr, startErr)
	}
	j.Data = len(mounts) > 0
	j.prog.Printf("Backed up.")
	finished = true
	m.finish(j, outcomeBackedUp)
	m.changeBackups(stack, func(b *backupState) {
		b.OK, b.Error = time.Now().UTC(), ""
		if len(running) > 0 {
			b.Outage = outage.Seconds()
		}
	})
	if startErr != nil {
		return nil, fmt.Errorf("the backup was taken, but the services did not start again: %w", startErr)
	}
	return &Result{ID: j.ID, Outcome: outcomeBackedUp}, nil
}

var errBusy = errors.New("being deployed or backed up right now")

// startAgain starts the services a backup stopped. Start, not Up: Up would also apply whatever
// is edited on disk and not deployed yet.
func startAgain(ctx context.Context, svc api.Compose, stack string, services []string) error {
	if len(services) == 0 {
		return nil
	}
	var err error
	for try := range 3 {
		if err = svc.Start(ctx, stack, api.StartOptions{Services: services}); err == nil {
			return nil
		}
		time.Sleep(time.Duration(try+1) * time.Second)
	}
	return err
}

// recoverBackup finishes a backup the agent died in: what it stopped is started, and the
// half-written snapshot goes.
func (m *Manager) recoverBackup(ctx context.Context, j *journal) error {
	st, err := m.open(ctx, j.Stack, nil)
	if err != nil {
		return err
	}
	defer st.c.Close()
	if _, err := readManifest(m.snapshotDir(j)); err == nil { // it had finished, all but closing the journal
		return os.Remove(m.journalPath(j.Stack))
	}
	if err := startAgain(ctx, st.svc, j.Stack, j.Stop); err != nil {
		return err
	}
	if err := os.RemoveAll(m.snapshotDir(j)); err != nil {
		return err
	}
	return os.Remove(m.journalPath(j.Stack))
}

func (m *Manager) stagedDir(stack string) string {
	return filepath.Join(m.DataDir, "outbox-backup", stack)
}

// stage sets a finished snapshot aside for upload. Hard links: it costs no space, and pruning the
// history later does not take it from under the upload.
func (m *Manager) stage(j *journal, outcome string) {
	if m.store == nil || m.Backups.Every(j.Stack) == 0 || !(outcome == outcomeBackedUp || outcome == "deployed" && j.Data) {
		return
	}
	src, dst := m.snapshotDir(j), filepath.Join(m.stagedDir(j.Stack), j.ID)
	tmp := dst + ".partial"
	err := os.RemoveAll(tmp)
	if err == nil {
		err = os.MkdirAll(tmp, 0o700)
	}
	for _, part := range []string{manifestFile, "files", "data"} {
		if err != nil {
			break
		}
		err = linkTree(filepath.Join(src, part), filepath.Join(tmp, part))
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.RemoveAll(tmp)
		m.notify("backup.failed", j.Stack, j.ID, "A copy of %s could not be set aside for upload: %s", j.Stack, err)
		return
	}
	waiting := m.staged(j.Stack)
	for _, id := range waiting[:max(len(waiting)-maxStaged, 0)] {
		os.RemoveAll(filepath.Join(m.stagedDir(j.Stack), id))
		m.notify("backup.skipped", j.Stack, id, "%d newer snapshots of %s are waiting for the backup destination, so the one from %s will not be copied off the host", maxStaged, j.Stack, id)
	}
}

func linkTree(src, dst string) error {
	if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		return os.Link(path, to)
	})
}

// staged lists the snapshots of a stack waiting to be uploaded, oldest first.
func (m *Manager) staged(stack string) []string {
	entries, _ := os.ReadDir(m.stagedDir(stack))
	var ids []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasSuffix(e.Name(), ".partial") {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

// uploadPending sends what is staged for a stack to the destination, oldest first, and stops at
// the first failure: the next round tries again.
func (m *Manager) uploadPending(ctx context.Context, stack string) error {
	if m.store == nil {
		return nil
	}
	m.upmu.Lock()
	defer m.upmu.Unlock()
	for _, id := range m.staged(stack) {
		dir := filepath.Join(m.stagedDir(stack), id)
		mf, err := readManifest(dir)
		if err == nil {
			err = m.store.Put(ctx, stack, id, mf.Trigger, mf.Started, dir)
		}
		if err != nil {
			told := m.readBackups(stack).CopyError
			m.changeBackups(stack, func(b *backupState) { b.CopyError = err.Error() })
			if told == "" {
				m.notify("backup.failed", stack, id, "%s could not be copied to the backup destination: %s", stack, err)
			}
			return err
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		m.changeBackups(stack, func(b *backupState) { b.LastCopy, b.CopyError = time.Now().UTC(), "" })
	}
	return nil
}

// Copies lists a stack's copies at the backup destination, from every host that uses it.
func (m *Manager) Copies(ctx context.Context, stack string) ([]backup.Copy, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if m.store == nil {
		return nil, errNoBackups
	}
	return m.store.List(ctx, stack)
}

func (m *Manager) copiesDir(stack string) string { return filepath.Join(m.DataDir, "copies", stack) }

// Fetch downloads one copy of a stack to the host and returns its ID, which a Restore takes like
// that of any deploy in the history. One fetched copy is kept per stack.
func (m *Manager) Fetch(ctx context.Context, stack, key string) (string, error) {
	copies, err := m.Copies(ctx, stack)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(copies, func(c backup.Copy) bool { return c.Key == key })
	if i < 0 {
		return "", fmt.Errorf("stack %s has no copy %s", stack, key)
	}
	cp := copies[i]
	if !FileName(cp.ID) {
		return "", fmt.Errorf("copy %s has an ID Warpdock does not use: %q", key, cp.ID)
	}
	if need, have := cp.Bytes, free(m.DataDir); need > have {
		return "", fmt.Errorf("the copy needs %d bytes and %d are free", need, have)
	}
	base := m.copiesDir(stack)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	old, _ := os.ReadDir(base)
	for _, e := range old {
		os.RemoveAll(filepath.Join(base, e.Name()))
	}
	dest := filepath.Join(base, cp.ID)
	if err := m.store.Fetch(ctx, stack, key, dest); err != nil {
		return "", err
	}
	mf, err := readManifest(dest)
	if err == nil && (mf.Stack != stack || mf.ID != cp.ID) {
		err = fmt.Errorf("it says it is %s of %s", mf.ID, mf.Stack)
	}
	if err == nil {
		for i := range mf.Mounts {
			if err = readable(archive(dest, i)); err != nil {
				break
			}
		}
	}
	if err != nil {
		os.RemoveAll(dest)
		return "", fmt.Errorf("copy %s cannot be restored: %w", key, err)
	}
	m.changeBackups(stack, func(b *backupState) { b.Fetched, b.FetchErr = &cp, "" })
	return cp.ID, nil
}

// snapshotOf is the directory holding snapshot id of a stack: in its history, or among the copies
// fetched from the backup destination.
func (m *Manager) snapshotOf(stack, id string, data bool) string {
	dir := filepath.Join(m.DataDir, "snapshots", stack, id)
	_, err := readManifest(dir)
	if err == nil && data {
		_, err = os.Stat(filepath.Join(dir, "data"))
	}
	if err != nil {
		fetched := filepath.Join(m.copiesDir(stack), id)
		if _, ferr := readManifest(fetched); ferr == nil {
			return fetched
		}
	}
	return dir
}

// BackupStatus is what the panel shows of a stack's backups.
type BackupStatus struct {
	Configured    bool         `json:"configured"`
	Destination   string       `json:"destination,omitempty"` // s3 or folder; empty: snapshots stay on the host
	LockDays      int          `json:"lockDays,omitempty"`
	Every         string       `json:"every,omitempty"` // empty: backup.yaml skips this stack
	Window        string       `json:"window,omitempty"`
	Health        string       `json:"health"`            // off, fresh, stale or failing
	Running       string       `json:"running,omitempty"` // backup, fetch or drill
	LastBackup    *time.Time   `json:"lastBackup,omitempty"`
	LastCopy      *time.Time   `json:"lastCopy,omitempty"`
	Pending       int          `json:"pending,omitempty"` // snapshots waiting to be uploaded
	OutageSeconds float64      `json:"outageSeconds,omitempty"`
	Error         string       `json:"error,omitempty"`
	CopyError     string       `json:"copyError,omitempty"`
	Fetched       *backup.Copy `json:"fetched,omitempty"`
	FetchError    string       `json:"fetchError,omitempty"`
	Drill         *DrillResult `json:"drill,omitempty"`
}

func (m *Manager) BackupStatus(stack string) (*BackupStatus, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if m.Backups == nil {
		return &BackupStatus{Health: "off"}, nil
	}
	st := m.readBackups(stack)
	out := &BackupStatus{Configured: true, Health: m.backupHealth(stack, st, time.Now()), Running: m.jobOf(stack),
		Pending: len(m.staged(stack)), OutageSeconds: st.Outage, Error: st.Error, CopyError: st.CopyError,
		FetchError: st.FetchErr, Drill: st.Drill}
	switch {
	case m.Backups.S3 != nil:
		out.Destination, out.LockDays = "s3", int(m.Backups.Lock/(24*time.Hour))
	case m.Backups.Folder != "":
		out.Destination = "folder"
	}
	if every := m.Backups.Every(stack); every > 0 {
		out.Every, out.Window = every.String(), m.Backups.Window
	}
	if !st.OK.IsZero() {
		out.LastBackup = &st.OK
	}
	if !st.LastCopy.IsZero() {
		out.LastCopy = &st.LastCopy
	}
	if st.Fetched != nil {
		if _, err := os.Stat(filepath.Join(m.copiesDir(stack), st.Fetched.ID)); err == nil {
			out.Fetched = st.Fetched
		}
	}
	return out, nil
}

func (m *Manager) backupHealth(stack string, st backupState, now time.Time) string {
	every := m.Backups.Every(stack)
	last := st.OK
	if m.store != nil {
		last = st.LastCopy
	}
	switch {
	case every == 0:
		return "off"
	case st.Error != "" || st.CopyError != "":
		return "failing"
	case last.IsZero() || now.Sub(last) > 2*every:
		return "stale"
	}
	return "fresh"
}

// Background jobs: at most one of backup, fetch or drill per stack.
func (m *Manager) startJob(stack, kind string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobs == nil {
		m.jobs = map[string]string{}
	}
	if m.jobs[stack] != "" {
		return false
	}
	m.jobs[stack] = kind
	return true
}

func (m *Manager) endJob(stack string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.jobs, stack)
}

func (m *Manager) jobOf(stack string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[stack]
}

func (m *Manager) background(stack, kind string, run func(ctx context.Context)) error {
	if m.Backups == nil {
		return errNoBackups
	}
	if err := m.changeable(stack); err != nil && kind != "fetch" {
		return err
	}
	if !m.startJob(stack, kind) {
		return fmt.Errorf("a %s of %s is already running", m.jobOf(stack), stack)
	}
	go func() {
		defer m.endJob(stack)
		run(context.Background()) // outlives the call that asked for it
	}()
	return nil
}

// StartBackup backs a stack up now, in the background; BackupStatus says how it went.
func (m *Manager) StartBackup(stack, by string) (*BackupStatus, error) {
	err := m.background(stack, "backup", func(ctx context.Context) {
		if m.backupOnce(ctx, stack, by, time.Now()) {
			m.uploadPending(ctx, stack)
		}
	})
	if err != nil {
		return nil, err
	}
	return m.BackupStatus(stack)
}

// StartFetch downloads a copy in the background; BackupStatus names it once it can be restored.
func (m *Manager) StartFetch(stack, key string) (*BackupStatus, error) {
	if m.store == nil {
		return nil, errNoBackups
	}
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	err := m.background(stack, "fetch", func(ctx context.Context) {
		if _, err := m.Fetch(ctx, stack, key); err != nil {
			m.changeBackups(stack, func(b *backupState) { b.FetchErr = err.Error() })
		}
	})
	if err != nil {
		return nil, err
	}
	return m.BackupStatus(stack)
}

// backupOnce takes one backup and records how it went. It reports whether one was taken.
func (m *Manager) backupOnce(ctx context.Context, stack, by string, now time.Time) bool {
	_, err := m.BackupNow(ctx, stack, by)
	if errors.Is(err, errBusy) && by == "" {
		return false // a deploy is running: the next round tries again
	}
	m.changeBackups(stack, func(b *backupState) {
		b.Tried = now.UTC()
		if err != nil {
			b.Error = err.Error()
		}
	})
	if err != nil {
		m.notify("backup.failed", stack, "", "The backup of %s failed: %s", stack, err)
		return false
	}
	return true
}

// RunBackups takes the backups that are due, uploads them, and keeps the repository maintained,
// until ctx ends.
func (m *Manager) RunBackups(ctx context.Context, every time.Duration) {
	if m.Backups == nil {
		return
	}
	m.recoverDrills(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	var maintained time.Time
	for {
		m.backupRound(ctx, time.Now())
		if m.store != nil && time.Since(maintained) > 6*time.Hour {
			if err := m.store.Maintain(ctx); err != nil {
				m.log().Error("maintaining the backup repository", "error", err)
			} else {
				maintained = time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// backupDue reports whether a stack last tried at tried is due now. Daily and rarer backups wait
// for the window; more frequent ones run round the clock.
func backupDue(tried time.Time, every time.Duration, window string, now time.Time) bool {
	if every < 24*time.Hour {
		return now.Sub(tried) >= every
	}
	return inWindow(window, now) && now.Sub(tried) >= every-12*time.Hour
}

func (m *Manager) backupRound(ctx context.Context, now time.Time) {
	entries, _ := os.ReadDir(m.StacksDir)
	drilled := false
	for _, e := range entries {
		stack := e.Name()
		if !e.IsDir() || !m.managed(stack) || stack == m.Self || ctx.Err() != nil {
			continue
		}
		every := m.Backups.Every(stack)
		if every == 0 {
			continue
		}
		st := m.readBackups(stack)
		if st.Since.IsZero() {
			m.changeBackups(stack, func(b *backupState) { b.Since = now.UTC() })
			st.Since = now.UTC()
		}
		if backupDue(st.Tried, every, m.Backups.Window, now) && m.startJob(stack, "backup") {
			m.backupOnce(ctx, stack, "", now)
			m.endJob(stack)
		}
		m.uploadPending(ctx, stack) // records and reports its own failures

		st = m.readBackups(stack)
		last := st.OK
		if m.store != nil {
			last = st.LastCopy
		}
		if last.IsZero() {
			last = st.Since
		}
		if now.Sub(last) > 2*every && now.Sub(st.Told) > 24*time.Hour {
			m.notify("backup.stale", stack, "", "%s has had no successful backup since %s", stack, last.UTC().Format("2 Jan 15:04 UTC"))
			m.changeBackups(stack, func(b *backupState) { b.Told = now.UTC() })
		}
		// One drill per round: each needs the copy's size again in disk and runs real containers.
		if d := m.Backups.DrillEvery; d > 0 && !drilled && !st.OK.IsZero() && (st.Drill == nil || now.Sub(st.Drill.At) >= d) && m.startJob(stack, "drill") {
			m.Drill(ctx, stack)
			m.endJob(stack)
			drilled = true
		}
	}
}

// BackupsAsOf makes Copies and Fetch read the backup bucket as it was at t.
func (m *Manager) BackupsAsOf(t time.Time) {
	if m.store != nil {
		m.store = m.store.AsOf(t)
	}
}

// HasData reports whether snapshot id of a stack holds data a Restore could put back.
func (m *Manager) HasData(stack, id string) bool {
	mf, err := readManifest(m.snapshotOf(stack, id, true))
	return err == nil && mf.Data && len(mf.Mounts) > 0
}
