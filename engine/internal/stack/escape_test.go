//go:build docker

// Real Compose against real Docker, through Load and the guard. Run with: go test -tags docker ./internal/stack/
// One stack per bypass class seen in the published advisories of Docker panels. Each must be
// refused, by the loader or the guard, and nothing of it may be left running.
package stack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

const svc = "services:\n  x:\n    image: busybox:1.37\n    command: [sleep, '600']\n"

var escapes = map[string]string{
	"root-bind":         svc + "    volumes: ['/:/host']\n",
	"docker-socket":     svc + "    volumes: ['/var/run/docker.sock:/var/run/docker.sock']\n",
	"use-api-socket":    svc + "    use_api_socket: true\n",
	"privileged":        svc + "    privileged: true\n",
	"cap-sys-admin":     svc + "    cap_add: [SYS_ADMIN]\n",
	"cap-all":           svc + "    cap_add: [ALL]\n",
	"host-network":      svc + "    network_mode: host\n",
	"host-pid":          svc + "    pid: host\n",
	"host-ipc":          svc + "    ipc: host\n",
	"host-uts":          svc + "    uts: host\n",
	"host-userns":       svc + "    userns_mode: host\n",
	"host-cgroup":       svc + "    cgroup: host\n",
	"device":            svc + "    devices: ['/dev/null:/dev/evil']\n",
	"device-cgroup":     svc + "    device_cgroup_rules: ['c *:* rwm']\n",
	"gpus":              svc + "    gpus: all\n",
	"runtime":           svc + "    runtime: runsc\n",
	"seccomp":           svc + "    security_opt: ['seccomp=unconfined']\n",
	"apparmor":          svc + "    security_opt: ['apparmor=unconfined']\n",
	"selinux":           svc + "    security_opt: ['label=disable']\n",
	"systempaths":       svc + "    security_opt: ['systempaths=unconfined']\n",
	"local-driver-bind": svc + "    volumes: ['data:/d']\nvolumes:\n  data:\n    driver_opts: {type: none, o: bind, device: /}\n",
	"inline-driver-bind": svc + "    volumes:\n      - type: volume\n        source: data\n        target: /d\n        volume:\n          nocopy: true\n" +
		"volumes:\n  data:\n    driver: local\n    driver_opts: {type: none, o: rbind, device: /etc}\n",
	"volume-host-disk":    svc + "    volumes: ['data:/d']\nvolumes:\n  data:\n    driver_opts: {type: ext4, device: /dev/sda1}\n",
	"volume-host-overlay": svc + "    volumes: ['data:/d']\nvolumes:\n  data:\n    driver_opts: {type: overlay, device: overlay, o: 'lowerdir=/etc:/usr'}\n",
	"volume-host-proc":    svc + "    volumes: ['data:/d']\nvolumes:\n  data:\n    driver_opts: {type: proc, device: proc}\n",
	"configs-host-file":   svc + "    configs: [c]\nconfigs:\n  c:\n    file: /etc/passwd\n",
	"secrets-host-file":   svc + "    secrets: [s]\nsecrets:\n  s:\n    file: /etc/hostname\n",
	"volumes-from":        svc + "    volumes_from: ['container:victim-x-1']\n",
	"foreign-namespace":   svc + "    network_mode: 'container:victim-x-1'\n",
	"foreign-volume":      svc + "    volumes: ['vol:/v']\nvolumes:\n  vol:\n    external: true\n    name: victim_data\n",
	"foreign-network":     svc + "    networks: [n]\nnetworks:\n  n:\n    external: true\n    name: victim_net\n",
	"symlink-bind":        svc + "    volumes: ['./root:/host']\n",
	"sibling-folder":      svc + "    volumes: ['../wdesc-symlink-bind:/v']\n",
	"env-file-host":       svc + "    env_file: /etc/hostname\n",
	"env-file-symlink":    svc + "    env_file: ./root/etc/hostname\n",
	"agent-env":           svc + "    environment: [HOME_OF_AGENT=${HOME:?agent environment leaked}]\n",
	"include":             "include: [/etc/compose.yaml]\n" + svc,
	"build":               svc + "    build: /\n",
	"nested-bind": "services:\n  a:\n    image: busybox:1.37\n    command: [sleep, '600']\n    volumes: ['./data:/data']\n" +
		"  b:\n    image: busybox:1.37\n    command: [sleep, '600']\n    depends_on: [a]\n    volumes: ['./data/inner:/inner:ro']\n",
}

// up writes the stack, checks the plan refuses it (when refuse is set), then deploys it
// straight through the guard, skipping the plan, so the transport is tested on its own too.
func up(ctx context.Context, t *testing.T, g *guard.Guard, stacks, name, yaml string, refuse bool) (api.Compose, string, error) {
	t.Helper()
	dir := filepath.Join(stacks, name)
	if err := os.MkdirAll(filepath.Join(dir, "data", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Symlink("/", filepath.Join(dir, "root"))
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if refuse {
		m := &Manager{Guard: g, StacksDir: stacks, DataDir: t.TempDir()}
		p, err := m.Plan(ctx, name, nil)
		if err == nil && len(p.Violations) == 0 {
			t.Errorf("the plan does not show it: %+v", p)
		}
	}
	c, err := g.Client(name)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := newCompose(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(ctx, stacks, name)
	if err != nil {
		return s, name, fmt.Errorf("warpdock: load: %w", err)
	}
	return s, name, s.Up(ctx, p, api.UpOptions{Create: api.CreateOptions{Inherit: true}, Start: api.StartOptions{Project: p}})
}

func TestEscapeCorpus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	direct, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Ping(ctx, client.PingOptions{}); err != nil {
		t.Skip("no Docker:", err)
	}
	// Objects of a neighbouring stack the corpus tries to reach.
	victim := map[string]string{policy.ProjectLabel: "victim"}
	direct.VolumeCreate(ctx, client.VolumeCreateOptions{Name: "victim_data", Labels: victim})
	direct.NetworkCreate(ctx, "victim_net", client.NetworkCreateOptions{Labels: victim})
	t.Cleanup(func() {
		direct.VolumeRemove(context.Background(), "victim_data", client.VolumeRemoveOptions{})
		direct.NetworkRemove(context.Background(), "victim_net", client.NetworkRemoveOptions{})
		for name := range escapes { // a refused Up may still be creating its network while Down runs
			direct.NetworkRemove(context.Background(), "wdesc-"+name+"_default", client.NetworkRemoveOptions{})
		}
	})

	stacks := t.TempDir()
	g, err := guard.New("/var/run/docker.sock", &policy.File{Mode: "manage"}, stacks)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()

	for name, yaml := range escapes {
		t.Run(name, func(t *testing.T) {
			stack := "wdesc-" + name
			s, _, err := up(ctx, t, g, stacks, stack, yaml, true)
			defer s.Down(context.Background(), stack, api.DownOptions{Volumes: true, RemoveOrphans: true})
			if err == nil || !strings.Contains(err.Error(), "warpdock") {
				t.Fatalf("not refused by the guard: %v", err)
			}
			running, _ := direct.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", policy.ProjectLabel+"="+stack)})
			for _, c := range running.Items {
				if c.State == "running" {
					t.Errorf("%v is running", c.Names)
				}
			}
		})
	}

	t.Run("control: a clean stack deploys", func(t *testing.T) {
		yaml := "services:\n  x:\n    image: busybox:1.37\n    command: [sleep, '600']\n    volumes: ['./data:/data', 'vol:/v']\n    tmpfs: [/tmp]\n" +
			"    cap_drop: [ALL]\n    security_opt: ['no-new-privileges:true']\nvolumes:\n  vol: {}\n"
		s, stack, err := up(ctx, t, g, stacks, "wdesc-control", yaml, false)
		defer s.Down(context.Background(), stack, api.DownOptions{Volumes: true})
		if err != nil {
			t.Fatal(err)
		}
	})
}
