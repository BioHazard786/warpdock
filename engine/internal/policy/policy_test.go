package policy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
)

// fakeOwners: name -> owning stack ("" = exists but belongs to no stack).
type fakeOwners struct {
	containers, volumes, networks map[string]string
	binds                         []Bind
}

func (f fakeOwners) Owner(_ context.Context, kind, name string) (string, bool, error) {
	m := map[string]map[string]string{"container": f.containers, "volume": f.volumes, "network": f.networks}[kind]
	s, ok := m[name]
	return s, ok, nil
}

func (f fakeOwners) Binds(context.Context) ([]Bind, error) { return f.binds, nil }

func rules(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Rule)
	}
	return out
}

func newCheck(t *testing.T, allow Allow, o fakeOwners) Check {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "app", "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Check{Stack: "app", StackDir: filepath.Join(root, "app"), Allow: allow, Owners: o}
}

func cfg() *container.Config {
	return &container.Config{Labels: map[string]string{ProjectLabel: "app"}}
}

func TestContainer(t *testing.T) {
	o := fakeOwners{
		containers: map[string]string{"app-db-1": "app", "other-db-1": "other"},
		volumes:    map[string]string{"app_data": "app", "other_data": "other", "manual": ""},
		networks:   map[string]string{"app_default": "app", "proxy": ""},
	}
	cases := []struct {
		name string
		hc   func(dir string) *container.HostConfig
		nc   *network.NetworkingConfig
		want []string
	}{
		{"plain", func(string) *container.HostConfig { return &container.HostConfig{} }, nil, nil},
		{"bind inside stack", func(d string) *container.HostConfig {
			return &container.HostConfig{Binds: []string{d + "/data:/data:rw"}}
		}, nil, nil},
		{"named volume of own stack", func(string) *container.HostConfig {
			return &container.HostConfig{Binds: []string{"app_data:/data"}}
		}, nil, nil},
		{"volume that does not exist yet", func(string) *container.HostConfig {
			return &container.HostConfig{Binds: []string{"fresh:/data"}}
		}, nil, nil},
		{"root bind", func(string) *container.HostConfig { return &container.HostConfig{Binds: []string{"/:/host"}} }, nil, []string{"bind"}},
		{"docker socket mount", func(string) *container.HostConfig {
			return &container.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeBind, Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"}}}
		}, nil, []string{"bind"}},
		{"dotdot escapes stack dir", func(d string) *container.HostConfig {
			return &container.HostConfig{Binds: []string{d + "/../other:/x"}}
		}, nil, []string{"bind"}},
		{"privileged", func(string) *container.HostConfig { return &container.HostConfig{Privileged: true} }, nil, []string{"privileged"}},
		{"cap_add", func(string) *container.HostConfig { return &container.HostConfig{CapAdd: []string{"SYS_ADMIN"}} }, nil, []string{"cap-add"}},
		{"device", func(string) *container.HostConfig {
			return &container.HostConfig{Resources: container.Resources{Devices: []container.DeviceMapping{{PathOnHost: "/dev/sda"}}}}
		}, nil, []string{"device"}},
		{"device cgroup rule", func(string) *container.HostConfig {
			return &container.HostConfig{Resources: container.Resources{DeviceCgroupRules: []string{"c *:* rwm"}}}
		}, nil, []string{"device"}},
		{"gpu", func(string) *container.HostConfig {
			return &container.HostConfig{Resources: container.Resources{DeviceRequests: []container.DeviceRequest{{Count: -1}}}}
		}, nil, []string{"gpu"}},
		{"host namespaces", func(string) *container.HostConfig {
			return &container.HostConfig{NetworkMode: "host", PidMode: "host", IpcMode: "host", UTSMode: "host", UsernsMode: "host", CgroupnsMode: "host"}
		}, nil, []string{"host-namespace", "host-namespace", "host-namespace", "host-namespace", "host-namespace", "host-namespace"}},
		{"namespace of own container", func(string) *container.HostConfig {
			return &container.HostConfig{NetworkMode: "container:app-db-1"}
		}, nil, nil},
		{"namespace of another stack", func(string) *container.HostConfig {
			return &container.HostConfig{NetworkMode: "container:other-db-1", PidMode: "container:other-db-1"}
		}, nil, []string{"shared-namespace", "shared-namespace"}},
		{"seccomp unconfined", func(string) *container.HostConfig {
			return &container.HostConfig{SecurityOpt: []string{"seccomp=unconfined", "no-new-privileges:true"}}
		}, nil, []string{"security-opt"}},
		{"systempaths unconfined", func(string) *container.HostConfig {
			return &container.HostConfig{MaskedPaths: []string{}}
		}, nil, []string{"security-opt"}},
		{"runtime", func(string) *container.HostConfig { return &container.HostConfig{Runtime: "nvidia"} }, nil, []string{"runtime"}},
		{"volumes_from another stack", func(string) *container.HostConfig {
			return &container.HostConfig{VolumesFrom: []string{"other-db-1:ro"}}
		}, nil, []string{"volumes-from"}},
		{"volume of another stack", func(string) *container.HostConfig {
			return &container.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: "other_data"}}}
		}, nil, []string{"volume-foreign"}},
		{"volume made by hand", func(string) *container.HostConfig {
			return &container.HostConfig{Binds: []string{"manual:/x"}}
		}, nil, []string{"volume-foreign"}},
		{"inline local-driver bind volume", func(string) *container.HostConfig {
			return &container.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: "sneaky", VolumeOptions: &mount.VolumeOptions{
				DriverConfig: &mount.Driver{Name: "local", Options: map[string]string{"type": "none", "o": "bind", "device": "/etc"}},
			}}}}
		}, nil, []string{"bind"}},
		{"mount type outside the allowlist", func(string) *container.HostConfig {
			return &container.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeNamedPipe, Source: "x"}}}
		}, nil, []string{"mount-type"}},
		{"own and external networks", func(string) *container.HostConfig {
			return &container.HostConfig{NetworkMode: "app_default"}
		}, &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{"app_default": {}, "proxy": {}}}, []string{"network-foreign"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCheck(t, Allow{}, o)
			vs, err := c.Container(context.Background(), cfg(), tc.hc(c.StackDir), tc.nc)
			if err != nil {
				t.Fatal(err)
			}
			if got := rules(vs); !slices.Equal(got, tc.want) {
				t.Fatalf("rules = %v, want %v (%v)", got, tc.want, vs)
			}
		})
	}
}

func TestContainerOfAnotherProject(t *testing.T) {
	c := newCheck(t, Allow{}, fakeOwners{})
	vs, _ := c.Container(context.Background(), &container.Config{Labels: map[string]string{ProjectLabel: "other"}}, &container.HostConfig{}, nil)
	if !slices.Equal(rules(vs), []string{"label-project"}) {
		t.Fatalf("got %v", vs)
	}
}

func TestExceptionsAllowAndViolationsSayHow(t *testing.T) {
	hc := &container.HostConfig{
		Privileged:  true,
		CapAdd:      []string{"CAP_NET_ADMIN"},
		NetworkMode: "host",
		SecurityOpt: []string{"apparmor=unconfined"},
		Runtime:     "nvidia",
		Binds:       []string{"/var/run/docker.sock:/var/run/docker.sock", "/srv/media/movies:/movies:ro", "manual:/m"},
		Resources: container.Resources{
			Devices:        []container.DeviceMapping{{PathOnHost: "/dev/dri"}},
			DeviceRequests: []container.DeviceRequest{{Count: 1}},
		},
	}
	o := fakeOwners{volumes: map[string]string{"manual": ""}}

	vs, _ := newCheck(t, Allow{}, o).Container(context.Background(), cfg(), hc, nil)
	allow := map[string]string{}
	for _, v := range vs {
		allow[v.Rule+" "+v.Detail] = v.Allow
		if v.Allow == "" {
			t.Errorf("%s has no allow line", v.Rule)
		}
	}
	for _, want := range []string{"privileged: true", "cap_add: [NET_ADMIN]", "host_namespaces: [network]", `security_opt: ["apparmor=unconfined"]`, "runtimes: [nvidia]", "binds: [/var/run/docker.sock]", "binds: [/srv/media/movies]", "volumes: [manual]", "devices: [/dev/dri]", "gpus: true"} {
		found := false
		for _, a := range allow {
			found = found || a == want
		}
		if !found {
			t.Errorf("no violation suggests %q; got %v", want, allow)
		}
	}
	if !strings.Contains(strings.Join(details(vs), " "), "root on the host") {
		t.Errorf("the Docker socket is not called out: %v", details(vs))
	}

	granted := Allow{
		Privileged: true, CapAdd: []string{"NET_ADMIN"}, HostNamespaces: []string{"network"},
		SecurityOpt: []string{"apparmor=unconfined"}, Runtimes: []string{"nvidia"},
		Binds: []string{"/var/run/docker.sock", "/srv/media"}, Volumes: []string{"manual"},
		Devices: []string{"/dev/dri"}, GPUs: true,
	}
	vs, _ = newCheck(t, granted, o).Container(context.Background(), cfg(), hc, nil)
	if len(vs) != 0 {
		t.Fatalf("exceptions did not apply: %v", vs)
	}
}

func details(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Detail)
	}
	return out
}

func TestBindSafety(t *testing.T) {
	c := newCheck(t, Allow{}, fakeOwners{})
	if err := os.Symlink("/", filepath.Join(c.StackDir, "root")); err != nil {
		t.Fatal(err)
	}
	check := func(c Check, binds ...string) []string {
		t.Helper()
		vs, err := c.Container(context.Background(), cfg(), &container.HostConfig{Binds: binds}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return rules(vs)
	}
	if got := check(c, c.StackDir+"/root:/host"); !slices.Equal(got, []string{"bind-symlink"}) {
		t.Errorf("symlink to / : %v", got)
	}
	if got := check(c, c.StackDir+"/root/etc:/etc"); !slices.Equal(got, []string{"bind-symlink"}) {
		t.Errorf("path through a symlink: %v", got)
	}
	if got := check(c, c.StackDir+"/not/yet/there:/x"); got != nil {
		t.Errorf("missing source inside the stack is fine (Docker creates it): %v", got)
	}

	// Another container can write data/; a source below it could be swapped for a symlink.
	c.Owners = fakeOwners{binds: []Bind{{Container: "app-a-1", Source: c.StackDir + "/data", RW: true}}}
	if got := check(c, c.StackDir+"/data/sub:/x:ro"); !slices.Equal(got, []string{"bind-nested"}) {
		t.Errorf("below a writable bind: %v", got)
	}
	if got := check(c, c.StackDir+"/data:/x"); got != nil {
		t.Errorf("sharing the same directory is fine: %v", got)
	}
	// This container could write the parent of another container's source.
	c.Owners = fakeOwners{binds: []Bind{{Container: "app-a-1", Source: c.StackDir + "/data/sub", RW: false}}}
	if got := check(c, c.StackDir+":/stack"); !slices.Equal(got, []string{"bind-nested"}) {
		t.Errorf("writable parent of another bind: %v", got)
	}
	if got := check(c, c.StackDir+":/stack:ro"); got != nil {
		t.Errorf("read-only parent is fine: %v", got)
	}
}

func TestVolumeCreate(t *testing.T) {
	c := newCheck(t, Allow{}, fakeOwners{})
	own := map[string]string{ProjectLabel: "app"}
	cases := []struct {
		name string
		req  volume.CreateRequest
		want []string
	}{
		{"plain", volume.CreateRequest{Name: "app_data", Labels: own}, nil},
		{"nfs", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "nfs", "o": "addr=10.0.0.2,rw", "device": ":/export"}}, nil},
		{"bind to host path", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "none", "o": "bind", "device": "/"}}, []string{"bind"}},
		{"rbind hidden in options", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "ext4", "o": "ro,rbind", "device": "/etc"}}, []string{"bind"}},
		{"bind inside the stack", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "none", "o": "bind", "device": c.StackDir + "/data"}}, nil},
		{"tmpfs", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "tmpfs", "o": "size=64m", "device": "tmpfs"}}, nil},
		{"size only", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"size": "1G"}}, nil},
		{"the host's disk", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "ext4", "device": "/dev/sda1"}}, []string{"volume-driver"}},
		{"overlay over a host directory", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "overlay", "o": "lowerdir=/etc:/usr", "device": "overlay"}}, []string{"volume-driver"}},
		{"the host's proc", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"type": "proc", "device": "proc"}}, []string{"volume-driver"}},
		{"device without a type", volume.CreateRequest{Labels: own, DriverOpts: map[string]string{"device": "/dev/sda1"}}, []string{"volume-driver"}},
		{"plugin driver", volume.CreateRequest{Labels: own, Driver: "rclone"}, []string{"volume-driver"}},
		{"another project", volume.CreateRequest{Labels: map[string]string{ProjectLabel: "x"}}, []string{"label-project"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vs, err := c.VolumeCreate(context.Background(), tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if got := rules(vs); !slices.Equal(got, tc.want) {
				t.Fatalf("rules = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNetworkCreate(t *testing.T) {
	c := newCheck(t, Allow{}, fakeOwners{})
	own := map[string]string{ProjectLabel: "app"}
	if vs := c.NetworkCreate(network.CreateRequest{Name: "app_default", Labels: own}); vs != nil {
		t.Errorf("bridge: %v", vs)
	}
	if vs := c.NetworkCreate(network.CreateRequest{Driver: "macvlan", Labels: own}); !slices.Equal(rules(vs), []string{"network-driver"}) || vs[0].Allow != "network_drivers: [macvlan]" {
		t.Errorf("macvlan: %v", vs)
	}
	c.Allow.NetworkDrivers = []string{"macvlan"}
	if vs := c.NetworkCreate(network.CreateRequest{Driver: "macvlan", Labels: own}); vs != nil {
		t.Errorf("allowed macvlan: %v", vs)
	}
	if vs := c.NetworkCreate(network.CreateRequest{Labels: nil}); !slices.Equal(rules(vs), []string{"label-project"}) {
		t.Errorf("unlabelled: %v", vs)
	}
}

func TestExec(t *testing.T) {
	c := newCheck(t, Allow{Privileged: true}, fakeOwners{})
	plain := &container.HostConfig{}
	if vs, _ := c.Exec(context.Background(), cfg(), plain, false); vs != nil {
		t.Errorf("plain container: %v", vs)
	}
	// Privileged by exception: a shell in it is a shell on the host.
	if vs, _ := c.Exec(context.Background(), cfg(), &container.HostConfig{Privileged: true}, false); !slices.Equal(rules(vs), []string{"exec"}) || vs[0].Allow != "exec: true" {
		t.Errorf("privileged container: %v", vs)
	}
	c.Allow.Privileged = false
	if vs, _ := c.Exec(context.Background(), cfg(), plain, true); !slices.Equal(rules(vs), []string{"privileged"}) {
		t.Errorf("privileged exec: %v", vs)
	}
	c.Allow = Allow{Privileged: true, Exec: true}
	if vs, _ := c.Exec(context.Background(), cfg(), &container.HostConfig{Privileged: true}, true); vs != nil {
		t.Errorf("allowed: %v", vs)
	}
}

func TestParse(t *testing.T) {
	f, err := Parse([]byte("stacks:\n  traefik:\n    binds: [/var/run/docker.sock]\n"))
	if err != nil || f.Mode != "manage" || f.Stacks["traefik"].Binds[0] != "/var/run/docker.sock" {
		t.Fatalf("got %+v, %v", f, err)
	}
	for name, bad := range map[string]string{
		"typo must not weaken silently": "stacks:\n  x:\n    privilegd: true\n",
		"unknown mode":                  "mode: yolo\n",
		"relative bind":                 "stacks:\n  x:\n    binds: [data]\n",
		"bad stack name":                "stacks:\n  ../x: {}\n",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if f, err := Parse(nil); err != nil || f.Mode != "manage" || f.ReadOnly() {
		t.Errorf("empty file: %+v %v", f, err)
	}
	if f, _ := Parse([]byte("mode: read-only\n")); !f.ReadOnly() {
		t.Error("read-only mode")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if f, err := Load(filepath.Join(dir, "missing.yaml")); err != nil || f.Mode != "manage" {
		t.Fatalf("missing file must mean the strict default: %+v %v", f, err)
	}
	p := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(p, []byte("mode: read-only\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Error("a world-writable policy was accepted")
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if f, err := Load(p); err != nil || !f.ReadOnly() {
		t.Errorf("got %+v %v", f, err)
	}
}

func TestElevated(t *testing.T) {
	f, err := Parse([]byte("stacks:\n  none: {}\n  host:\n    binds: [/srv]\n  shell:\n    exec: true\n  skips:\n    skip_snapshot: [/srv]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for stack, want := range map[string]bool{"host": true, "shell": true, "none": false, "skips": false, "absent": false} {
		if got := f.Elevated(stack); got != want {
			t.Errorf("Elevated(%q) = %v, want %v", stack, got, want)
		}
	}
}
