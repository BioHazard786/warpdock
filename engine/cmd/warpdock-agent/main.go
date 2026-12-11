// warpdock-agent runs on each Docker host: the only Warpdock program with the Docker socket.
// It dials the hub and never listens.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/agent"
	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("warpdock-agent stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	hubURL, token := os.Getenv("WARPDOCK_HUB_URL"), os.Getenv("WARPDOCK_AGENT_TOKEN")
	if f := os.Getenv("WARPDOCK_AGENT_TOKEN_FILE"); token == "" && f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		return errors.New("WARPDOCK_AGENT_TOKEN (or WARPDOCK_AGENT_TOKEN_FILE) is required: the token shown when the host was added")
	}
	if err := agent.CheckURL(hubURL); err != nil {
		return err
	}
	window, err := time.ParseDuration(env("WARPDOCK_HEALTH_WINDOW", "60s"))
	if err != nil {
		return err
	}
	policyPath := env("WARPDOCK_POLICY", "/etc/warpdock/policy.yaml")
	pol, err := policy.Load(policyPath)
	if err != nil {
		return err
	}
	stacksDir := env("WARPDOCK_STACKS_DIR", "/opt/stacks") // Dockge's default, so its stacks are managed as they are
	g, err := guard.New(env("WARPDOCK_DOCKER_SOCKET", "/var/run/docker.sock"), pol, stacksDir)
	if err != nil {
		return err
	}
	defer g.Close()
	look, err := g.Client("")
	if err != nil {
		return err
	}
	defer look.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Before anything else: finding its own container and recovering deploys need Docker.
	docker, err := look.ServerVersion(ctx, client.ServerVersionOptions{})
	for ; err != nil; docker, err = look.ServerVersion(ctx, client.ServerVersionOptions{}) {
		log.Warn("waiting for Docker", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
	hostname, _ := os.Hostname()
	selfID, selfProject := selfContainer(ctx, look, hostname)
	g.Self = selfID
	self := env("WARPDOCK_SELF_STACK", selfProject)
	dataDir := env("WARPDOCK_DATA_DIR", "/var/lib/warpdock")
	m := &stack.Manager{Guard: g, StacksDir: stacksDir, DataDir: dataDir, Self: self, Window: window, Log: log}
	// Events queue on disk until the hub has them, recovery's rollbacks included.
	a := &agent.Agent{Outbox: filepath.Join(dataDir, "events"), Log: log}
	m.Notify = a.Emit
	if err := m.Recover(ctx); err != nil {
		log.Error("recovering unfinished deploys", "error", err)
	}
	if !pol.ReadOnly() {
		go m.RunUpdates(ctx, 10*time.Minute)
	}
	go m.Watch(ctx)
	info := host.Info{Name: hostname}
	if res, err := look.Info(ctx, client.InfoOptions{}); err == nil { // in a container the hostname is the container's
		info = host.Info{Name: res.Info.Name, OS: res.Info.OperatingSystem, Arch: res.Info.Architecture}
	}
	log.Info("warpdock-agent starting", "version", proto.Version, "policy", policyPath, "mode", pol.Mode, "stacks", stacksDir, "self", self)
	a.URL, a.Token, a.Ops, a.Docker, a.Info, a.Host = hubURL, token, m, look, info, &host.Reader{Disk: stacksDir}
	a.Hello = proto.Hello{Version: proto.Version, Hostname: hostname, Docker: docker.Version, ReadOnly: pol.ReadOnly(), Self: self}
	a.Run(ctx)
	return nil
}

// selfContainer finds the container the agent runs in, if any, and its Compose project. A
// container's default hostname is its short ID. Inspect also matches names, so the ID must
// start with the hostname: otherwise a stack could name a container after a bare-metal agent's host.
func selfContainer(ctx context.Context, c *client.Client, hostname string) (id, project string) {
	res, err := c.ContainerInspect(ctx, hostname, client.ContainerInspectOptions{})
	if err != nil || hostname == "" || !strings.HasPrefix(res.Container.ID, hostname) || res.Container.Config == nil {
		return "", ""
	}
	return res.Container.ID, res.Container.Config.Labels[api.ProjectLabel]
}
