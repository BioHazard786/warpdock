//go:build docker

package stack

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// A plan happens before anything exists: images the host does not have yet (v0.1.0 refused those)
// and dependencies that have not run (it waited for them forever).
func TestPlanBeforeAnythingExists(t *testing.T) {
	const absent = "busybox:1.35"
	exec.Command("docker", "rmi", absent).Run()
	t.Cleanup(func() { exec.Command("docker", "rmi", absent).Run() })
	m := newManager(t)
	for _, c := range [][2]string{
		{"missing image", "services:\n  app:\n    image: " + absent + "\n"},
		{"missing image with a volume", "services:\n  app:\n    image: " + absent + "\n    volumes: [data:/data]\nvolumes:\n  data: {}\n"},
		{"healthy dependency", "services:\n  db:\n    image: busybox:1.37\n    command: [sleep, '60']\n    healthcheck: {test: ['CMD', 'true']}\n  app:\n    image: busybox:1.37\n    command: [sleep, '60']\n    depends_on: {db: {condition: service_healthy}}\n"},
		{"completed dependency", "services:\n  init:\n    image: busybox:1.37\n    command: ['true']\n  app:\n    image: busybox:1.37\n    command: [sleep, '60']\n    depends_on: {init: {condition: service_completed_successfully}}\n"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		p, err := m.Plan(ctx, "wd-app", proposal(c[1]))
		cancel()
		if err != nil || len(p.Recreate) == 0 {
			t.Errorf("%s: %+v %v", c[0], p, err)
		}
	}
	// The policy still sees what a plan would create from an image that is not here.
	p, err := m.Plan(context.Background(), "wd-bad", proposal("services:\n  x:\n    image: "+absent+"\n    privileged: true\n"))
	if err != nil || len(p.Violations) != 1 {
		t.Errorf("violations: %+v %v", p, err)
	}
	// An image that cannot be had still fails the plan.
	if _, err := m.Plan(context.Background(), "wd-app", proposal("services:\n  x:\n    image: "+absent+"\n    pull_policy: never\n")); err == nil {
		t.Error("planned an image that is absent and never pulled")
	}
	// And the first deploy of a new image pulls it and goes through.
	if r := deploy(t, m, "wd-app", "services:\n  app:\n    image: "+absent+"\n    command: [sleep, '60']\n"); r.Outcome != "deployed" {
		t.Fatalf("%+v", r)
	}
}
