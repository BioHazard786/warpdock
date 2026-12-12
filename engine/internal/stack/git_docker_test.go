//go:build docker

package stack

import (
	"bufio"
	"context"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// gitServer runs an SSH Git server holding one bare repository, and returns its URL.
func gitServer(t *testing.T) string {
	t.Helper()
	exec.Command("docker", "rm", "-f", "wd-gitssh").Run()
	setup := `apk add -q --no-cache openssh git && ssh-keygen -A >/dev/null &&
adduser -D -s /usr/bin/git-shell git && sed -i 's/^git:!/git:*/' /etc/shadow &&
mkdir -m 700 /home/git/.ssh && touch /home/git/.ssh/authorized_keys && chmod 600 /home/git/.ssh/authorized_keys &&
git init -q --bare -b main /home/git/repo.git && chown -R git:git /home/git &&
git config --global user.name Ada && git config --global user.email ada@example.com && git config --global safe.directory "*" &&
git init -q -b main /work && exec /usr/sbin/sshd -D -e`
	sh(t, "run", "-d", "--name", "wd-gitssh", "-p", "127.0.0.1::22", "alpine:3.20", "sh", "-c", setup)
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "wd-gitssh").Run() })
	addr := sh(t, "port", "wd-gitssh", "22/tcp")
	waitSSH(t, addr)
	return "ssh://git@" + addr + "/home/git/repo.git"
}

// waitSSH waits for the server's banner: Docker's port forward accepts before sshd listens.
func waitSSH(t *testing.T, addr string) {
	t.Helper()
	for range 300 {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.SetReadDeadline(time.Now().Add(time.Second))
			line, _ := bufio.NewReader(c).ReadString('\n')
			c.Close()
			if strings.HasPrefix(line, "SSH-") {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the SSH server never came up")
}

func push(t *testing.T, compose, msg string) {
	t.Helper()
	sh(t, "exec", "wd-gitssh", "sh", "-c", `cd /work && printf '%s' "$1" > compose.yaml && git add -A && git commit -qm "$2" &&
git push -qf /home/git/repo.git main && chown -R git:git /home/git/repo.git`, "sh", compose, msg)
}

// A Git stack over SSH: the host's deploy key is let in, a pushed commit deploys by itself, and
// a server whose host key changed is refused.
func TestGitDeploysOverSSH(t *testing.T) {
	// An image the host lacks: the deploy pulls it.
	const image = "busybox:1.35"
	exec.Command("docker", "rmi", image).Run()
	t.Cleanup(func() { exec.Command("docker", "rmi", image).Run() })
	url := gitServer(t)
	compose := "services:\n  app:\n    image: " + image + "\n    command: [sleep, '600']\n"
	push(t, compose, "first")

	m := newManager(t)
	ctx := context.Background()
	st, err := m.GitLink("wd-app", GitSource{URL: url, Branch: "main", Mode: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	// Without the deploy key the server turns the host away, and says so.
	if _, err := m.GitCheck(ctx, "wd-app", false); err == nil {
		t.Fatal("fetched without the deploy key")
	}
	sh(t, "exec", "wd-gitssh", "sh", "-c", `printf '%s\n' "$1" > /home/git/.ssh/authorized_keys`, "sh", st.PublicKey)
	if st, err = m.GitCheck(ctx, "wd-app", false); err != nil || st.HostKey == "" || st.Error != "" {
		t.Fatalf("check: %+v %v", st, err)
	}
	var h []Entry
	for range 600 {
		if h, _ = m.History("wd-app"); len(h) > 0 && h[0].Outcome != "" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(h) == 0 || h[0].Trigger != "git" || h[0].Outcome != "deployed" || h[0].Message != "first" || h[0].Commit != st.Seen {
		t.Fatalf("history: %+v", h)
	}
	if got := sh(t, "inspect", "-f", "{{.State.Status}}", "wd-app-app-1"); got != "running" {
		t.Errorf("app is %s", got)
	}
	if st, _ = m.GitState("wd-app"); st.Deployed != h[0].Commit || strings.Join(st.Tracked, ",") != "compose.yaml" {
		t.Errorf("git state after the deploy: %+v", st)
	}

	// The server gets a new host key: nothing is fetched until someone links the stack again.
	sh(t, "exec", "wd-gitssh", "sh", "-c", "rm /etc/ssh/ssh_host_* && ssh-keygen -A >/dev/null && kill -HUP 1")
	waitSSH(t, strings.TrimPrefix(strings.Split(url, "/home")[0], "ssh://git@"))
	push(t, compose+"    environment: [V=2]\n", "second")
	if _, err := m.GitCheck(ctx, "wd-app", false); err == nil || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("a changed host key: %v", err)
	}
	if ps, _ := m.Proposals("wd-app"); len(ps) != 0 {
		t.Errorf("proposed from a server whose key changed: %+v", ps)
	}
}
