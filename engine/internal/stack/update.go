package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/distribution/reference"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/config"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// Updates: a newer image under the tag a service already uses. Pulling one changes nothing that
// runs; deploying it goes through the usual plan, snapshot, health gate and rollback. A stack can
// also update itself, inside a time window, with images the host has known long enough. An update
// that rolled back, or that someone undid, is held: auto-update never installs it again.

// Update is a newer version of one service's image.
type Update struct {
	Service string    `json:"service"`
	Image   string    `json:"image"`
	Current string    `json:"current"` // digest of what the tag names on this host
	Latest  string    `json:"latest"`  // digest the registry has for the tag now
	Since   time.Time `json:"since"`   // when this host first saw Latest
	Held    bool      `json:"held"`
}

// UpdatePolicy is how a stack updates itself. Set from the panel, kept on the host.
type UpdatePolicy struct {
	Auto   bool   `json:"auto"`
	Window string `json:"window"` // "03:00-05:00", UTC
	MinAge string `json:"minAge"` // how long the host must have known an image before installing it
}

// AutoRun is what the last auto-update did.
type AutoRun struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"` // nothing, skipped, deployed, rolled-back, failed
	Detail  string    `json:"detail,omitempty"`
	Deploy  string    `json:"deploy,omitempty"`
}

// Updates is a stack's update state, as the host keeps it.
type Updates struct {
	Policy  UpdatePolicy         `json:"policy"`
	Checked time.Time            `json:"checked"` // zero: never
	Error   string               `json:"error,omitempty"`
	Updates []Update             `json:"updates"`
	Last    *AutoRun             `json:"last,omitempty"`
	Held    []string             `json:"held"` // digests
	Seen    map[string]time.Time `json:"seen"` // digest → first seen
	LastDay string               `json:"lastDay,omitempty"`
}

var defaultPolicy = UpdatePolicy{Window: "03:00-05:00", MinAge: "24h"}

func (m *Manager) updatesPath(stack string) string {
	return filepath.Join(m.DataDir, "updates", stack+".json")
}

// readUpdates and writeUpdates are called with m.umu held.
func (m *Manager) readUpdates(stack string) (*Updates, error) {
	u := &Updates{Policy: defaultPolicy}
	b, err := os.ReadFile(m.updatesPath(stack))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	} else if err == nil {
		err = json.Unmarshal(b, u)
	}
	if u.Seen == nil {
		u.Seen = map[string]time.Time{}
	}
	u.Updates, u.Held = orEmpty(u.Updates), orEmpty(u.Held)
	for i := range u.Updates {
		u.Updates[i].Held = slices.Contains(u.Held, u.Updates[i].Latest)
	}
	return u, err
}

func (m *Manager) writeUpdates(stack string, u *Updates) error {
	if err := os.MkdirAll(filepath.Dir(m.updatesPath(stack)), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	tmp := m.updatesPath(stack) + ".tmp"
	if err := writeSync(tmp, b); err != nil {
		return err
	}
	return os.Rename(tmp, m.updatesPath(stack))
}

// changeUpdates applies fn to a stack's update state and saves it.
func (m *Manager) changeUpdates(stack string, fn func(*Updates)) (*Updates, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	m.umu.Lock()
	defer m.umu.Unlock()
	u, err := m.readUpdates(stack)
	if err != nil {
		return nil, err
	}
	fn(u)
	if err := m.writeUpdates(stack, u); err != nil {
		return nil, err
	}
	for i := range u.Updates {
		u.Updates[i].Held = slices.Contains(u.Held, u.Updates[i].Latest)
	}
	return u, nil
}

// waiting counts the newer images the last check found, leaving out held ones.
func (m *Manager) waiting(stack string) int {
	m.umu.Lock()
	defer m.umu.Unlock()
	u, err := m.readUpdates(stack)
	if err != nil {
		return 0
	}
	n := 0
	for _, up := range u.Updates {
		if !up.Held {
			n++
		}
	}
	return n
}

// UpdateState returns what the host last found, without asking any registry.
func (m *Manager) UpdateState(stack string) (*Updates, error) {
	return m.changeUpdates(stack, func(*Updates) {})
}

// SetUpdatePolicy checks and saves how a stack updates itself.
func (m *Manager) SetUpdatePolicy(stack string, p UpdatePolicy) (*Updates, error) {
	if _, _, err := parseWindow(p.Window); err != nil {
		return nil, err
	}
	if d, err := time.ParseDuration(p.MinAge); err != nil || d < 0 {
		return nil, fmt.Errorf("minimum age %q: use a duration such as 24h", p.MinAge)
	}
	if p.Auto {
		if err := m.changeable(stack); err != nil {
			return nil, err
		}
	}
	return m.changeUpdates(stack, func(u *Updates) { u.Policy = p })
}

// parseWindow reads "HH:MM-HH:MM" as minutes after midnight UTC; the end may be past midnight.
func parseWindow(w string) (from, to int, err error) {
	var h1, m1, h2, m2 int
	if _, err := fmt.Sscanf(w, "%d:%d-%d:%d", &h1, &m1, &h2, &m2); err != nil || h1 > 23 || h2 > 23 || m1 > 59 || m2 > 59 || h1 < 0 || h2 < 0 || m1 < 0 || m2 < 0 {
		return 0, 0, fmt.Errorf("window %q: use HH:MM-HH:MM, in UTC", w)
	}
	return h1*60 + m1, h2*60 + m2, nil
}

func inWindow(w string, t time.Time) bool {
	from, to, err := parseWindow(w)
	if err != nil {
		return false
	}
	t = t.UTC()
	now := t.Hour()*60 + t.Minute()
	if from <= to {
		return now >= from && now < to
	}
	return now >= from || now < to
}

// Check asks the registries whether the tags the stack's services use name newer images than
// the host has, and saves the answer. One lookup per image.
func (m *Manager) Check(ctx context.Context, stack string) (*Updates, error) {
	found, err := m.check(ctx, stack)
	now := time.Now().UTC()
	return m.changeUpdates(stack, func(u *Updates) {
		u.Checked, u.Error = now, ""
		if err != nil {
			u.Error = err.Error()
		}
		if found == nil { // the stack itself could not be read: keep what was known
			return
		}
		for i, up := range found {
			if _, ok := u.Seen[up.Latest]; !ok {
				u.Seen[up.Latest] = now
			}
			found[i].Since = u.Seen[up.Latest]
		}
		u.Updates = found
		// Forget digests nobody offers any more, so the file stays small. Not after a failed
		// lookup, which would restart the age of an image that is merely out of reach.
		for d := range u.Seen {
			if err != nil {
				break
			}
			if !slices.ContainsFunc(found, func(up Update) bool { return up.Latest == d }) && !slices.Contains(u.Held, d) {
				delete(u.Seen, d)
			}
		}
	})
}

func (m *Manager) check(ctx context.Context, stack string) ([]Update, error) {
	p, err := Load(ctx, m.StacksDir, stack)
	if err != nil {
		return nil, err
	}
	c, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	cfg := config.LoadDefaultConfigFile(io.Discard)
	out := []Update{}
	asked := map[string]string{} // image → latest digest, so a shared image is looked up once
	var failed []error           // one image out of reach must not hide the others' updates
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		ref, err := reference.ParseNormalizedNamed(s.Image)
		if s.Image == "" || err != nil || s.PullPolicy == types.PullPolicyNever {
			continue
		}
		if _, ok := ref.(reference.Digested); ok {
			continue // pinned by digest: nothing can be newer
		}
		img, err := c.ImageInspect(ctx, s.Image)
		if err != nil || len(img.RepoDigests) == 0 {
			continue // not pulled yet (a deploy pulls the newest anyway), or built here: no registry has it
		}
		latest, ok := asked[s.Image]
		if !ok {
			auth, _ := command.RetrieveAuthTokenFromImage(cfg, s.Image)
			res, err := c.DistributionInspect(ctx, s.Image, client.DistributionInspectOptions{EncodedRegistryAuth: auth})
			if err != nil {
				failed = append(failed, fmt.Errorf("asking the registry about %s (for an image built on this host, set pull_policy: never): %w", s.Image, err))
				asked[s.Image] = ""
				continue
			}
			latest = res.Descriptor.Digest.String()
			asked[s.Image] = latest
		}
		if latest == "" {
			continue // an earlier service's lookup of this image failed
		}
		current := ""
		for _, d := range img.RepoDigests {
			if n, err := reference.ParseNormalizedNamed(d); err == nil && n.Name() == ref.Name() {
				if _, digest, _ := strings.Cut(d, "@"); digest == latest {
					current = digest
					break
				} else if current == "" {
					current = digest
				}
			}
		}
		if current != latest {
			out = append(out, Update{Service: name, Image: s.Image, Current: current, Latest: latest})
		}
	}
	return out, errors.Join(failed...)
}

// Pull downloads the newest image for each of the services: nothing that runs changes, but the
// next deploy of the stack recreates them with it. The plan says so.
func (m *Manager) Pull(ctx context.Context, stack string, services []string) error {
	if err := m.changeable(stack); err != nil {
		return err
	}
	if !m.acquire(stack) { // a deploy under way must not see its tags move
		return fmt.Errorf("stack %s is being deployed", stack)
	}
	defer m.release(stack)
	p, err := Load(ctx, m.StacksDir, stack)
	if err != nil {
		return err
	}
	for _, s := range services {
		if _, ok := p.Services[s]; !ok {
			return fmt.Errorf("stack %s has no service %q", stack, s)
		}
	}
	if p, err = p.WithSelectedServices(services, types.IgnoreDependencies); err != nil {
		return err
	}
	c, err := m.Guard.Client(stack)
	if err != nil {
		return err
	}
	defer c.Close()
	svc, _, err := newCompose(c, nil)
	if err != nil {
		return err
	}
	for _, s := range p.Services {
		keepImage(ctx, c, s.Image)
	}
	if err := svc.Pull(ctx, p, api.PullOptions{}); err != nil {
		return err
	}
	_, err = m.changeUpdates(stack, func(u *Updates) {
		u.Updates = slices.DeleteFunc(u.Updates, func(up Update) bool { return slices.Contains(services, up.Service) })
	})
	return err
}

// Hook answers a deploy hook. A Git stack checks its repository, in its own mode. Another stack
// pulls every newer image, held ones included (whoever calls the hook means what CI just
// pushed), and proposes them, or in auto mode deploys them in the background.
func (m *Manager) Hook(ctx context.Context, stack, mode string) error {
	if mode != "propose" && mode != "auto" {
		return fmt.Errorf("unknown hook mode %q", mode)
	}
	if st, err := m.GitState(stack); err != nil || st != nil {
		if err == nil {
			_, err = m.GitCheck(ctx, stack, false) // alerts git.failed itself
		}
		return err
	}
	if err := m.changeable(stack); err != nil {
		return err
	}
	err := m.hookPull(ctx, stack, mode)
	if err != nil {
		m.notify("hook.failed", stack, "", "A deploy hook for %s failed: %s", stack, err)
	}
	return err
}

func (m *Manager) hookPull(ctx context.Context, stack, mode string) error {
	u, err := m.Check(ctx, stack)
	if err != nil {
		return err
	}
	if u.Error != "" {
		return errors.New(u.Error)
	}
	pull := map[string]string{} // service → digest
	for _, up := range u.Updates {
		pull[up.Service] = up.Latest
	}
	if len(pull) == 0 {
		return nil
	}
	if err := m.Pull(ctx, stack, slices.Sorted(maps.Keys(pull))); err != nil {
		return fmt.Errorf("pulling: %w", err)
	}
	p, err := m.propose(stack, Proposal{Source: "hook", Pulled: pull}, map[string][]byte{}, mode == "propose")
	if err != nil {
		return err
	}
	if mode == "auto" {
		go m.applyProposal(context.WithoutCancel(ctx), stack, p)
	}
	return nil
}

// hold keeps auto-update from installing these digests again.
func (m *Manager) hold(stack string, digests map[string]string) {
	if len(digests) == 0 {
		return
	}
	if _, err := m.changeUpdates(stack, func(u *Updates) {
		for _, d := range digests {
			if !slices.Contains(u.Held, d) {
				u.Held = append(u.Held, d)
			}
		}
	}); err != nil {
		m.log().Error("holding an update", "stack", stack, "error", err)
	}
}

// RunUpdates checks every managed stack for updates about once a day, and runs the auto-updates
// whose window has come. It returns when ctx ends.
func (m *Manager) RunUpdates(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		m.updateRound(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) updateRound(ctx context.Context, now time.Time) {
	entries, _ := os.ReadDir(m.StacksDir)
	for _, e := range entries {
		stack := e.Name()
		if !e.IsDir() || !m.managed(stack) || stack == m.Self || ctx.Err() != nil {
			continue
		}
		u, err := m.UpdateState(stack)
		if err != nil {
			m.log().Error("reading update state", "stack", stack, "error", err)
			continue
		}
		// Spread checks over the day per stack, so registries see no burst.
		h := fnv.New32a()
		h.Write([]byte(stack))
		due := 24*time.Hour - time.Duration(h.Sum32()%3600)*time.Second
		if now.Sub(u.Checked) >= due {
			if u, err = m.Check(ctx, stack); err != nil {
				continue
			}
		}
		day := now.UTC().Format(time.DateOnly)
		if u.Policy.Auto && u.LastDay != day && inWindow(u.Policy.Window, now) {
			run := m.autoUpdate(ctx, stack, now)
			m.changeUpdates(stack, func(u *Updates) { u.Last, u.LastDay = run, day })
			if run.Outcome == "skipped" || run.Outcome == "failed" { // a deploy's own outcome is told by finish
				m.notify("update."+run.Outcome, stack, "", "The auto-update of %s was %s: %s", stack, run.Outcome, run.Detail)
			}
			m.log().Info("auto-update", "stack", stack, "outcome", run.Outcome, "detail", run.Detail)
		}
	}
}

func (m *Manager) autoUpdate(ctx context.Context, stack string, now time.Time) *AutoRun {
	run := &AutoRun{At: now.UTC()}
	skip := func(outcome, detail string) *AutoRun { run.Outcome, run.Detail = outcome, detail; return run }
	u, err := m.Check(ctx, stack)
	if err != nil {
		return skip("failed", err.Error())
	}
	minAge, _ := time.ParseDuration(u.Policy.MinAge)
	pull := map[string]string{} // service → digest
	for _, up := range u.Updates {
		// Seen first by the check just made, an image's age is a moment below zero.
		if !up.Held && max(now.Sub(up.Since), 0) >= minAge {
			pull[up.Service] = up.Latest
		}
	}
	if len(pull) == 0 {
		if u.Error != "" {
			return skip("failed", u.Error)
		}
		return skip("nothing", "")
	}
	p, err := m.Plan(ctx, stack, nil)
	if err != nil {
		return skip("failed", err.Error())
	}
	if p.Drift {
		return skip("skipped", "what runs no longer matches the stack's files; deploy them first")
	}
	before := map[string]string{} // service → image ID, to point the tags back if nothing deploys
	if cs, err := m.containers(ctx, stack); err == nil {
		for _, c := range cs {
			before[c.Labels[api.ServiceLabel]] = c.ImageID
		}
	}
	services := slices.Sorted(maps.Keys(pull))
	if err := m.Pull(ctx, stack, services); err != nil {
		return skip("failed", "pulling: "+err.Error())
	}
	res, err := func() (*Result, error) {
		p, err := m.Plan(ctx, stack, nil)
		if err != nil {
			return nil, err
		}
		if len(p.Violations) > 0 {
			return nil, fmt.Errorf("the host's policy refuses it: %s", p.Violations[0].Error())
		}
		return m.Deploy(ctx, stack, nil, p.Hash, DeployOptions{By: "auto-update", Update: pull})
	}()
	if err != nil {
		m.tagBack(ctx, stack, before)
		return skip("failed", err.Error())
	}
	run.Outcome, run.Detail, run.Deploy = res.Outcome, res.Reason, res.ID
	return run
}

func (m *Manager) containers(ctx context.Context, stack string) ([]container.Summary, error) {
	c, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return listStack(ctx, c, stack)
}

// tagBack points each service's tag at the image it ran before, where the guard allows it.
func (m *Manager) tagBack(ctx context.Context, stack string, images map[string]string) {
	p, err := Load(ctx, m.StacksDir, stack)
	if err != nil {
		return
	}
	c, err := m.Guard.Client(stack)
	if err != nil {
		return
	}
	defer c.Close()
	for name, id := range images {
		if s, ok := p.Services[name]; ok && id != "" {
			retag(ctx, c, id, s.Image)
		}
	}
}

// keepImage gives the image ref names now a second tag, warpdock-<id>, before a pull moves ref
// away from it. Left with no name (the containerd image store drops them all), a rollback could
// neither point ref back at it nor pull it again, and `docker image prune` would delete it.
func keepImage(ctx context.Context, c *client.Client, ref string) {
	named, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return
	}
	if img, err := c.ImageInspect(ctx, ref); err == nil {
		retag(ctx, c, img.ID, named.Name()+":warpdock-"+shortID(img.ID))
	}
}

func retag(ctx context.Context, c *client.Client, id, ref string) bool {
	_, err := c.ImageTag(ctx, client.ImageTagOptions{Source: id, Target: ref})
	return err == nil
}

// removeImages deletes images only pruned history needed: none a container uses (Docker refuses
// those) and none any kept deploy of any stack could go back to.
func (m *Manager) removeImages(stack string, ids []string) {
	if m.Guard == nil || len(ids) == 0 {
		return
	}
	keep := map[string]bool{}
	manifests, _ := filepath.Glob(filepath.Join(m.DataDir, "snapshots", "*", "*", manifestFile))
	journals, _ := filepath.Glob(filepath.Join(m.DataDir, "journal", "*.json"))
	for _, f := range append(manifests, journals...) {
		var j journal
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &j) == nil {
			for _, id := range j.Images {
				keep[id] = true
			}
		}
	}
	c, err := m.Guard.Client(stack)
	if err != nil {
		return
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, id := range ids {
		if keep[id] {
			continue
		}
		if _, err := c.ImageRemove(ctx, id, client.ImageRemoveOptions{PruneChildren: true}); err == nil {
			m.log().Info("removed an image no kept deploy needs", "stack", stack, "image", id)
		}
	}
}
