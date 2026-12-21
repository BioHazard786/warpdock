package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/guard"
	"github.com/BioHazard786/warpdock/engine/internal/policy"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

const restoreUsage = `usage: warpdock-agent restore <stack> [flags]

Restores a stack from the backup destination in backup.yaml, on this host, with or without a panel.
It is a deploy: it shows the plan, asks, waits for the services to be healthy and rolls back if not.

  --list         list the stack's copies and do nothing
  --copy <key>   restore this copy (default: the newest)
  --from <host>  only look at copies taken on this host
  --at <time>    read the bucket as it was then, e.g. 2026-12-16T03:00:00Z, for copies that were deleted
  --yes          do not ask`

func restore(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(restoreUsage)
	}
	name := args[0]
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintln(os.Stderr, restoreUsage) }
	list := fs.Bool("list", false, "")
	key := fs.String("copy", "", "")
	from := fs.String("from", "", "")
	at := fs.String("at", "", "")
	yes := fs.Bool("yes", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(restoreUsage)
	}

	pol, err := policy.Load(env("WARPDOCK_POLICY", "/etc/warpdock/policy.yaml"))
	if err != nil {
		return err
	}
	if pol.ReadOnly() {
		return errors.New("policy.yaml sets mode: read-only on this host")
	}
	configPath := env("WARPDOCK_BACKUP_CONFIG", "/etc/warpdock/backup.yaml")
	cfg, err := backup.Load(configPath)
	if err != nil {
		return err
	}
	if cfg == nil || !cfg.Offsite() {
		return fmt.Errorf("%s names no backup destination; copy it from the host that took the backups", configPath)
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
	info, err := look.Info(ctx, client.InfoOptions{})
	if err != nil {
		return fmt.Errorf("reaching Docker: %w", err)
	}
	hostname, _ := os.Hostname()
	selfID, selfProject := selfContainer(ctx, look, hostname)
	g.Self = selfID
	m := &stack.Manager{Guard: g, StacksDir: stacksDir, DataDir: env("WARPDOCK_DATA_DIR", "/var/lib/warpdock"), Self: env("WARPDOCK_SELF_STACK", selfProject)}
	m.EnableBackups(cfg, info.Info.Name)
	if *at != "" {
		t, err := time.Parse(time.RFC3339, *at)
		if err != nil {
			return fmt.Errorf("--at %q: write the time like 2026-12-16T03:00:00Z", *at)
		}
		m.BackupsAsOf(t)
	}

	copies, err := m.Copies(ctx, name)
	if err != nil {
		return err
	}
	if *from != "" {
		copies = slices.DeleteFunc(copies, func(c backup.Copy) bool { return c.Host != *from })
	}
	if len(copies) == 0 {
		return fmt.Errorf("the backup destination has no copies of %s", name)
	}
	if *list {
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "COPY\tTAKEN (UTC)\tHOST\tKIND\tSIZE")
		for _, c := range copies {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d MB\n", c.Key, c.Taken.UTC().Format("2006-01-02 15:04"), c.Host, c.Trigger, c.Bytes>>20)
		}
		return w.Flush()
	}
	pick := copies[0]
	if *key != "" {
		i := slices.IndexFunc(copies, func(c backup.Copy) bool { return c.Key == *key })
		if i < 0 {
			return fmt.Errorf("%s has no copy %s; --list shows them", name, *key)
		}
		pick = copies[i]
	}
	fmt.Printf("Downloading the copy of %s taken %s on %s (%d MB)…\n", name, pick.Taken.UTC().Format("2006-01-02 15:04 UTC"), pick.Host, pick.Bytes>>20)
	id, err := m.Fetch(ctx, name, pick.Key)
	if err != nil {
		return err
	}
	r := stack.Restore{ID: id, Data: m.HasData(name, id)}
	p, err := m.PlanRestore(ctx, name, r)
	if err != nil {
		return err
	}
	if len(p.Violations) > 0 {
		for _, v := range p.Violations {
			fmt.Printf("refused (%s): %s\n", v.Rule, v.Detail)
			if v.Allow != "" {
				fmt.Printf("  to allow it, in this host's policy.yaml: %s\n", v.Allow)
			}
		}
		return errors.New("this host's policy.yaml refuses the stack as it was backed up")
	}
	for _, c := range p.Changes {
		fmt.Printf("  %s: %s\n", c.Service, c.Kind)
	}
	if r.Data {
		fmt.Println("Its data is put back. Data the stack has here now is snapshotted first.")
	} else {
		fmt.Println("The copy holds files only: no data is put back.")
	}
	if !*yes {
		fmt.Printf("Restore %s on %s now? [y/N] ", name, info.Info.Name)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			return errors.New("nothing was changed")
		}
	}
	res, err := m.Deploy(ctx, name, nil, p.Hash, stack.DeployOptions{Restore: &r})
	if err != nil {
		return err
	}
	if res.Outcome != "deployed" {
		return fmt.Errorf("the restore was %s: %s", res.Outcome, res.Reason)
	}
	fmt.Printf("%s is restored and running.\n", name)
	return nil
}
