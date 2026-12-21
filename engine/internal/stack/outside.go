// Folders outside the stack directory that policy.yaml lets a stack write, as adopted stacks keep
// their data: which of them a snapshot may include, and how their contents are put back.
package stack

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// Skipped is a folder a stack writes that snapshots leave as it is, and why.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// outside is what decides whether an undo may empty a folder and fill it from a snapshot.
type outside struct {
	stack, stacksDir, dataDir string
	allow                     policy.Allow
	binds                     []policy.Bind // of every container but the agent's
	grantedToOther            func(path string) bool
	sees                      func(path string) bool // the agent reads and writes the same folder Docker does
}

// system folders are never emptied, whatever a policy grants; exact ones may hold data below.
var (
	systemTrees = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/sys", "/usr",
		"/var/run", "/var/log", "/var/lib/docker", "/var/lib/containerd"}
	systemExact = []string{"/", "/home", "/media", "/mnt", "/opt", "/root", "/srv", "/tmp", "/var", "/var/lib"}
)

// skip says why src is left out of snapshots; "" when it is included. Everything here protects
// data that is not this stack's to replace.
func (o outside) skip(src string) string {
	src = filepath.Clean(src)
	switch {
	case slices.Contains(systemExact, src) || slices.ContainsFunc(systemTrees, func(d string) bool { return policy.Within(d, src) }):
		return "it is a system folder"
	case filepath.Dir(src) == "/home":
		return "it is someone's home folder; grant a folder inside it"
	case policy.Overlap(o.stacksDir, src) || policy.Overlap(o.dataDir, src):
		return "it holds Warpdock's own data or other stacks"
	case !slices.ContainsFunc(o.allow.Binds, func(a string) bool { return policy.Within(a, src) }):
		return "policy.yaml does not grant it"
	case slices.ContainsFunc(o.allow.SkipSnapshot, func(s string) bool { return policy.Overlap(s, src) }):
		return "policy.yaml lists it in skip_snapshot"
	}
	for _, b := range o.binds {
		if b.Stack != o.stack && policy.Overlap(filepath.Clean(b.Source), src) {
			who := "container " + b.Container
			if b.Stack != "" {
				who = "stack " + b.Stack
			}
			return who + " mounts it too"
		}
	}
	if o.grantedToOther(src) {
		return "policy.yaml grants it to another stack too"
	}
	if !o.sees(src) {
		return "the agent does not see it; mount it into the agent at the same path"
	}
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		return "the agent does not see it; mount it into the agent at the same path"
	case fi.Mode()&os.ModeSymlink != 0:
		return "it is a symlink"
	case !fi.IsDir():
		return "it is a single file"
	}
	if real, err := filepath.EvalSymlinks(src); err != nil || real != src {
		return "it is reached through a symlink"
	}
	return ""
}

// outsideOf gathers what outside needs for a stack, as Docker and the policy are now.
func (m *Manager) outsideOf(ctx context.Context, stack string) (outside, error) {
	binds, err := m.Guard.Owners().Binds(ctx)
	if err != nil {
		return outside{}, err
	}
	o := outside{
		stack: stack, stacksDir: m.StacksDir, dataDir: m.DataDir, allow: m.Guard.Check(stack).Allow, binds: binds,
		grantedToOther: func(p string) bool { return m.Guard.GrantedToOther(stack, p) },
		sees:           func(string) bool { return true },
	}
	switch {
	case m.Guard.Self != "":
		same, err := m.Guard.SameFolders(ctx)
		if err != nil {
			return outside{}, err
		}
		o.sees = func(p string) bool {
			return slices.ContainsFunc(same, func(d string) bool { return policy.Within(d, p) })
		}
	case inContainer():
		// The agent could not tell which container it is, so not which folders are the host's.
		o.sees = func(string) bool { return false }
	}
	return o, nil
}

func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// readable reads an archive to its end, so a folder is never emptied for one that cannot fill it.
func readable(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		if _, err := tr.Next(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return err
		}
	}
}

// emptyDir removes what is in dir and keeps dir itself, which is a mount point.
func emptyDir(dir string) error {
	root, err := os.OpenRoot(dir) // nothing below is followed out of it
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return err
	}
	var errs []error
	for _, n := range names {
		errs = append(errs, root.RemoveAll(n))
	}
	return errors.Join(errs...)
}

// below reports whether path is inside dir, not dir itself.
func below(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}
