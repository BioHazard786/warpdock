// warpdock-agent runs on each Docker host: the only Warpdock program with the Docker socket.
// It dials the hub and never listens.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/agent"
	"github.com/BioHazard786/warpdock/engine/internal/backup"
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
	if len(os.Args) > 1 && os.Args[1] == "adopt" {
		if err := adopt(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "warpdock-agent adopt:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		if err := restore(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "warpdock-agent restore:", err)
			os.Exit(1)
		}
		return
	}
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
	if err := m.CheckFormat(); err != nil { // before anything writes: a newer release's state is not ours to change
		return err
	}
	// Events queue on disk until the hub has them, recovery's rollbacks included.
	a := &agent.Agent{Outbox: filepath.Join(dataDir, "events"), Log: log}
	m.Notify = a.Emit
	if err := m.Recover(ctx); err != nil {
		log.Error("recovering unfinished deploys", "error", err)
	}
	if !pol.ReadOnly() {
		go m.RunUpdates(ctx, 10*time.Minute)
		go m.RunGit(ctx, time.Minute)
	}
	go m.Watch(ctx)
	info := host.Info{Name: hostname}
	if res, err := look.Info(ctx, client.InfoOptions{}); err == nil { // in a container the hostname is the container's
		info = host.Info{Name: res.Info.Name, OS: res.Info.OperatingSystem, Arch: res.Info.Architecture}
	}
	if !pol.ReadOnly() {
		backups, err := backup.Load(env("WARPDOCK_BACKUP_CONFIG", "/etc/warpdock/backup.yaml"))
		if err != nil {
			return err
		}
		m.EnableBackups(backups, info.Name)
		go m.RunBackups(ctx, 10*time.Minute)
	}
	log.Info("warpdock-agent starting", "version", proto.Version, "policy", policyPath, "mode", pol.Mode, "stacks", stacksDir, "self", self)
	a.URL, a.Token, a.Ops, a.Docker, a.Info, a.Host = hubURL, token, m, look, info, &host.Reader{Disk: stacksDir}
	a.Hello = proto.Hello{Version: proto.Version, Protocol: proto.Protocol, Hostname: hostname, Docker: docker.Version, ReadOnly: pol.ReadOnly(), Self: self}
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

const adoptUsage = `usage: warpdock-agent adopt                  list Compose projects Warpdock does not manage
       warpdock-agent adopt <project> <dir>  copy one into the stacks root and plan it`

// adopt brings a Compose project started some other way under Warpdock: it copies the project's
// files and prints the plan and the policy lines it needs. It never deploys.
func adopt(args []string) error {
	if len(args) != 0 && len(args) != 2 {
		return errors.New(adoptUsage)
	}
	pol, err := policy.Load(env("WARPDOCK_POLICY", "/etc/warpdock/policy.yaml"))
	if err != nil {
		return err
	}
	stacksDir := env("WARPDOCK_STACKS_DIR", "/opt/stacks")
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
	ctx := context.Background()
	hostname, _ := os.Hostname()
	_, selfProject := selfContainer(ctx, look, hostname)
	m := &stack.Manager{Guard: g, StacksDir: stacksDir, DataDir: env("WARPDOCK_DATA_DIR", "/var/lib/warpdock"), Self: env("WARPDOCK_SELF_STACK", selfProject)}
	running, err := m.Unmanaged(ctx)
	if err != nil {
		return err
	}
	if len(args) == 2 {
		if !slices.ContainsFunc(running, func(r stack.Running) bool { return r.Project == args[0] }) {
			fmt.Printf("No container of a project named %s runs here: its volumes are found by that name, so check it.\n\n", args[0])
		}
		return m.Adopt(ctx, args[0], args[1], os.Stdout)
	}
	if len(running) == 0 {
		fmt.Println("Every Compose project running here is managed by Warpdock already.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tCONTAINERS\tDIRECTORY\tFILES")
	for _, r := range running {
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", r.Project, r.Containers, r.WorkingDir, r.ConfigFiles)
	}
	w.Flush()
	for _, r := range running {
		if strings.HasPrefix(r.WorkingDir, "/data/compose/") {
			fmt.Printf("\n%s is a Portainer stack: its files are in Portainer's data volume (docker volume inspect portainer_data shows where), under compose/%s.\n", r.Project, strings.TrimPrefix(r.WorkingDir, "/data/compose/"))
		}
	}
	fmt.Printf("\nAdopt one with: warpdock-agent adopt <project> <directory>. Paths are as this program sees them.\n")
	return nil
}
