// Restore drills: a copy of a stack is restored into a throwaway Compose project next to the real
// one, started, health-checked and removed again. A backup nobody has restored is a hope.
package stack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/compose/v5/pkg/api"
)

// drillPrefix starts the Compose project name of every drill. Stacks may not use it.
const drillPrefix = "wddrill_"

func isDrill(stack string) bool { return strings.HasPrefix(stack, drillPrefix) }

// DrillResult is how the last restore drill of a stack went.
type DrillResult struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	ID     string    `json:"id,omitempty"` // the snapshot it booted
	Reason string    `json:"reason,omitempty"`
}

// drillProject cuts p, loaded from dir, off from everything the real stack in realDir uses: no
// published ports, one network without a way out, its own volumes, and no host path outside dir.
// It returns where each volume name and writable bind source of the real stack went.
func drillProject(p *types.Project, realDir, dir string) map[string]string {
	moved := map[string]string{}
	p.Networks = types.Networks{"default": {Name: p.Name + "_default", Internal: true}}
	if p.Volumes == nil {
		p.Volumes = types.Volumes{}
	}
	realName := filepath.Base(realDir)
	for key, v := range p.Volumes {
		was := v.Name
		if was == "" || was == p.Name+"_"+key {
			was = realName + "_" + key
		}
		p.Volumes[key] = types.VolumeConfig{Name: p.Name + "_" + key}
		moved[was] = p.Name + "_" + key
	}
	outside := 0
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		s.Ports, s.ContainerName, s.ExternalLinks, s.Links = nil, "", nil, nil
		if strings.HasPrefix(s.NetworkMode, "service:") {
			s.Networks = nil
		} else {
			if s.NetworkMode != "none" {
				s.NetworkMode, s.Networks = "", map[string]*types.ServiceNetworkConfig{"default": nil}
			}
		}
		s.VolumesFrom = slices.DeleteFunc(s.VolumesFrom, func(f string) bool { return strings.HasPrefix(f, "container:") })
		s.Labels = maps.Clone(s.Labels)
		maps.DeleteFunc(s.Labels, func(k, _ string) bool {
			return strings.HasPrefix(k, "traefik") || strings.HasPrefix(k, "caddy")
		})
		var mounts []types.ServiceVolumeConfig
		for _, v := range s.Volumes {
			if v.Type == "bind" {
				switch rel, err := filepath.Rel(realDir, v.Source); {
				case v.Source == dir || below(dir, v.Source):
					if local, err := filepath.Rel(dir, v.Source); err == nil {
						moved[filepath.Join(realDir, local)] = v.Source
					}
				case err == nil && filepath.IsLocal(rel):
					moved[v.Source] = filepath.Join(dir, rel)
					v.Source = filepath.Join(dir, rel)
				case v.ReadOnly: // /etc/localtime and the like: the drill does without
					continue
				default:
					to, ok := moved[v.Source]
					if !ok {
						to = filepath.Join(dir, ".drill-outside", strconv.Itoa(outside))
						outside++
						moved[v.Source] = to
					}
					v.Source = to
				}
			}
			mounts = append(mounts, v)
		}
		s.Volumes = mounts
		p.Services[name] = s
	}
	return moved
}

func (m *Manager) drillMarker(stack string) string {
	return filepath.Join(m.DataDir, "drills", stack)
}

// Drill restores the newest copy of a stack beside it and reports whether it comes up healthy.
func (m *Manager) Drill(ctx context.Context, stack string) *DrillResult {
	res := &DrillResult{At: time.Now().UTC()}
	id, err := m.drill(ctx, stack)
	res.ID, res.OK = id, err == nil
	if err != nil {
		res.Reason = err.Error()
		m.notify("drill.failed", stack, "", "The restore drill of %s failed: %s", stack, err)
	}
	m.changeBackups(stack, func(b *backupState) { b.Drill = res })
	m.log().Info("restore drill", "stack", stack, "ok", res.OK, "reason", res.Reason)
	return res
}

// drillSource is the snapshot a drill boots: the newest copy at the destination when there is
// one, since that is what a lost host would be restored from, else the newest local backup.
func (m *Manager) drillSource(ctx context.Context, stack, scratch string) (dir string, err error) {
	if m.store != nil {
		copies, err := m.store.List(ctx, stack)
		if err != nil {
			return "", err
		}
		if len(copies) == 0 {
			return "", errors.New("there is no copy at the backup destination yet")
		}
		if need, have := 2*copies[0].Bytes, free(m.DataDir); need > have {
			return "", fmt.Errorf("the drill needs %d bytes and %d are free", need, have)
		}
		dest := filepath.Join(scratch, "copy")
		return dest, m.store.Fetch(ctx, stack, copies[0].Key, dest)
	}
	h, err := m.History(stack)
	if err != nil {
		return "", err
	}
	for _, e := range h {
		if e.Trigger == triggerBackup {
			return filepath.Join(m.DataDir, "snapshots", stack, e.ID), nil
		}
	}
	return "", errors.New("the stack has no backup yet")
}

func (m *Manager) drill(ctx context.Context, stack string) (id string, err error) {
	if m.Backups == nil {
		return "", errNoBackups
	}
	if stack == m.Self || isDrill(stack) || !m.managed(stack) {
		return "", fmt.Errorf("stack %s is not managed by Warpdock here", stack)
	}
	project := drillPrefix + stack
	dir := filepath.Join(m.StacksDir, project)
	scratch := filepath.Join(m.DataDir, "drill-scratch", stack)

	// Marked first: whatever is made from here on is cleaned up, after a crash too.
	marker := m.drillMarker(stack)
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		return "", err
	}
	if err := writeSync(marker, nil); err != nil {
		return "", err
	}
	defer func() {
		if m.crashAt != "" {
			return
		}
		if cerr := m.cleanDrill(context.WithoutCancel(ctx), stack); cerr != nil {
			m.log().Error("removing a restore drill", "stack", stack, "error", cerr)
		}
	}()
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return "", err
	}
	src, err := m.drillSource(ctx, stack, scratch)
	if err != nil {
		return "", err
	}
	mf, err := readManifest(src)
	if err != nil {
		return "", err
	}
	id = mf.ID
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return id, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return id, err
	}
	defer root.Close()
	files := filepath.Join(src, "files")
	err = fs.WalkDir(os.DirFS(files), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(filepath.Join(files, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		return writeFile(root, name, b)
	})
	if err != nil {
		return id, err
	}
	p, _, err := loadWith(ctx, m.StacksDir, project, nil)
	if err != nil {
		return id, err
	}
	realDir := mf.Dir
	if realDir == "" {
		realDir = filepath.Join(m.StacksDir, stack)
	}
	moved := drillProject(p, realDir, dir)
	for name, s := range p.Services {
		if s.Build != nil && mf.Images[name] != "" { // a drill builds nothing: it boots what ran
			s.Build, s.Image = nil, mf.Images[name]
			p.Services[name] = s
		}
	}

	c, err := m.Guard.Client(project)
	if err != nil {
		return id, err
	}
	defer c.Close()
	svc, _, err := newCompose(c, nil)
	if err != nil {
		return id, err
	}
	if err := pin(ctx, c, p, mf.Images, mf.Digests, false); err != nil {
		return id, err
	}

	// The snapshot's mounts, under the names and paths they have in the drill.
	mounts := slices.Clone(mf.Mounts)
	restored := map[int]bool{}
	for i, mt := range mounts {
		to, ok := moved[mt.Name]
		if !ok {
			restored[i] = true // no service mounts it any more
			continue
		}
		mounts[i].Name = to
		if mt.Kind != "bind" {
			continue
		}
		rel, err := filepath.Rel(dir, to)
		if err != nil || !filepath.IsLocal(rel) {
			return id, fmt.Errorf("%s would be restored outside the drill", mt.Name)
		}
		if restored[i], err = restoreFile(root, rel, archive(src, i)); err != nil {
			return id, err
		}
		if !restored[i] {
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return id, err
			}
		}
	}
	for _, to := range moved { // folders the snapshot left out start empty
		if rel, err := filepath.Rel(dir, to); filepath.IsAbs(to) && err == nil && filepath.IsLocal(rel) {
			if _, err := root.Lstat(rel); errors.Is(err, fs.ErrNotExist) {
				if err := root.MkdirAll(rel, 0o755); err != nil {
					return id, err
				}
			}
		}
	}
	if err := svc.Create(ctx, p, upOptions(p).Create); err != nil {
		return id, fmt.Errorf("creating the copy's containers: %w", err)
	}
	if err := copyIn(ctx, c, project, mounts, src, restored); err != nil {
		return id, err
	}
	if err := svc.Start(ctx, project, api.StartOptions{Project: p}); err != nil {
		return id, fmt.Errorf("starting the copy: %w", err)
	}
	return id, m.gate(ctx, c, project, p.ServiceNames(), nil, nil)
}

// cleanDrill removes everything a drill of the stack made. It is safe to repeat.
func (m *Manager) cleanDrill(ctx context.Context, stack string) error {
	project := drillPrefix + stack
	c, err := m.Guard.Client(project)
	if err != nil {
		return err
	}
	defer c.Close()
	svc, _, err := newCompose(c, nil)
	if err != nil {
		return err
	}
	if err := svc.Down(ctx, project, api.DownOptions{Volumes: true, RemoveOrphans: true}); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(m.StacksDir, project)); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(m.DataDir, "drill-scratch", stack)); err != nil {
		return err
	}
	if err := os.Remove(m.drillMarker(stack)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// recoverDrills removes what drills the agent died in left behind.
func (m *Manager) recoverDrills(ctx context.Context) {
	entries, _ := os.ReadDir(filepath.Join(m.DataDir, "drills"))
	for _, e := range entries {
		if err := m.cleanDrill(ctx, e.Name()); err != nil {
			m.log().Error("removing an unfinished restore drill", "stack", e.Name(), "error", err)
		}
	}
}

// StartDrill runs a drill in the background; BackupStatus says how it went.
func (m *Manager) StartDrill(stack string) (*BackupStatus, error) {
	if err := m.background(stack, "drill", func(ctx context.Context) { m.Drill(ctx, stack) }); err != nil {
		return nil, err
	}
	return m.BackupStatus(stack)
}
