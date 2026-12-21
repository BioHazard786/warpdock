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
	"maps"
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

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

// A deploy runs plan → snapshot → apply → health gate, and rolls back on any failure. Each
// step is written to a journal on the host first, so a deploy the agent never finished is
// rolled back (or, before anything changed, resumed) by Recover when it starts again.
const (
	phaseSnapshot = "snapshot"
	phaseApply    = "apply"
	phaseGate     = "gate"
	phaseRollback = "rollback"
)

var (
	ErrPlanChanged = errors.New("the stack changed since it was planned; plan again")
	errCrash       = errors.New("simulated crash") // tests only
)

type Manager struct {
	volumes   volumeSizes
	Guard     *guard.Guard
	StacksDir string        // one directory per stack
	DataDir   string        // journals and snapshots
	Self      string        // the stack Warpdock itself runs in; never changed
	Window    time.Duration // health gate after a deploy; default 60s
	Log       *slog.Logger
	Notify    func(proto.Event) // events people should hear about; may be nil

	crashAt string // tests: stop right after this phase is journaled

	mu   sync.Mutex
	busy map[string]bool
	live map[string]string // stack → the deploy running now
	umu  sync.Mutex        // update state files
	gmu  sync.Mutex        // Git state files

	allowFileURLs bool // tests: Git repositories on disk

	Backups *backup.Config    // nil: no backup.yaml, so no backups
	store   *backup.Store     // nil: no destination off the host
	bmu     sync.Mutex        // backup state files
	upmu    sync.Mutex        // one upload at a time
	jobs    map[string]string // stack → the backup, fetch or drill running for it
}

type Plan struct {
	Stack      string       `json:"stack"`
	Restore    *Restore     `json:"restore,omitempty"`
	Hash       string       `json:"hash"` // Deploy refuses if this no longer matches
	Changes    []Change     `json:"changes"`
	Recreate   []string     `json:"recreate"` // services that get new containers
	Remove     []string     `json:"remove"`   // services whose containers go away
	Violations []Violation  `json:"violations"`
	Drift      bool         `json:"drift"` // planning the files on disk: Docker no longer matches them
	Snapshot   SnapshotPlan `json:"snapshot"`
}

type SnapshotPlan struct {
	Mounts    []Mount   `json:"mounts"`
	Stop      []string  `json:"stop"` // services stopped while the snapshot is taken
	Bytes     int64     `json:"bytes"`
	FreeBytes int64     `json:"freeBytes"`
	Skipped   []Skipped `json:"skipped"` // folders these services write that stay as they are
}

type DeployOptions struct {
	SkipSnapshot bool     // no data snapshot: a rollback restores files and images only
	By           string   // who asked, as the panel names them; shown in the history
	Restore      *Restore // undo a deploy instead of deploying proposed files
	// Update is an auto-update: service → the digest pulled for it, held if the deploy rolls back.
	Update map[string]string
	// Proposal deploys a proposal waiting on the host, as it is: no files of its own, no restore.
	Proposal string
}

// Restore takes a stack back to how it was before one of its deploys: its files, the images it
// ran then and, with Data, its volumes and directories. It is a deploy like any other: snapshot,
// health gate and rollback included, so it can itself be undone.
type Restore struct {
	ID   string `json:"id"`
	Data bool   `json:"data"` // replaces what the data holds now; that goes into the new snapshot
}

type Result struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"` // deployed or rolled-back
	Reason  string `json:"reason,omitempty"`
	// SafeReason is Reason with the stack's secrets hidden; RedactDeploy answers with it.
	SafeReason string `json:"-"`
}

type journal struct {
	ID     string `json:"id"`
	Stack  string `json:"stack"`
	Dir    string `json:"dir,omitempty"` // the stack's directory then; a copy may be restored under another
	Phase  string `json:"phase"`
	Reason string `json:"reason,omitempty"`
	// SafeReason is Reason with the stack's secrets hidden, for API keys.
	SafeReason string            `json:"safeReason,omitempty"`
	Started    time.Time         `json:"started"`
	Files      map[string]bool   `json:"files"`   // file → existed before (old copy in the snapshot)
	Images     map[string]string `json:"images"`  // service → image ID it ran before
	Digests    map[string]string `json:"digests"` // service → repo@sha256 of that image, to pull it again
	Mounts     []Mount           `json:"mounts"`
	Stop       []string          `json:"stop"`
	Data       bool              `json:"data"` // the data snapshot is complete
	Gate       []string          `json:"gate"`
	Kept       []string          `json:"kept"` // the stack's other files, copied for the history only

	Trigger string            `json:"trigger"`          // deploy, restore, update, git, hook or api
	Undid   string            `json:"undid,omitempty"`  // a restore: the deploy it undid
	Pulled  map[string]string `json:"pulled,omitempty"` // an update: service → digest

	Proposal string `json:"proposal,omitempty"` // the proposal it deployed
	Commit   string `json:"commit,omitempty"`   // a Git deploy: the commit and its first line
	Message  string `json:"message,omitempty"`

	prog    *progress // the deploy's log; nil once the agent restarted
	By      string    `json:"by,omitempty"`
	Changes []Change  `json:"changes"`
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
	orig       types.Services // a restore: the services before their images were pinned
	offline    bool           // planning for an API key: ask no registry about an image
}

// offline answers Compose's "does this image exist?" without asking the registry: a key's files
// could name an image after a secret.
type offline struct{ client.APIClient }

func (offline) DistributionInspect(context.Context, string, client.DistributionInspectOptions) (client.DistributionInspectResult, error) {
	return client.DistributionInspectResult{}, nil
}

func (m *Manager) open(ctx context.Context, stack string, proposed map[string][]byte) (*state, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	if isDrill(stack) {
		return nil, fmt.Errorf("names starting with %s are Warpdock's restore drills", drillPrefix)
	}
	if err := os.MkdirAll(filepath.Join(m.StacksDir, stack), 0o755); err != nil {
		return nil, err
	}
	c, err := m.Guard.Client(stack)
	if err != nil {
		return nil, err
	}
	st := &state{c: c}
	if st.svc, st.cli, err = newCompose(c, nil); err != nil {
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
	if err == nil && proposed != nil {
		dir := filepath.Join(m.StacksDir, stack)
		data := bindDirs(st.cur, dir)
		maps.Copy(data, bindDirs(st.next, dir))
		for name := range proposed {
			if d, ok := inData(name, data); ok {
				err = fmt.Errorf("%s is inside %s, which a container writes to: that's its data, not the stack's files", name, d)
				break
			}
		}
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
// With no files it plans the files on disk, which reports drift. Files Git owns are refused.
func (m *Manager) Plan(ctx context.Context, stack string, proposed map[string][]byte) (*Plan, error) {
	if err := m.gitOwned(stack, proposed); err != nil {
		return nil, err
	}
	return m.planFiles(ctx, stack, proposed, false)
}

func (m *Manager) planFiles(ctx context.Context, stack string, proposed map[string][]byte, offline bool) (*Plan, error) {
	st, err := m.open(ctx, stack, proposed)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	st.offline = offline
	return m.plan(ctx, stack, st, proposed == nil, nil)
}

// PlanRestore shows what restoring the stack to before one of its deploys would do.
func (m *Manager) PlanRestore(ctx context.Context, stack string, r Restore) (*Plan, error) {
	rs, err := m.restoring(stack, &r)
	if err != nil {
		return nil, err
	}
	st, err := m.open(ctx, stack, rs.files)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	return m.plan(ctx, stack, st, false, rs)
}

// restore is a Restore with what the history holds for it.
type restore struct {
	Restore
	mf    *manifest
	dir   string            // the snapshot of the deploy being undone
	files map[string][]byte // its files; nil for those that deploy created
}

func (m *Manager) restoring(stack string, r *Restore) (*restore, error) {
	if r == nil {
		return nil, nil
	}
	if !policy.StackName.MatchString(stack) || !FileName(r.ID) {
		return nil, fmt.Errorf("no deploy %q of stack %q", r.ID, stack)
	}
	dir := m.snapshotOf(stack, r.ID, r.Data)
	mf, err := readManifest(dir)
	if err != nil || mf.Stack != stack {
		return nil, fmt.Errorf("deploy %s of %s is not in the history", r.ID, stack)
	}
	if here := filepath.Join(m.StacksDir, stack); mf.Dir != "" && mf.Dir != here {
		for i, mt := range mf.Mounts {
			if rel, err := filepath.Rel(mf.Dir, mt.Name); mt.Kind == "bind" && err == nil && filepath.IsLocal(rel) {
				mf.Mounts[i].Name = filepath.Join(here, rel)
			}
		}
	}
	if mf.Outcome != "deployed" && mf.Outcome != outcomeBackedUp {
		return nil, fmt.Errorf("deploy %s changed nothing (%s), so there is nothing to undo", r.ID, mf.Outcome)
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); r.Data && (err != nil || !mf.Data || len(mf.Mounts) == 0) {
		return nil, fmt.Errorf("the data from before deploy %s is no longer kept; restore without data", r.ID)
	}
	rs := &restore{Restore: *r, mf: mf, dir: dir, files: map[string][]byte{}}
	err = fs.WalkDir(os.DirFS(filepath.Join(dir, "files")), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(filepath.Join(dir, "files", filepath.FromSlash(name)))
		rs.files[name] = b
		return err
	})
	if err != nil {
		return nil, err
	}
	for name, existed := range mf.Files {
		if !existed {
			rs.files[name] = nil
		}
	}
	// With the files from before it the stack has no compose file: that deploy created the stack.
	if !slices.ContainsFunc(composeFiles, func(name string) bool {
		if b, ok := rs.files[name]; ok {
			return b != nil
		}
		_, err := os.Stat(filepath.Join(m.StacksDir, stack, name))
		return err == nil
	}) {
		return nil, fmt.Errorf("%w: there is no earlier version of %s to go back to; take it down instead", errFirstDeploy, stack)
	}
	return rs, nil
}

func (m *Manager) plan(ctx context.Context, stack string, st *state, drift bool, rs *restore) (*Plan, error) {
	if st.next == nil {
		return nil, fmt.Errorf("stack %s: %w", stack, errNoCompose)
	}
	if rs != nil {
		st.orig = maps.Clone(st.next.Services)
		if err := pin(ctx, st.c, st.next, rs.mf.Images, rs.mf.Digests, false); err != nil {
			return nil, err
		}
	}
	var docker client.APIClient = st.c
	if st.offline {
		docker = offline{st.c}
	}
	pc, err := newPlanClient(docker, st.cli, m.Guard.Check(stack))
	if err != nil {
		return nil, err
	}
	dry, err := newDryCompose(pc)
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

	// The image each tag names on the host now. A tag that moved (a pull) is an update.
	ids := map[string]string{}
	for name, s := range st.next.Services {
		if img, err := st.c.ImageInspect(ctx, s.Image); err == nil {
			ids[name] = img.ID
		} else if cerrdefs.IsNotFound(err) && s.PullPolicy == types.PullPolicyNever {
			// Compose's dry run would let this pass.
			return nil, fmt.Errorf("planning %s: service %s needs image %s, which is not on this host, and its pull_policy is never", stack, name, s.Image)
		}
	}
	updated := map[string]bool{}
	for _, c := range st.containers {
		name := c.Labels[api.ServiceLabel]
		if st.cur == nil || updated[name] || c.Labels[api.OneoffLabel] == "True" || ids[name] == "" || ids[name] == c.ImageID ||
			st.cur.Services[name].Image != st.next.Services[name].Image {
			continue
		}
		updated[name] = true
		p.Changes = addDetail(p.Changes, name, fmt.Sprintf("image %s: new version %s → %s", st.next.Services[name].Image, shortID(c.ImageID), shortID(ids[name])))
	}
	p.Drift = drift && (len(p.Remove) > 0 || slices.ContainsFunc(p.Recreate, func(s string) bool { return !updated[s] }))
	if rs != nil {
		p.Restore = &rs.Restore
		if rs.Data { // every container is recreated around the data put back
			p.Recreate = slices.Sorted(maps.Keys(st.next.Services))
		}
	}
	if p.Snapshot.Mounts, p.Snapshot.Stop, p.Snapshot.Skipped, err = m.dataMounts(ctx, stack, st.containers, append(slices.Clone(p.Recreate), p.Remove...)); err != nil {
		return nil, err
	}
	if rs != nil && rs.Data { // what gets replaced must be in the new snapshot first
		for _, old := range rs.mf.Mounts {
			if len(st.containers) == 0 && absent(ctx, st.c, old) {
				continue // a stack restored onto a host it never ran on: nothing is replaced
			}
			if !slices.ContainsFunc(p.Snapshot.Mounts, func(mt Mount) bool { return mt.Kind == old.Kind && mt.Name == old.Name }) {
				why := "is not mounted by the stack now"
				if i := slices.IndexFunc(p.Snapshot.Skipped, func(s Skipped) bool { return s.Path == old.Name }); i >= 0 {
					why = "is left out of snapshots now (" + p.Snapshot.Skipped[i].Reason + ")"
				}
				return nil, fmt.Errorf("%s %s %s, so it cannot be snapshotted before it is replaced; restore without data", old.Kind, old.Name, why)
			}
		}
	}
	p.Snapshot.Bytes, p.Snapshot.FreeBytes = m.size(ctx, st.c, p.Snapshot.Mounts), free(m.DataDir)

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
	for _, name := range slices.Sorted(maps.Keys(ids)) { // a tag that moves after planning changes the plan
		fmt.Fprintf(h, "image %s %s\n", name, ids[name])
	}
	if rs != nil {
		fmt.Fprintf(h, "restore %s %t\n", rs.ID, rs.Data)
	}
	p.Hash = hex.EncodeToString(h.Sum(nil))
	// Empty lists, not null, for the web app.
	p.Changes, p.Recreate, p.Remove, p.Violations = orEmpty(p.Changes), orEmpty(p.Recreate), orEmpty(p.Remove), orEmpty(p.Violations)
	p.Snapshot.Mounts, p.Snapshot.Stop, p.Snapshot.Skipped = orEmpty(p.Snapshot.Mounts), orEmpty(p.Snapshot.Stop), orEmpty(p.Snapshot.Skipped)
	return p, nil
}

// absent reports that the volume or folder a mount names does not exist here, or is an empty folder.
func absent(ctx context.Context, c *client.Client, mt Mount) bool {
	if mt.Kind == "volume" {
		_, err := c.VolumeInspect(ctx, mt.Name, client.VolumeInspectOptions{})
		return cerrdefs.IsNotFound(err)
	}
	entries, err := os.ReadDir(mt.Name)
	return errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0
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
	rs, err := m.restoring(stack, opts.Restore)
	if err != nil {
		return nil, err
	}
	trigger := "deploy"
	if opts.Update != nil {
		trigger = "update"
	}
	var prop *Proposal
	if opts.Proposal != "" {
		if proposed != nil || rs != nil {
			return nil, errors.New("a proposal is deployed as it is, without other files or an undo")
		}
		if proposed, prop, err = m.proposed(stack, opts.Proposal); err != nil {
			return nil, err
		}
		trigger, opts.Update = prop.Source, prop.Pulled
	}
	if (trigger == "deploy" || trigger == "api") && proposed != nil {
		if err := m.gitOwned(stack, proposed); err != nil {
			return nil, err
		}
	}
	if rs != nil {
		if proposed != nil {
			return nil, errors.New("a restore takes its files from the history, not from the request")
		}
		if rs.Data && opts.SkipSnapshot {
			return nil, errors.New("restoring data replaces what the stack holds now, so it needs a snapshot of that first")
		}
		proposed, trigger = rs.files, "restore"
	}
	st, err := m.open(ctx, stack, proposed)
	if err != nil {
		return nil, err
	}
	defer st.c.Close()
	p, err := m.plan(ctx, stack, st, false, rs)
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
	j := &journal{ID: time.Now().UTC().Format("20060102T150405.000000"), Stack: stack, Dir: filepath.Join(m.StacksDir, stack), Phase: phaseSnapshot, Started: time.Now(),
		Files: map[string]bool{}, Images: map[string]string{}, Digests: map[string]string{}, Gate: p.Recreate, Trigger: trigger, By: opts.By, Changes: p.Changes, Pulled: opts.Update}
	if rs != nil {
		j.Undid = rs.ID
	}
	if prop != nil {
		j.Proposal, j.Commit, j.Message = prop.ID, prop.Commit, prop.Message
	}
	dir := m.snapshotDir(j)
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	j.prog = openProgress(dir)
	defer j.prog.Close()
	m.setLive(stack, j.ID)
	defer m.setLive(stack, "")
	journaled := false
	defer func() {
		if !journaled { // refused before anything changed: it is not history
			os.RemoveAll(dir)
		}
	}()
	if st.svc, _, err = newCompose(st.c, j.prog); err != nil {
		return nil, err
	}
	if err := pullMissing(ctx, st, p.Recreate, j.prog); err != nil {
		return nil, fmt.Errorf("pulling images (nothing was changed): %w", err)
	}

	// From here on the host changes: finish (or roll back) even if the caller goes away.
	ctx = context.WithoutCancel(ctx)
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, stack))
	if err != nil {
		return nil, err
	}
	defer root.Close()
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
		if err := snapFile(dir, name, b); err != nil {
			return nil, err
		}
	}
	others, err := m.Files(stack)
	if err != nil {
		return nil, err
	}
	for name, b := range others {
		if _, ok := proposed[name]; ok {
			continue
		}
		if err := snapFile(dir, name, []byte(b)); err != nil {
			return nil, err
		}
		j.Kept = append(j.Kept, name)
	}
	slices.Sort(j.Kept)
	old := map[string]bool{}
	for _, c := range st.containers {
		old[c.ID] = true
		if c.Labels[api.OneoffLabel] != "True" {
			j.Images[c.Labels[api.ServiceLabel]] = c.ImageID
			if img, err := st.c.ImageInspect(ctx, c.ImageID); err == nil && len(img.RepoDigests) > 0 {
				j.Digests[c.Labels[api.ServiceLabel]] = img.RepoDigests[0]
			}
		}
	}
	if !opts.SkipSnapshot {
		j.Mounts, j.Stop = p.Snapshot.Mounts, p.Snapshot.Stop
	}
	if err := m.step(j, phaseSnapshot); err != nil {
		return nil, err
	}
	journaled = true

	if len(j.Mounts) > 0 {
		j.prog.Printf("Stopping %s for the snapshot", strings.Join(j.Stop, ", "))
		if err := stopServices(ctx, st.c, st.containers, j.Stop); err != nil {
			return m.rollback(ctx, j, "stopping for the snapshot: "+err.Error())
		}
		if err := copyOut(ctx, st.c, j.Mounts, filepath.Join(dir, "data"), j.prog); err != nil {
			os.RemoveAll(filepath.Join(dir, "data")) // useless, and it may be what filled the disk
			return m.rollback(ctx, j, "snapshot: "+err.Error())
		}
		j.Data = true
	}
	if err := m.step(j, phaseApply); err != nil {
		j.Data = false // nothing changed yet: just start the stack again
		return m.abort(ctx, j, err)
	}
	for name, orig := range st.orig { // a restore: the stack's own tags back on the images it ran then
		if s := st.next.Services[name]; s.Image != orig.Image && retag(ctx, st.c, rs.mf.Images[name], orig.Image) {
			st.next.Services[name] = orig
		}
	}
	for _, name := range slices.Sorted(maps.Keys(proposed)) {
		if proposed[name] == nil {
			j.prog.Printf("Removing %s", name)
		} else {
			j.prog.Printf("Writing %s", name)
		}
		if err := writeFile(root, name, proposed[name]); err != nil {
			return m.rollback(ctx, j, "writing "+name+": "+err.Error())
		}
	}
	if rs != nil && rs.Data {
		j.prog.Printf("Putting back the data from before deploy %s", rs.ID)
		err = m.restoreData(ctx, st.c, st.svc, root, st.next, rs.mf.Mounts, rs.dir, j)
	} else {
		err = st.svc.Up(ctx, st.next, upOptions(st.next))
	}
	if err != nil {
		return m.rollback(ctx, j, "deploy failed: "+err.Error())
	}
	if err := m.step(j, phaseGate); err != nil {
		return m.abort(ctx, j, err)
	}
	if err := m.gate(ctx, st.c, stack, j.Gate, old, j.prog); err != nil {
		return m.rollback(ctx, j, err.Error())
	}
	j.prog.Printf("Deployed.")
	m.finish(j, "deployed")
	return &Result{ID: j.ID, Outcome: "deployed"}, nil
}

// pullMissing downloads images the host lacks while the old version still runs, so the downtime
// of the snapshot has no download in it and a failed pull changes nothing.
func pullMissing(ctx context.Context, st *state, services []string, prog *progress) error {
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
	prog.Printf("Pulling the images of %s, while the stack keeps running", strings.Join(missing, ", "))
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

// snapFile keeps a copy of one of the stack's files in a deploy's snapshot.
func snapFile(dir, name string, b []byte) error {
	p := filepath.Join(dir, "files", filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return writeSync(p, b)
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

// writeFile writes a stack's file; nil deletes it.
func writeFile(root *os.Root, name string, b []byte) error {
	if b == nil {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if d := filepath.Dir(name); d != "." {
		if err := root.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	mode := os.FileMode(0o644)
	if strings.HasSuffix(name, ".env") {
		mode = 0o600 // secrets; an existing file keeps its own mode
	}
	return root.WriteFile(name, b, mode)
}

// gate watches the new containers (those not in old) for the window: any unhealthy, restarting or
// failed one fails the deploy. Containers with a healthcheck must turn healthy, and get their
// start_period on top of the window; the rest must keep running.
func (m *Manager) gate(ctx context.Context, c *client.Client, stack string, services []string, old map[string]bool, prog *progress) error {
	window := m.Window
	if window == 0 {
		window = 60 * time.Second
	}
	if len(services) > 0 {
		prog.Printf("Health gate: watching %s for %s", strings.Join(services, ", "), window)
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
			prog.Printf("Every new container is healthy")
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
	// While the failed version's files are still here to say what its secrets were.
	j.Reason, j.SafeReason = reason, m.safeReason(j.Stack, reason)
	if err := m.step(j, phaseRollback); errors.Is(err, errCrash) {
		return nil, err
	} else if err != nil { // the previous phase is still journaled, and recovers the same way
		m.log().Error("journaling a rollback", "stack", j.Stack, "error", err)
	}
	m.log().Warn("rolling back", "stack", j.Stack, "deploy", j.ID, "reason", reason)
	if j.prog == nil { // recovering after a restart
		j.prog = openProgress(m.snapshotDir(j))
		defer j.prog.Close()
	}
	j.prog.Errorf("Rolling back: %s", reason)
	if err := m.undo(ctx, j); err != nil {
		j.prog.Errorf("The rollback failed, Warpdock retries when it starts: %s", err)
		m.notify("deploy.stuck", j.Stack, j.ID, "Rolling back %s failed after %q; Warpdock retries when it starts: %s", j.Stack, reason, err)
		return nil, fmt.Errorf("rolling back %s after %q: %w (Warpdock retries when it starts)", j.Stack, reason, err)
	}
	j.prog.Printf("Rolled back: the previous version is running again.")
	m.finish(j, "rolled-back")
	return &Result{ID: j.ID, Outcome: "rolled-back", Reason: reason, SafeReason: j.SafeReason}, nil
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
	svc, _, err := newCompose(c, j.prog)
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
	if err := pin(ctx, c, prev, j.Images, j.Digests, true); err != nil {
		return err
	}
	if !j.Data {
		return svc.Up(ctx, prev, upOptions(prev))
	}
	return m.restoreData(ctx, c, svc, root, prev, j.Mounts, dir, j)
}

// pin makes each service run the image it ran then (images: service → image ID) rather than
// whatever its tag names now. With retag, the tag is pointed back at that image where the guard
// allows it (only this stack uses it), so containers keep their image name; otherwise they run it
// by ID. One no longer on the host is pulled again by its digest.
func pin(ctx context.Context, c *client.Client, p *types.Project, images, digests map[string]string, retagOK bool) error {
	for name, id := range images {
		s, ok := p.Services[name]
		if !ok || id == "" {
			continue
		}
		if img, err := c.ImageInspect(ctx, s.Image); err == nil && img.ID == id {
			continue
		}
		if _, err := c.ImageInspect(ctx, id); err == nil {
			if retagOK && retag(ctx, c, id, s.Image) {
				continue
			}
			s.Image, s.PullPolicy = id, types.PullPolicyNever
		} else if d := digests[name]; d != "" {
			s.Image, s.PullPolicy = d, types.PullPolicyMissing
		} else {
			return fmt.Errorf("the image %s ran then (%s) is no longer on this host", name, shortID(id))
		}
		p.Services[name] = s
	}
	return nil
}

func shortID(id string) string {
	s := strings.TrimPrefix(id, "sha256:")
	return s[:min(12, len(s))]
}

// addDetail adds a line to a service's change, keeping changes in service order.
func addDetail(cs []Change, service, d string) []Change {
	for i := range cs {
		if cs[i].Service == service {
			cs[i].Details = append(cs[i].Details, d)
			return cs
		}
	}
	cs = append(cs, Change{Service: service, Kind: "changed", Details: []string{d}})
	slices.SortFunc(cs, func(a, b Change) int { return strings.Compare(a.Service, b.Service) })
	return cs
}

// restoreData puts the archives of a snapshot in dir back into the mounts they were taken from,
// and starts p around them: down, volumes emptied and directories replaced, create, copy in, start.
// A directory it replaces is set aside with j's snapshot, which holds a copy of it.
func (m *Manager) restoreData(ctx context.Context, c *client.Client, svc api.Compose, root *os.Root, p *types.Project, mounts []Mount, dir string, j *journal) error {
	if err := svc.Down(ctx, p.Name, api.DownOptions{Project: p, RemoveOrphans: true}); err != nil {
		return err
	}
	restored := map[int]bool{}
	for i, mt := range mounts {
		switch mt.Kind {
		case "volume":
			// One that is gone, or never was here: the guard refuses to remove it, and Create makes it.
			if absent(ctx, c, mt) {
				continue
			}
			if _, err := c.VolumeRemove(ctx, mt.Name, client.VolumeRemoveOptions{Force: true}); err != nil {
				return err
			}
		case "bind":
			rel, err := filepath.Rel(root.Name(), mt.Name)
			if err != nil || !filepath.IsLocal(rel) { // a folder outside the stack directory
				if restored[i], err = m.emptyOutside(ctx, p.Name, mt.Name, archive(dir, i), j); err != nil {
					return fmt.Errorf("restoring %s: %w", mt.Name, err)
				}
				continue
			}
			if restored[i], err = restoreFile(root, rel, archive(dir, i)); err != nil {
				return fmt.Errorf("restoring %s: %w", mt.Name, err)
			}
			if restored[i] {
				continue
			}
			// A rollback set the failed version's directory aside already. Renamed rather than deleted:
			// that needs no rights over what the containers wrote in it.
			if err := m.setAside(root, rel, "replaced", j); err != nil {
				return err
			}
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
		}
	}
	if err := svc.Create(ctx, p, upOptions(p).Create); err != nil {
		return err
	}
	if err := copyIn(ctx, c, p.Name, mounts, dir, restored); err != nil {
		return err
	}
	return svc.Start(ctx, p.Name, api.StartOptions{Project: p})
}

// emptyOutside makes way for the snapshot of a folder outside the stack directory. If the folder is
// no longer this stack's alone, it is left as it is (true: nothing is to be copied into it).
func (m *Manager) emptyOutside(ctx context.Context, stack, src, file string, j *journal) (bool, error) {
	o, err := m.outsideOf(ctx, stack)
	if err != nil {
		return false, err
	}
	if why := o.skip(src); why != "" {
		j.prog.Errorf("%s is left as it is: %s", src, why)
		return true, nil
	}
	if err := readable(file); err != nil {
		return false, fmt.Errorf("its snapshot cannot be read, so it is left as it is: %w", err)
	}
	return false, emptyDir(src)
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
		kind := mt.Kind
		if rel, err := filepath.Rel(root.Name(), mt.Name); kind == "bind" && (err != nil || !filepath.IsLocal(rel)) {
			kind = "volume" // cannot be renamed aside from here: kept as an archive, like a volume
		}
		switch kind {
		case "volume":
			file := filepath.Join(failed, strconv.Itoa(i)+".tar")
			if _, err := os.Stat(file); err == nil {
				continue // kept by an earlier attempt
			}
			if id := mounting(cs, mt); id != "" {
				if err := copyMount(ctx, c, id, mt.Destination, file); err != nil {
					m.log().Warn("could not keep the failed version's data", mt.Kind, mt.Name, "error", err)
				}
			}
		case "bind":
			rel, _ := filepath.Rel(root.Name(), mt.Name)
			if _, err := root.Lstat(filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+".failed-"+j.ID)); err == nil {
				continue // set aside by an earlier attempt
			}
			if err := m.setAside(root, rel, "failed", j); err != nil {
				return err
			}
		}
	}
	return nil
}

// asideList names the directories set aside for a failed version, so finish can prune them with its snapshot.
const asideList = "aside"

// setAside renames a stack directory to a hidden sibling, .<name>.<why>-<deploy>, and lists it in
// j's snapshot so it is pruned along with it. A missing directory is left alone.
func (m *Manager) setAside(root *os.Root, rel, why string, j *journal) error {
	if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	aside := filepath.Join(filepath.Dir(rel), "."+filepath.Base(rel)+"."+why+"-"+j.ID)
	for n := 2; ; n++ { // a repeated restore finds its earlier one in the way
		if _, err := root.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
			break
		}
		aside = filepath.Join(filepath.Dir(rel), fmt.Sprintf(".%s.%s-%s-%d", filepath.Base(rel), why, j.ID, n))
	}
	if err := root.Rename(rel, aside); err != nil {
		return err
	}
	failed := filepath.Join(m.snapshotDir(j), "failed")
	err := os.MkdirAll(failed, 0o700)
	if err == nil {
		err = appendAside(filepath.Join(failed, asideList), aside)
	}
	if err != nil {
		m.log().Warn("data set aside will not be pruned", "path", aside, "error", err)
	}
	return nil
}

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
	if j.Trigger == triggerBackup {
		return m.recoverBackup(ctx, &j)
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
	m.finish(j, "interrupted")
	return nil
}
