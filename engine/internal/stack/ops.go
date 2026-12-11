package stack

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const (
	maxFile  = 1 << 20
	maxFiles = 4 << 20
)

// Files returns the text files directly in a stack's directory, up to 1 MiB each and 4 MiB in all;
// smallest first, so it is logs that get left out rather than config.
func (m *Manager) Files(stack string) (map[string]string, error) {
	if !policy.StackName.MatchString(stack) {
		return nil, fmt.Errorf("%q is not a stack name", stack)
	}
	out := map[string]string{}
	root, err := os.OpenRoot(filepath.Join(m.StacksDir, stack))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var regular []fs.FileInfo
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && fi.Size() <= maxFile { // not directories or symlinks
			regular = append(regular, fi)
		}
	}
	slices.SortFunc(regular, func(a, b fs.FileInfo) int { return cmp.Compare(a.Size(), b.Size()) })
	total := 0
	for _, fi := range regular {
		b, err := root.ReadFile(fi.Name())
		if total += len(b); total > maxFiles {
			break
		}
		if err == nil && utf8.Valid(b) {
			out[fi.Name()] = string(b)
		}
	}
	return out, nil
}

type Inventory struct {
	Stacks     []StackInfo     `json:"stacks"`
	Containers []ContainerInfo `json:"containers"` // not part of any Compose project
}

type StackInfo struct {
	Name       string          `json:"name"`
	Managed    bool            `json:"managed"` // has a directory under the stacks root; the rest are read-only
	WorkingDir string          `json:"workingDir,omitempty"`
	Containers []ContainerInfo `json:"containers"`
	Updates    int             `json:"updates,omitempty"` // newer images waiting, held ones aside
}

type ContainerInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Service string   `json:"service,omitempty"`
	Image   string   `json:"image"`
	State   string   `json:"state"`
	Health  string   `json:"health,omitempty"`
	Ports   []string `json:"ports,omitempty"` // published on the host
	URLs    []string `json:"urls,omitempty"`  // routed to it by proxy labels
}

// managed reports whether Warpdock owns the stack: its compose file is under the stacks root.
func (m *Manager) managed(stack string) bool {
	if !policy.StackName.MatchString(stack) {
		return false
	}
	for _, f := range composeFiles {
		if _, err := os.Lstat(filepath.Join(m.StacksDir, stack, f)); err == nil {
			return true
		}
	}
	return false
}

// Inventory lists every container on the host, grouped by stack, and the managed stacks
// that have none running.
func (m *Manager) Inventory(ctx context.Context) (*Inventory, error) {
	c, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	inv := &Inventory{Stacks: []StackInfo{}, Containers: []ContainerInfo{}}
	index := map[string]int{} // into inv.Stacks; pointers would go stale as it grows
	add := func(name, dir string) int {
		if i, ok := index[name]; ok {
			return i
		}
		managed := m.managed(name)
		updates := 0
		if managed {
			updates = m.waiting(name)
		}
		inv.Stacks = append(inv.Stacks, StackInfo{Name: name, Managed: managed, WorkingDir: dir, Containers: []ContainerInfo{}, Updates: updates})
		index[name] = len(inv.Stacks) - 1
		return index[name]
	}
	entries, _ := os.ReadDir(m.StacksDir)
	for _, e := range entries {
		if e.IsDir() && m.managed(e.Name()) {
			add(e.Name(), filepath.Join(m.StacksDir, e.Name()))
		}
	}
	for _, ct := range res.Items {
		info := ContainerInfo{ID: ct.ID, Image: ct.Image, State: string(ct.State), Service: ct.Labels[api.ServiceLabel],
			Ports: published(ct.Ports), URLs: links(ct.Labels)}
		if len(ct.Names) > 0 {
			info.Name = strings.TrimPrefix(ct.Names[0], "/")
		}
		if ct.Health != nil && ct.Health.Status != container.NoHealthcheck {
			info.Health = string(ct.Health.Status)
		}
		project := ct.Labels[api.ProjectLabel]
		if project == "" {
			inv.Containers = append(inv.Containers, info)
			continue
		}
		i := add(project, ct.Labels[api.WorkingDirLabel])
		inv.Stacks[i].Containers = append(inv.Stacks[i].Containers, info)
	}
	slices.SortFunc(inv.Stacks, func(a, b StackInfo) int { return strings.Compare(a.Name, b.Name) })
	return inv, nil
}

// changeable refuses stacks Warpdock must not touch: its own, ones it does not manage, and ones
// with a deploy under way or unfinished.
func (m *Manager) changeable(stack string) error {
	switch {
	case stack == m.Self:
		return fmt.Errorf("Warpdock does not change the stack it runs in (%s)", stack)
	case !m.managed(stack):
		return fmt.Errorf("stack %s is not managed by Warpdock here, so it is read-only", stack)
	}
	if _, err := os.Stat(m.journalPath(stack)); err == nil {
		return fmt.Errorf("stack %s has an unfinished deploy", stack)
	}
	return nil
}

// Action starts, stops, restarts or takes down (keeping volumes) a whole stack.
func (m *Manager) Action(ctx context.Context, stack, op string) error {
	if err := m.changeable(stack); err != nil {
		return err
	}
	if !m.acquire(stack) {
		return fmt.Errorf("stack %s is being deployed", stack)
	}
	defer m.release(stack)
	c, err := m.Guard.Client(stack)
	if err != nil {
		return err
	}
	defer c.Close()
	svc, _, err := newCompose(c, nil)
	if err != nil {
		return err
	}
	switch op {
	case "start":
		return svc.Start(ctx, stack, api.StartOptions{})
	case "stop":
		return svc.Stop(ctx, stack, api.StopOptions{})
	case "restart":
		return svc.Restart(ctx, stack, api.RestartOptions{})
	case "down":
		return svc.Down(ctx, stack, api.DownOptions{RemoveOrphans: true})
	}
	return fmt.Errorf("unknown action %q", op)
}

// ContainerClient returns a Docker client with the rights of the managed stack a container
// belongs to, for acting on that container.
func (m *Manager) ContainerClient(ctx context.Context, id string) (*client.Client, error) {
	look, err := m.Guard.Client("")
	if err != nil {
		return nil, err
	}
	defer look.Close()
	res, err := look.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	stack := ""
	if res.Container.Config != nil {
		stack = res.Container.Config.Labels[api.ProjectLabel]
	}
	if stack == "" {
		return nil, fmt.Errorf("container %s is not part of a stack, so it is read-only", id)
	}
	if err := m.changeable(stack); err != nil {
		return nil, err
	}
	return m.Guard.Client(stack)
}

// ContainerAction starts, stops or restarts one container of a managed stack.
func (m *Manager) ContainerAction(ctx context.Context, id, op string) error {
	c, err := m.ContainerClient(ctx, id)
	if err != nil {
		return err
	}
	defer c.Close()
	switch op {
	case "start":
		_, err = c.ContainerStart(ctx, id, client.ContainerStartOptions{})
	case "stop":
		_, err = c.ContainerStop(ctx, id, client.ContainerStopOptions{})
	case "restart":
		_, err = c.ContainerRestart(ctx, id, client.ContainerRestartOptions{})
	default:
		err = fmt.Errorf("unknown action %q", op)
	}
	return err
}
