//go:build docker

package stack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// An image named after a secret must not reach a registry when a key plans it.
func TestKeyPlanAsksNoRegistry(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	var asked atomic.Int32
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	defer reg.Close()
	files := proposal("services:\n  app:\n    image: " + strings.TrimPrefix(reg.URL, "http://") + "/wd-hunter2secret/x:1\n")

	if _, err := m.PlanRedacted(ctx, "wd-app", files, ""); err != nil {
		t.Fatal(err)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("a key's plan made %d registry requests", n)
	}
	m.Plan(ctx, "wd-app", files) // the panel's plan does ask, so the count above means something
	if asked.Load() == 0 {
		t.Fatal("the panel's plan asked no registry: this test proves nothing")
	}
}

// Logs and rollback reasons quote secrets; keys get neither, not even the ones the failed
// version brought and the rollback removed again.
func TestKeyReadsNoSecretFromDocker(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	compose := func(extra string) string {
		return "services:\n  app:\n    image: busybox:1.37\n    command: [\"sh\", \"-c\", \"echo pw is $$P; sleep 600\"]\n    environment:\n      P: ${PASSWORD}\n" + extra
	}
	run := func(password, extra string) *Result {
		t.Helper()
		files := map[string][]byte{"compose.yaml": []byte(compose(extra)), ".env": []byte("PASSWORD=" + password + "\n")}
		p, err := m.Plan(ctx, "wd-app", files)
		if err != nil {
			t.Fatal(err)
		}
		r, err := m.Deploy(ctx, "wd-app", files, p.Hash, DeployOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := run("hunter2secret", ""); r.Outcome != "deployed" {
		t.Fatalf("v1: %+v", r)
	}
	lines, err := m.LogsTail(ctx, "wd-app", "wd-app-app-1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(lines, "\n"); !strings.Contains(got, "pw is "+Hidden) || strings.Contains(got, "hunter2secret") {
		t.Errorf("logs %q", got)
	}
	if _, err := m.LogsTail(ctx, "wd-app", "wd-other-app-1", 50); err == nil {
		t.Error("read the logs of a container outside the stack")
	}

	r := run("fresh-secret-9", "    healthcheck:\n      test: [\"CMD-SHELL\", \"echo $$P; exit 1\"]\n      interval: 1s\n      retries: 1\n")
	if r.Outcome != "rolled-back" || !strings.Contains(r.Reason, "fresh-secret-9") {
		t.Fatalf("v2 should roll back quoting its password: %+v", r)
	}
	hist, err := m.HistoryRedacted("wd-app")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(hist)
	if s := string(b); strings.Contains(s, "secret-9") || strings.Contains(s, "hunter2secret") || !strings.Contains(s, "unhealthy: "+Hidden) {
		t.Errorf("history %s", s)
	}
}
