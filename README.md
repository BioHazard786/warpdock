# Warpdock

A Docker Compose manager for people who run servers for other people. The panel can't own your servers, and a bad deploy undoes itself, data included. Self-hosted, two small containers for the panel, one agent per host.

## What it does

- **Every host in one place.** An agent on each Docker host dials the panel, so hosts behind NAT need no open ports.
- **Plan before you deploy.** Edit `compose.yaml` and `.env` in the browser, see what changes, which containers get recreated and how much data gets snapshotted.
- **Undo, data included.** Each deploy snapshots the stack's volumes and the bind directories inside its folder, then watches the new containers. If one fails or turns unhealthy, the old files, images and data come back. Even if the agent crashes halfway.
- **Undo later, too.** Every deploy is in the stack's history, and one that turns out bad an hour on can be undone, with its data if you ask.
- **Updates that undo themselves.** The host notices newer images, and can install them in a night window by itself. A bad one rolls back and is never tried again.
- **Backups the panel can't delete.** Encrypted copies of each stack in your S3 bucket or on a NAS, locked for as long as you say, and restored on a new host with one command. A scheduled drill boots the newest copy to prove it works. See [the backup docs](docs/backups.md).
- **Alerts** on rollbacks, updates, unhealthy containers and offline hosts: Telegram, Discord, Slack, ntfy, webhooks or email.
- **The panel can't take the host.** Only the agent touches Docker, through a guard that enforces a root-owned `policy.yaml` on the host. No privileged containers, host mounts or foreign volumes unless the host's admin wrote that line.
- **Workspaces for clients.** Owners, admins, editors, viewers and read-only clients, invite-only, with two-factor and an audit log.
- **Live logs** from one container or the whole stack, searchable, with **shells**, deploy output and CPU, memory and network graphs, streamed through the panel.
- **CLI, GitHub Action and MCP**, on scoped API keys. CI proposes or deploys on a push; an AI assistant can read, plan and propose, with secrets hidden, and a person approves. See [the CLI docs](docs/using.md#cli-github-action-and-mcp).
- **Picks up Dockge stacks** as they are: same `/opt/stacks` layout. Stacks started some other way show up read-only.

## Self-host

```bash
curl -fsSL https://raw.githubusercontent.com/BioHazard786/warpdock/main/docker-compose.yml -o docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/BioHazard786/warpdock/main/.env.example -o .env    # set the URL and two secrets; two more lines also deploy to this server
docker compose up -d
```

Put a reverse proxy in front, open `https://dock.example.com/setup` (your domain), create the admin account, then add your first host on **Hosts**. Proxy configs, the host policy, every setting and backups are in [the docs](docs/README.md). What it protects against, and what it doesn't: [docs/security.md](docs/security.md).

## Things it won't do

- Swarm or Kubernetes. Compose on plain Docker hosts only.
- Hold `docker.sock` in the panel. Ever.
- Scale out. One SQLite file, one hub. That's the feature.

## Hack on it

`web/` TanStack Start app, owns the schema · `engine/` Go hub, agent, guard and deploy loop · `protocol/` the [contracts](protocol/PROTOCOL.md) between them · `deploy/` proxy samples.

You need Go 1.27 and Bun. Follow [local development](docs/development.md), then `make dev-web`, `make dev-hub` and `make dev-agent`. `make test` runs the unit tests, `make test-docker` the ones against a real Docker daemon.

Releasing: push a `v*` tag. The web, hub, agent and cli images build themselves.

## Family

[Warppulse](https://github.com/BioHazard786/warppulse) tells you when something is down. Warpdock is how you fix it.

[MIT](LICENSE)
