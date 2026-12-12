//go:build docker

package stack

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// registry runs a throwaway registry on a free port and returns its address.
func registry(t *testing.T) string {
	t.Helper()
	// -v: the registry keeps its blobs in an anonymous volume, left behind otherwise.
	exec.Command("docker", "rm", "-fv", "wd-registry").Run()
	sh(t, "run", "-d", "--name", "wd-registry", "-p", "127.0.0.1::5000", "registry:2")
	t.Cleanup(func() { exec.Command("docker", "rm", "-fv", "wd-registry").Run() })
	addr := strings.TrimSpace(sh(t, "port", "wd-registry", "5000/tcp"))
	t.Cleanup(func() { // untag by name: an image that also has another tag stays
		out, _ := exec.Command("docker", "images", "--format", "{{.Repository}}:{{.Tag}}", "--filter", "reference="+addr+"/*/*").Output()
		if refs := strings.Fields(string(out)); len(refs) > 0 {
			exec.Command("docker", append([]string{"rmi"}, refs...)...).Run()
		}
	})
	for range 50 {
		if exec.Command("docker", "run", "--rm", "--network", "host", "busybox:1.37", "wget", "-q", "-O-", "http://"+addr+"/v2/").Run() == nil {
			return addr
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the registry never came up")
	return ""
}

// publish makes the registry's tag name a new image made from base, as a release does, and leaves
// the host's own tag as it was. The image is committed rather than retagged: pushing one platform
// of a multi-platform image would leave the host with another digest than the registry's.
func publish(t *testing.T, base, ref string) {
	t.Helper()
	was, err := exec.Command("docker", "image", "inspect", "-f", "{{.Id}}", ref).Output()
	exec.Command("docker", "rm", "-f", "wd-publish").Run()
	sh(t, "create", "--name", "wd-publish", base)
	sh(t, "commit", "wd-publish", ref)
	sh(t, "rm", "wd-publish")
	sh(t, "push", "-q", ref)
	if err != nil {
		sh(t, "rmi", ref)
	} else {
		sh(t, "tag", strings.TrimSpace(string(was)), ref)
	}
}

// An image no registry has (built on this host) fails its own lookup, not the stack's check.
func TestCheckSurvivesAnImageNoRegistryHas(t *testing.T) {
	sh(t, "pull", "-q", "busybox:1.36")
	sh(t, "pull", "-q", "busybox:1.37")
	addr := registry(t)
	ref, local := addr+"/wd/other:latest", addr+"/wd/never-pushed:latest"
	t.Cleanup(func() { exec.Command("docker", "rmi", "-f", ref, local).Run() })
	publish(t, "busybox:1.36", ref)
	sh(t, "tag", "busybox:1.37", local)
	m := newManager(t)
	// "a" sorts first: its failure must not stop "b" from being looked up.
	deploy(t, m, "wd-app", "services:\n  a:\n    image: "+local+"\n    command: [sleep, '600']\n  b:\n    image: "+ref+"\n    command: [sleep, '600']\n")
	publish(t, "busybox:1.37", ref)
	u, err := m.Check(context.Background(), "wd-app")
	if err != nil || !strings.Contains(u.Error, "never-pushed") || !strings.Contains(u.Error, "pull_policy: never") {
		t.Fatalf("the failed lookup is not reported: %+v %v", u, err)
	}
	if len(u.Updates) != 1 || u.Updates[0].Service != "b" {
		t.Errorf("the other service's update is missing: %+v", u.Updates)
	}
}

func TestUpdates(t *testing.T) {
	for _, img := range []string{"busybox:1.36", "busybox:1.37", "hello-world:latest"} {
		sh(t, "pull", "-q", img)
	}
	addr := registry(t)
	ref := addr + "/wd/app:latest"
	t.Cleanup(func() { exec.Command("docker", "rmi", "-f", ref).Run() })
	publish(t, "busybox:1.36", ref)

	m := newManager(t)
	ctx := context.Background()
	compose := "services:\n  app:\n    image: " + ref + "\n    command: [sleep, '600']\n    volumes: [data:/data]\nvolumes:\n  data: {}\n"
	deploy(t, m, "wd-app", compose)
	id := func() string { return sh(t, "inspect", "-f", "{{.Image}}", "wd-app-app-1") }
	old := id()
	if u, err := m.Check(ctx, "wd-app"); err != nil || u.Error != "" || len(u.Updates) != 0 {
		t.Fatalf("nothing new yet: %+v %v", u, err)
	}

	// A good release: checked, pulled (nothing restarts), planned, deployed.
	publish(t, "busybox:1.37", ref)
	u, err := m.Check(ctx, "wd-app")
	if err != nil || len(u.Updates) != 1 || u.Updates[0].Service != "app" || u.Updates[0].Held || u.Updates[0].Since.IsZero() {
		t.Fatalf("check: %+v %v", u, err)
	}
	if err := m.Pull(ctx, "wd-app", []string{"app"}); err != nil {
		t.Fatal(err)
	}
	if id() != old {
		t.Fatal("pulling restarted the service")
	}
	// The running image keeps a name, so a rollback can point the tag back and no prune takes it.
	if tags := sh(t, "image", "inspect", "-f", "{{join .RepoTags \" \"}}", old); !strings.Contains(tags, "/wd/app:warpdock-") {
		t.Errorf("the old image lost its name: %q", tags)
	}
	p, err := m.Plan(ctx, "wd-app", nil)
	if err != nil || p.Drift || len(p.Recreate) != 1 || len(p.Changes) != 1 || !strings.Contains(p.Changes[0].Details[0], "new version") {
		t.Fatalf("plan after the pull: %+v %v", p, err)
	}
	// The tag moves again between plan and deploy: refused.
	pulled := sh(t, "image", "inspect", "-f", "{{.Id}}", ref)
	sh(t, "tag", old, ref)
	if _, err := m.Deploy(ctx, "wd-app", nil, p.Hash, DeployOptions{}); !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("deployed a plan whose image moved: %v", err)
	}
	sh(t, "tag", pulled, ref)
	if r := deploy(t, m, "wd-app", compose); r.Outcome != "deployed" {
		t.Fatalf("update: %+v", r)
	}
	good := id()
	if good == old {
		t.Fatal("the update did not change the image")
	}

	// A bad release, installed by auto-update: rolled back, the tag points back, and it is held.
	publish(t, "hello-world:latest", ref) // no shell: the service cannot start
	if _, err := m.changeUpdates("wd-app", func(u *Updates) { u.Policy = UpdatePolicy{Auto: true, Window: "00:00-23:59", MinAge: "0s"} }); err != nil {
		t.Fatal(err)
	}
	run := m.autoUpdate(ctx, "wd-app", time.Now())
	if run.Outcome != "rolled-back" || run.Deploy == "" {
		t.Fatalf("auto-update: %+v", run)
	}
	if id() != good {
		t.Error("the rollback did not bring back the good image")
	}
	if got := sh(t, "image", "inspect", "-f", "{{.Id}}", ref); got != good {
		t.Errorf("the tag still names the bad image: %s", got)
	}
	if p, err := m.Plan(ctx, "wd-app", nil); err != nil || p.Drift || len(p.Recreate) != 0 {
		t.Errorf("after the rollback the stack drifts: %+v %v", p, err)
	}
	u, _ = m.Check(ctx, "wd-app")
	if len(u.Updates) != 1 || !u.Updates[0].Held {
		t.Fatalf("the bad release is not held: %+v", u)
	}
	if run := m.autoUpdate(ctx, "wd-app", time.Now()); run.Outcome != "nothing" {
		t.Errorf("a held release was tried again: %+v", run)
	}
	h, _ := m.History("wd-app")
	if h[0].Trigger != "update" || h[0].By != "auto-update" || h[0].Outcome != "rolled-back" {
		t.Errorf("history: %+v", h[0])
	}

	// A deploy hook means what CI just pushed: held or not, it is pulled and proposed.
	if err := m.Hook(ctx, "wd-app", "propose"); err != nil {
		t.Fatal(err)
	}
	ps, _ := m.Proposals("wd-app")
	if len(ps) != 1 || ps[0].Source != "hook" || ps[0].Pulled["app"] == "" || len(ps[0].Files) != 0 {
		t.Fatalf("hook proposals: %+v", ps)
	}
	if id() != good {
		t.Error("a proposing hook restarted the service")
	}
	// In auto mode it deploys too, in the background; this proposal replaces the first.
	publish(t, "busybox:1.36", ref)
	if err := m.Hook(ctx, "wd-app", "auto"); err != nil {
		t.Fatal(err)
	}
	for range 300 {
		if h, _ = m.History("wd-app"); h[0].Trigger == "hook" && h[0].Outcome != "" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if h[0].Trigger != "hook" || h[0].Outcome != "deployed" || id() == good {
		t.Fatalf("auto hook: %+v", h[0])
	}
	if ps, _ := m.Proposals("wd-app"); len(ps) != 0 {
		t.Errorf("proposals left after the hook deployed: %+v", ps)
	}
}
