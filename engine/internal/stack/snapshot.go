package stack

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"sync"
	"time"
)

// Mount is data a deploy snapshots: one of the stack's own volumes, a directory inside the
// stack bound into a container, or a folder elsewhere that is this stack's alone (outside.go).
// Data elsewhere (another stack's volume, a shared folder, an anonymous volume) is never restored
// automatically.
//
// Data is copied through Docker's archive API from stopped containers, so ownership survives
// and the agent needs no access to Docker's volume directory.
type Mount struct {
	Kind        string `json:"kind"` // volume or bind
	Name        string `json:"name"` // volume name, or the bind's host path
	Destination string `json:"destination"`
	Container   string `json:"container"` // read through this container
}

// dataMounts picks the data that changing services could alter, and every service that has to
// stop while it is copied (anything else mounting the same data writes to it too).
func (m *Manager) dataMounts(ctx context.Context, stack string, cs []container.Summary, services []string) ([]Mount, []string, []Skipped, error) {
	stackDir := filepath.Join(m.StacksDir, stack)
	owners := m.Guard.Owners()
	var out []Mount
	var skipped []Skipped
	var rules *outside // gathered at the first folder outside the stack directory
	picked := map[string]bool{}
	for _, c := range cs {
		if !slices.Contains(services, c.Labels[api.ServiceLabel]) {
			continue
		}
		for _, mp := range c.Mounts {
			if !mp.RW {
				continue
			}
			mt := Mount{Destination: mp.Destination, Container: c.ID}
			switch mp.Type {
			case "volume":
				owner, _, err := owners.Owner(ctx, "volume", mp.Name)
				if err != nil {
					return nil, nil, nil, err
				}
				if owner != stack {
					continue
				}
				mt.Kind, mt.Name = "volume", mp.Name
			case "bind":
				rel, err := filepath.Rel(stackDir, mp.Source)
				if rel == "." {
					continue // the stack directory itself holds the compose files; those are restored separately
				}
				if err != nil || !filepath.IsLocal(rel) {
					if rules == nil {
						o, err := m.outsideOf(ctx, stack)
						if err != nil {
							return nil, nil, nil, err
						}
						rules = &o
					}
					if why := rules.skip(mp.Source); why != "" {
						if s := (Skipped{mp.Source, why}); !slices.Contains(skipped, s) {
							skipped = append(skipped, s)
						}
						continue
					}
				}
				mt.Kind, mt.Name = "bind", mp.Source
			default:
				continue
			}
			if !picked[mt.Name] {
				picked[mt.Name] = true
				out = append(out, mt)
			}
		}
	}
	var stop []string
	for _, c := range cs {
		for _, mp := range c.Mounts {
			if s := c.Labels[api.ServiceLabel]; (picked[mp.Name] || picked[mp.Source]) && !slices.Contains(stop, s) {
				stop = append(stop, s)
			}
		}
	}
	slices.Sort(stop)
	return out, stop, skipped, nil
}

func stopServices(ctx context.Context, c *client.Client, cs []container.Summary, services []string) error {
	for _, ct := range cs {
		if ct.State == container.StateRunning && (services == nil || slices.Contains(services, ct.Labels[api.ServiceLabel])) {
			if _, err := c.ContainerStop(ctx, ct.ID, client.ContainerStopOptions{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyOut writes each mount as dir/<index>.tar.
func copyOut(ctx context.Context, c *client.Client, mounts []Mount, dir string, prog *progress) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for i, mt := range mounts {
		prog.Printf("Snapshot: copying %s %s", mt.Kind, mt.Name)
		if err := copyMount(ctx, c, mt.Container, mt.Destination, filepath.Join(dir, strconv.Itoa(i)+".tar")); err != nil {
			return fmt.Errorf("copying %s %s: %w", mt.Kind, mt.Name, err)
		}
	}
	return nil
}

func copyMount(ctx context.Context, c *client.Client, id, src, file string) error {
	res, err := c.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: src})
	if err != nil {
		return err
	}
	defer res.Content.Close()
	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, res.Content)
	if err == nil {
		err = f.Sync() // a rollback deletes the volume before restoring from this file
	}
	return errors.Join(err, f.Close())
}

// mounting finds a container of the stack that mounts mt at its destination.
func mounting(cs []container.Summary, mt Mount) string {
	for _, ct := range cs {
		for _, mp := range ct.Mounts {
			same := (mt.Kind == "volume" && mp.Name == mt.Name) || (mt.Kind == "bind" && mp.Source == mt.Name)
			if same && mp.Destination == mt.Destination {
				return ct.ID
			}
		}
	}
	return ""
}

// archive is where copyOut put mount i of the snapshot in dir.
func archive(dir string, i int) string {
	return filepath.Join(dir, "data", strconv.Itoa(i)+".tar")
}

// restoreFile puts back a bind that is a single file (false: it is a directory). Docker cannot
// replace a file that is a mount point, so it is written in the stack directory instead.
func restoreFile(root *os.Root, rel, archive string) (bool, error) {
	in, err := os.Open(archive)
	if err != nil {
		return false, err
	}
	defer in.Close()
	tr := tar.NewReader(in)
	h, err := tr.Next()
	if err != nil || h.Typeflag != tar.TypeReg {
		return false, err
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return false, err
	}
	out, err := root.OpenFile(rel, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	_, err = io.Copy(out, tr)
	out.Chown(h.Uid, h.Gid) // works only as root, which the agent normally is
	return true, errors.Join(err, out.Chmod(h.FileInfo().Mode().Perm()), out.Close())
}

// rebase drops the first path element of every entry, so an archive of a directory extracts into
// that directory rather than its parent, which a read-only root filesystem would refuse.
func rebase(w io.Writer, r io.Reader) error {
	strip := func(name string) string {
		_, rest, _ := strings.Cut(name, "/")
		return "./" + rest
	}
	tr, tw := tar.NewReader(r), tar.NewWriter(w)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return tw.Close()
		}
		if err != nil {
			return err
		}
		h.Name, h.Format = strip(h.Name), tar.FormatPAX
		if h.Typeflag == tar.TypeLink {
			h.Linkname = strip(h.Linkname)
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return err
		}
	}
}

// copyIn puts each archive of the snapshot in dir back, into the stack's created (not yet started)
// containers, except those already restored.
func copyIn(ctx context.Context, c *client.Client, stack string, mounts []Mount, dir string, restored map[int]bool) error {
	cs, err := listStack(ctx, c, stack)
	if err != nil {
		return err
	}
	for i, mt := range mounts {
		if restored[i] {
			continue
		}
		id := mounting(cs, mt)
		if id == "" {
			return fmt.Errorf("no container mounts %s %s at %s any more", mt.Kind, mt.Name, mt.Destination)
		}
		f, err := os.Open(archive(dir, i))
		if err != nil {
			return err
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(rebase(pw, f)) }()
		_, err = c.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: mt.Destination, Content: pr})
		pr.Close() // ends rebase if Docker stopped reading early
		f.Close()
		if err != nil {
			return fmt.Errorf("restoring %s %s: %w", mt.Kind, mt.Name, err)
		}
	}
	return nil
}

// volumeSizes keeps Docker's answer for a while: it measures every volume on the host to give it,
// and each plan asks.
type volumeSizes struct {
	mu    sync.Mutex
	at    time.Time
	sizes map[string]int64
}

func (v *volumeSizes) of(names []string, now time.Time, ask func() (map[string]int64, error)) map[string]int64 {
	if len(names) == 0 {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	fresh := now.Sub(v.at) < 10*time.Minute
	for _, name := range names {
		if _, ok := v.sizes[name]; !ok {
			fresh = false
		}
	}
	if !fresh {
		if sizes, err := ask(); err == nil {
			v.sizes, v.at = sizes, now
		}
	}
	return v.sizes
}

// size estimates the snapshot: volume sizes from Docker, bind directories by walking them.
func (m *Manager) size(ctx context.Context, c *client.Client, mounts []Mount) int64 {
	var names []string
	for _, mt := range mounts {
		if mt.Kind == "volume" {
			names = append(names, mt.Name)
		}
	}
	vols := m.volumes.of(names, time.Now(), func() (map[string]int64, error) {
		du, err := c.DiskUsage(ctx, client.DiskUsageOptions{Volumes: true, Verbose: true})
		if err != nil {
			return nil, err
		}
		sizes := map[string]int64{}
		for _, v := range du.Volumes.Items {
			if v.UsageData != nil {
				sizes[v.Name] = v.UsageData.Size
			}
		}
		return sizes, nil
	})
	var n int64
	for _, mt := range mounts {
		if mt.Kind == "volume" {
			n += vols[mt.Name]
			continue
		}
		// shortcut: files the agent cannot read are not counted; exact once the agent runs as root.
		filepath.WalkDir(mt.Name, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					n += fi.Size()
				}
			}
			return nil
		})
	}
	return n
}

func free(dir string) int64 {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0
	}
	return int64(s.Bavail) * s.Bsize
}

func listStack(ctx context.Context, c *client.Client, stack string) ([]container.Summary, error) {
	res, err := c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", api.ProjectLabel+"="+stack)})
	return res.Items, err
}
