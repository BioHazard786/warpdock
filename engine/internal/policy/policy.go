// Package policy decides what a stack may ask Docker for. Its input is
// /etc/warpdock/policy.yaml on the host, which only the host's admin can change:
// the panel can show which lines would allow something, never add them.
//
// Everything not listed here is checked by the guard's endpoint allowlist instead.
package policy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"go.yaml.in/yaml/v4"
)

// ProjectLabel is set by Compose on everything it creates; a stack is a Compose project.
const ProjectLabel = "com.docker.compose.project"

// StackName is what Compose accepts as a project name.
var StackName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

type File struct {
	Mode   string           `yaml:"mode"`   // "manage" (default) or "read-only"
	Stacks map[string]Allow `yaml:"stacks"` // exceptions, by stack name
}

// Allow lists what one stack may do beyond the default.
type Allow struct {
	Binds          []string `yaml:"binds"`           // host paths (and everything below) outside the stack directory
	Volumes        []string `yaml:"volumes"`         // volumes not created by this stack
	Networks       []string `yaml:"networks"`        // networks not created by this stack
	NetworkDrivers []string `yaml:"network_drivers"` // besides bridge
	Privileged     bool     `yaml:"privileged"`
	CapAdd         []string `yaml:"cap_add"`
	Devices        []string `yaml:"devices"`
	GPUs           bool     `yaml:"gpus"`
	HostNamespaces []string `yaml:"host_namespaces"` // network, pid, ipc, uts, userns, cgroup
	SecurityOpt    []string `yaml:"security_opt"`
	Runtimes       []string `yaml:"runtimes"`      // besides runc
	Exec           bool     `yaml:"exec"`          // shells into containers holding any of the rights above
	SkipSnapshot   []string `yaml:"skip_snapshot"` // granted folders (and everything below) snapshots leave alone
}

// Elevated reports whether policy.yaml gives the stack anything beyond the default: whoever may
// deploy it gets that too.
func (f *File) Elevated(stack string) bool {
	a := f.Stacks[stack]
	a.SkipSnapshot = nil // takes nothing away from the host
	return !reflect.ValueOf(a).IsZero()
}

// GrantedToOther reports whether another stack's binds overlap path.
func (f *File) GrantedToOther(stack, path string) bool {
	for name, a := range f.Stacks {
		if name != stack && slices.ContainsFunc(a.Binds, func(b string) bool { return Overlap(b, path) }) {
			return true
		}
	}
	return false
}

// Granted reports whether the stack may bind path.
func (c Check) Granted(path string) bool {
	return slices.ContainsFunc(c.Allow.Binds, func(a string) bool { return within(a, filepath.Clean(path)) })
}

// Within reports whether p is dir or below it.
func Within(dir, p string) bool { return within(dir, p) }

// Overlap reports whether one path is the other or holds it.
func Overlap(a, b string) bool { return within(a, b) || within(b, a) }

func (f *File) ReadOnly() bool { return f.Mode == "read-only" }

// Parse rejects unknown keys, so a typo never silently weakens the policy.
func Parse(b []byte) (*File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("policy: %w", err)
	}
	switch f.Mode {
	case "":
		f.Mode = "manage"
	case "manage", "read-only":
	default:
		return nil, fmt.Errorf("policy: mode must be manage or read-only, got %q", f.Mode)
	}
	for name, a := range f.Stacks {
		if !StackName.MatchString(name) {
			return nil, fmt.Errorf("policy: %q is not a stack name", name)
		}
		for key, paths := range map[string][]string{"binds": a.Binds, "skip_snapshot": a.SkipSnapshot} {
			for _, b := range paths {
				if !filepath.IsAbs(b) || filepath.Clean(b) != b {
					return nil, fmt.Errorf("policy: stacks.%s.%s: %q must be a clean absolute path", name, key, b)
				}
			}
		}
	}
	return &f, nil
}

// Load reads the policy file. A missing file is the strict default; one others can write is refused.
func Load(path string) (*File, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Parse(nil)
	}
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("policy: %s is writable by group or others; run chmod go-w on it", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	return Parse(b)
}

type Violation struct {
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
	// Allow is the line under stacks.<stack> in policy.yaml that would permit it; empty when nothing can.
	Allow string `json:"allow,omitempty"`
}

func (v Violation) Error() string { return v.Rule + ": " + v.Detail }

// Bind is a bind mount of an existing container.
type Bind struct {
	Container, Stack, Source string
	RW                       bool
}

// Owners answers questions about what already exists in Docker.
type Owners interface {
	// Owner returns the stack that created a container, volume or network ("" for none).
	Owner(ctx context.Context, kind, name string) (stack string, found bool, err error)
	// Binds lists the bind mounts of every container on the host.
	Binds(ctx context.Context) ([]Bind, error)
}

// Check applies the policy to one stack.
type Check struct {
	Stack, StackDir string
	Allow           Allow
	Owners          Owners
}

func (f *File) For(stack, stacksDir string, o Owners) Check {
	return Check{Stack: stack, StackDir: filepath.Join(stacksDir, stack), Allow: f.Stacks[stack], Owners: o}
}

// InStack reports whether a host path is in the stack's own directory.
func (c Check) InStack(path string) bool { return within(c.StackDir, filepath.Clean(path)) }

type run struct {
	Check
	ctx   context.Context
	vs    []Violation
	err   error
	binds *[]Bind // of every container on the host, once asked for
}

func (r *run) add(rule, detail, allow string) {
	r.vs = append(r.vs, Violation{Rule: rule, Detail: detail, Allow: allow})
}

func (r *run) owner(kind, name string) (string, bool) {
	s, found, err := r.Owners.Owner(r.ctx, kind, name)
	if err != nil && r.err == nil {
		r.err = err
	}
	return s, found
}

func (r *run) label(labels map[string]string) {
	if p := labels[ProjectLabel]; p != r.Stack {
		r.add("label-project", fmt.Sprintf("belongs to project %q, not %q", p, r.Stack), "")
	}
}

// Container checks a container create request.
func (c Check) Container(ctx context.Context, cfg *container.Config, hc *container.HostConfig, nc *network.NetworkingConfig) ([]Violation, error) {
	r := &run{Check: c, ctx: ctx}
	var labels map[string]string
	if cfg != nil {
		labels = cfg.Labels
	}
	r.label(labels)
	if hc != nil {
		r.hostConfig(hc, nc)
	}
	return r.vs, r.err
}

func (r *run) hostConfig(hc *container.HostConfig, nc *network.NetworkingConfig) {
	a := r.Allow
	if hc.Privileged && !a.Privileged {
		r.add("privileged", "privileged mode", "privileged: true")
	}
	for _, c := range hc.CapAdd {
		c = strings.TrimPrefix(strings.ToUpper(c), "CAP_")
		if !slices.Contains(a.CapAdd, c) {
			r.add("cap-add", "capability "+c, "cap_add: ["+c+"]")
		}
	}
	for _, d := range hc.Devices {
		if !slices.Contains(a.Devices, d.PathOnHost) {
			r.add("device", "device "+d.PathOnHost, "devices: ["+d.PathOnHost+"]")
		}
	}
	if len(hc.DeviceCgroupRules) > 0 {
		r.add("device", "device cgroup rules "+strings.Join(hc.DeviceCgroupRules, ", "), "")
	}
	if len(hc.DeviceRequests) > 0 && !a.GPUs {
		r.add("gpu", "GPU access", "gpus: true")
	}

	for ns, host := range map[string]bool{
		"network": hc.NetworkMode.IsHost(), "pid": hc.PidMode.IsHost(), "ipc": hc.IpcMode.IsHost(),
		"uts": hc.UTSMode.IsHost(), "userns": hc.UsernsMode.IsHost(), "cgroup": hc.CgroupnsMode.IsHost(),
	} {
		if host && !slices.Contains(a.HostNamespaces, ns) {
			r.add("host-namespace", "host "+ns+" namespace", "host_namespaces: ["+ns+"]")
		}
	}
	for _, target := range []string{hc.NetworkMode.ConnectedContainer(), hc.PidMode.Container(), hc.IpcMode.Container()} {
		if target == "" {
			continue
		}
		if s, _ := r.owner("container", target); s != r.Stack {
			r.add("shared-namespace", "namespace of container "+target+", which is not in this stack", "")
		}
	}

	for _, o := range hc.SecurityOpt {
		safe := strings.HasPrefix(o, "no-new-privileges") && !strings.HasSuffix(o, "false")
		if !safe && !slices.Contains(a.SecurityOpt, o) {
			r.add("security-opt", "security option "+o, fmt.Sprintf("security_opt: [%q]", o))
		}
	}
	if (hc.MaskedPaths != nil && len(hc.MaskedPaths) == 0) || (hc.ReadonlyPaths != nil && len(hc.ReadonlyPaths) == 0) {
		if !slices.Contains(a.SecurityOpt, "systempaths=unconfined") {
			r.add("security-opt", "unmasked /proc and /sys (systempaths=unconfined)", `security_opt: ["systempaths=unconfined"]`)
		}
	}
	if rt := hc.Runtime; rt != "" && rt != "runc" && !slices.Contains(a.Runtimes, rt) {
		r.add("runtime", "runtime "+rt, "runtimes: ["+rt+"]")
	}

	for _, from := range hc.VolumesFrom {
		name, _, _ := strings.Cut(from, ":")
		if s, _ := r.owner("container", name); s != r.Stack {
			r.add("volumes-from", "volumes of container "+name+", which is not in this stack", "")
		}
	}
	for _, b := range hc.Binds {
		parts := strings.Split(b, ":")
		rw := len(parts) < 3 || !slices.Contains(strings.Split(parts[2], ","), "ro")
		if filepath.IsAbs(parts[0]) {
			r.bind(parts[0], rw)
		} else {
			r.volume(parts[0])
		}
	}
	for _, m := range hc.Mounts {
		switch m.Type {
		case mount.TypeBind:
			r.bind(m.Source, !m.ReadOnly)
		case mount.TypeVolume:
			if o := m.VolumeOptions; o != nil && o.DriverConfig != nil {
				r.volumeDriver(o.DriverConfig.Name, o.DriverConfig.Options)
			}
			if m.Source != "" {
				r.volume(m.Source)
			}
		case mount.TypeTmpfs:
		default:
			r.add("mount-type", "mount of type "+string(m.Type), "")
		}
	}

	nets := map[string]bool{}
	if m := hc.NetworkMode; m != "" && m.IsUserDefined() { // "" counts as user-defined in moby
		nets[string(m)] = true
	}
	if nc != nil {
		for n := range nc.EndpointsConfig {
			nets[n] = !slices.Contains([]string{"bridge", "none", "default", "host"}, n)
		}
	}
	for n, check := range nets {
		if !check || slices.Contains(a.Networks, n) {
			continue
		}
		if s, found := r.owner("network", n); found && s != r.Stack {
			r.add("network-foreign", "network "+n+", which is not in this stack", "networks: ["+n+"]")
		}
	}
}

func (r *run) volume(name string) {
	if slices.Contains(r.Allow.Volumes, name) {
		return
	}
	s, found := r.owner("volume", name)
	if !found || s == r.Stack {
		return // a missing volume is created empty for this container
	}
	who := "made outside any stack"
	if s != "" {
		who = "owned by stack " + s
	}
	r.add("volume-foreign", "volume "+name+", "+who, "volumes: ["+name+"]")
}

// volumeTypes are filesystems the local driver may mount: none of them reaches this host's disks or
// kernel. Any other type could (ext4 on /dev/sda1, overlay over /etc, the host's proc).
var volumeTypes = []string{"tmpfs", "nfs", "nfs4", "cifs"}

// volumeDriver catches the local driver's options that mount any host path or device as a "volume".
func (r *run) volumeDriver(driver string, opts map[string]string) {
	if driver != "" && driver != "local" {
		r.add("volume-driver", "volume driver "+driver, "")
		return
	}
	bind := opts["type"] == "none" || opts["type"] == "bind"
	for o := range strings.SplitSeq(opts["o"], ",") {
		bind = bind || o == "bind" || o == "rbind"
	}
	switch t := opts["type"]; {
	case bind:
		r.bind(opts["device"], true)
	case t == "" && opts["device"] == "": // no mount, or only a size
	case !slices.Contains(volumeTypes, t):
		r.add("volume-driver", fmt.Sprintf("volume of type %q on %q", t, opts["device"]), "")
	}
}

func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func (r *run) bind(src string, rw bool) {
	src = filepath.Clean(src)
	for _, a := range r.Allow.Binds {
		if within(a, src) {
			return
		}
	}
	if !filepath.IsAbs(src) || !within(r.StackDir, src) {
		what := "host path " + src
		if b := filepath.Base(src); b == "docker.sock" || b == "podman.sock" {
			what = "the Docker socket " + src + " (root on the host)"
		}
		r.add("bind", what+" is outside the stack directory", "binds: ["+src+"]")
		return
	}
	if !resolvesToItself(r.StackDir, src) {
		r.add("bind-symlink", src+" goes through a symlink (or the stack directory is missing); bind the real path", "")
		return
	}
	// A container that can write a directory can swap anything below it for a symlink,
	// and Docker follows it the next time the inner bind is mounted.
	if r.binds == nil {
		binds, err := r.Owners.Binds(r.ctx)
		if err != nil && r.err == nil {
			r.err = err
		}
		r.binds = &binds
	}
	for _, b := range *r.binds {
		b.Source = filepath.Clean(b.Source)
		if b.Source == src {
			continue
		}
		if b.RW && within(b.Source, src) {
			r.add("bind-nested", src+" is inside "+b.Source+", which container "+b.Container+" can write; use sibling directories", "")
		} else if rw && within(src, b.Source) {
			r.add("bind-nested", src+" contains "+b.Source+" (mounted by "+b.Container+") and would be writable; mount it read-only or use sibling directories", "")
		}
	}
}

// resolvesToItself reports whether p, or its deepest existing ancestor, has no symlink below dir.
// Docker creates a missing source itself, as a plain directory.
func resolvesToItself(dir, p string) bool {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for a := p; within(dir, a); a = filepath.Dir(a) {
		if _, err := os.Lstat(a); err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(a)
		rel, _ := filepath.Rel(dir, a)
		return err == nil && real == filepath.Join(realDir, rel)
	}
	return false
}

// VolumeCreate checks a volume create request.
func (c Check) VolumeCreate(ctx context.Context, req volume.CreateRequest) ([]Violation, error) {
	r := &run{Check: c, ctx: ctx}
	r.label(req.Labels)
	r.volumeDriver(req.Driver, req.DriverOpts)
	return r.vs, r.err
}

// NetworkCreate checks a network create request.
func (c Check) NetworkCreate(req network.CreateRequest) []Violation {
	r := &run{Check: c}
	r.label(req.Labels)
	if d := req.Driver; d != "" && d != "bridge" && !slices.Contains(c.Allow.NetworkDrivers, d) {
		r.add("network-driver", "network driver "+d, "network_drivers: ["+d+"]")
	}
	return r.vs
}

// rootRules are the grants that make a shell in the container a shell on the host.
var rootRules = []string{"privileged", "cap-add", "device", "host-namespace", "security-opt", "runtime", "bind"}

// Exec checks a shell into an existing container of the stack, given its inspected config.
func (c Check) Exec(ctx context.Context, cfg *container.Config, hc *container.HostConfig, privileged bool) ([]Violation, error) {
	r := &run{Check: c, ctx: ctx}
	if privileged && !c.Allow.Privileged {
		r.add("privileged", "privileged exec", "privileged: true")
	}
	if !c.Allow.Exec {
		base := c
		base.Allow = Allow{}
		vs, err := base.Container(ctx, cfg, hc, nil)
		if err != nil {
			return nil, err
		}
		var granted []string
		for _, v := range vs {
			if slices.Contains(rootRules, v.Rule) && !slices.Contains(granted, v.Rule) {
				granted = append(granted, v.Rule)
			}
		}
		if len(granted) > 0 {
			r.add("exec", "the container holds rights from policy.yaml ("+strings.Join(granted, ", ")+"); a shell in it is a shell on the host", "exec: true")
		}
	}
	return r.vs, r.err
}
