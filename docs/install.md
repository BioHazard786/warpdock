# Installing Warpdock

Two containers run the panel and share one SQLite file. Each Docker host you manage runs one agent. You bring a reverse proxy (Caddy or Nginx) for HTTPS.

## The pieces

| Service | Bound to | What it is |
|---|---|---|
| `web` | `127.0.0.1:3000` | Dashboard, sign-in, members and roles. Owns the database schema and migrates it on start. |
| `hub` | `127.0.0.1:8080` | Relays the dashboard's calls to agents. Never touches Docker. |
| `agent` | nothing | One per Docker host. Dials the hub, holds `docker.sock`, and is the only program that talks to Docker. |

```
browser ── proxy ──► web    everything else
                 └─► hub    /agent/ws  /agent/stream/*  /stream     (WebSockets)
                            /hooks/*                                (deploy hooks)
web ──► hub  /internal/*    private network only, never through the proxy
agent ──wss──► proxy ──► hub
```

Nothing binds a public port, and agents need no open ports: they dial out. Change the host ports with `WARPDOCK_PORT` and `WARPDOCK_HUB_PORT`.

## Prerequisites

1. A server with Docker and Docker Compose for the panel. It can also be one of the hosts you manage.
2. A domain pointing at it. This guide uses `dock.example.com`.
3. Caddy or Nginx on that server, serving 443.

## Run the panel

```bash
mkdir warpdock && cd warpdock
curl -fsSL https://raw.githubusercontent.com/BioHazard786/warpdock/main/docker-compose.yml -o docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/BioHazard786/warpdock/main/.env.example -o .env
openssl rand -hex 32     # run twice, one per secret
```

Set these in `.env`: `WARPDOCK_PUBLIC_URL=https://dock.example.com`, `WARPDOCK_AUTH_SECRET`, `WARPDOCK_INTERNAL_KEY`, and `WARPDOCK_SETUP_TOKEN` (any password; it stops a stranger from claiming the instance first).

```bash
docker compose up -d
curl -s http://127.0.0.1:3000/api/healthz
curl -s http://127.0.0.1:8080/healthz
docker compose ps                               # both "healthy"
```

To pin a release instead of `latest`, set `WARPDOCK_VERSION=v0.1.0` in `.env`. To run your own changes, clone the repository and run `make up`, which builds the images under the local tag `dev`.

## Hook up your proxy

### Caddy (recommended)

Use [`deploy/Caddyfile.sample`](../deploy/Caddyfile.sample): change the domain (and the ports, if you changed them), then reload Caddy.

### Nginx

Use [`deploy/nginx.conf.sample`](../deploy/nginx.conf.sample): change the domain, add certificate paths, then `nginx -t && systemctl reload nginx`.

### Anything else

- `/agent/ws`, `/agent/stream/*` and `/stream` go to the hub, with WebSocket upgrade, and so does `/hooks/*` (plain POSTs). Everything else goes to web.
- **Never route `/internal/*`** to the hub. Web reaches it directly; it is guarded by `WARPDOCK_INTERNAL_KEY`, but it should not be on the internet at all.
- Let requests to web run long: a deploy request waits for the health gate (the hub allows 30 minutes).
- Pass `Host`, and **overwrite** `X-Forwarded-For` with the real client address. Sign-in rate limits use its first entry, so a client must not be able to choose it.

## First sign-in

Open `https://dock.example.com/setup`, create the admin account and the first workspace, and enter the setup token. After that, sign-up is invite-only: **Members** creates an invite link you send yourself.

| Role | Can |
|---|---|
| `owner` | Everything |
| `admin` | Everything except deleting the workspace |
| `editor` | Edit, plan, deploy, start and stop stacks; logs and shells |
| `viewer` | See stacks, hosts, logs and the audit log |
| `client` | See which stacks run. No logs, hosts or audit log. |

Only owners and admins add or remove hosts: an agent token controls a whole Docker host.

### Limiting a member to some stacks

On **Members**, owners and admins can set an `editor`, `viewer` or `client`, or an invitation before it is accepted, to **Only these** stacks. The role stays the same; it applies to those stacks and nothing else exists for that person: no other stacks or hosts, no containers started outside a stack, no host resources and no audit log. A stack name that does not exist yet may be granted, so they can create it.

Read this before giving a limited member the right to deploy:

- A stack marked **can control the host** has rights in `policy.yaml`. Whoever deploys it gets them.
- Stacks that share a network the policy grants (a reverse proxy network, say) can reach each other over it, and can claim each other's routes with proxy labels.
- A deploy can pull any image the host has registry credentials for.

## Add a host

1. On the host, write its policy (next section), or skip it for the strict default.
2. On **Hosts**, add the host and copy the `docker run` command. The token is shown once.
3. Run the command on the host. It dials `wss://dock.example.com/agent/ws`. The host shows **Online** within a few seconds.

### The panel's own server

No second install. Before the first `docker compose up -d`, add both lines to `.env`:

```bash
echo "COMPOSE_PROFILES=agent" >> .env
echo "WARPDOCK_AGENT_TOKEN=wda_$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=')" >> .env
```

The agent starts with the panel, and the workspace you create on `/setup` gets it as the host **This server**, online within seconds. It is still a container of its own that talks to the hub over the Compose network: web and hub never hold `docker.sock`.

On an instance that is already set up, add the host on **Hosts**, put its token in `.env` as `WARPDOCK_AGENT_TOKEN`, add `COMPOSE_PROFILES=agent` and run `docker compose up -d`.

The Hosts page shows each online host's CPU, memory and disk (the disk the stacks are on).

Remove a host on **Hosts** to revoke its token: the hub drops the agent within 20 seconds. Its containers keep running.

| Agent variable | Default | What it does |
|---|---|---|
| `WARPDOCK_HUB_URL` | required | `wss://dock.example.com/agent/ws`. `ws://` only for a loopback or single-label host. |
| `WARPDOCK_AGENT_TOKEN` | required | Shown when you add the host. Or `WARPDOCK_AGENT_TOKEN_FILE` |
| `WARPDOCK_POLICY` | `/etc/warpdock/policy.yaml` | The host's policy, below |
| `WARPDOCK_STACKS_DIR` | `/opt/stacks` | One directory per stack. Same default as Dockge, so its stacks are picked up as they are. |
| `WARPDOCK_DATA_DIR` | `/var/lib/warpdock` | Deploy journals and snapshots |
| `WARPDOCK_HEALTH_WINDOW` | `60s` | How long new containers must stay up (or turn healthy) before a deploy counts |
| `WARPDOCK_DOCKER_SOCKET` | `/var/run/docker.sock` | |
| `WARPDOCK_SELF_STACK` | detected | The stack the agent itself runs in; Warpdock never changes it |

Mount the stacks directory at the **same path** inside and outside the container, as the command does. Compose resolves relative binds like `./data` against it, and Docker reads that path on the host.

## The host's policy

`/etc/warpdock/policy.yaml` decides what stacks may ask Docker for. Only root on the host writes it; the dashboard can show which line would allow something, never add it. The agent refuses a policy file that group or others can write.

Without the file, every stack gets the strict default: no privileged containers, added capabilities, devices, GPUs, host namespaces, extra runtimes or security options; bind mounts only inside the stack's own directory; volumes and networks only the stack's own, bridge networks only. Lift that per stack:

```yaml
mode: manage            # or read-only: the dashboard can look, never change
stacks:
  monitoring:
    binds: [/proc, /sys]
    host_namespaces: [pid]
  media:
    devices: [/dev/dri]
    volumes: [shared-media]       # a volume created by another stack
  traefik:
    binds: [/var/run/docker.sock]
    exec: false                   # shells into containers holding these rights stay refused
```

Keys: `binds`, `volumes`, `networks`, `network_drivers`, `privileged`, `cap_add`, `devices`, `gpus`, `host_namespaces`, `security_opt`, `runtimes`, `exec`, `skip_snapshot` (folders granted in `binds` that snapshots leave alone, a media library say). An unknown key is an error, so a typo never weakens the policy. Restart the agent after editing.

A plan that breaks the policy lists each problem and the line that would allow it, and **Deploy** stays disabled.

## Troubleshooting

- **`port is already allocated`**: set `WARPDOCK_PORT` or `WARPDOCK_HUB_PORT` to something free.
- **The hub logs "waiting for the web app to create the database"**: web isn't up yet, or they don't share the `data` volume.
- **Sign-in does nothing, or "Invalid origin"**: `WARPDOCK_PUBLIC_URL` must match the address in your browser exactly.
- **Host stays offline**: `/agent/ws` must reach the hub with the upgrade headers; `docker logs warpdock-agent` says why. A `401` means the token is wrong or the host was removed.
- **Logs never appear**: `/stream` and `/agent/stream/*` must reach the hub too, and the browser's origin must equal `WARPDOCK_PUBLIC_URL`.
- **"policy: ... is writable by group or others"**: `chmod go-w /etc/warpdock/policy.yaml`.
- **A deploy rolls back**: the toast says which container failed and why. Give slow starters a `start_period` in their healthcheck (it is added to the window), or raise `WARPDOCK_HEALTH_WINDOW`.
- **Logs**: `docker compose logs -f hub web`, and `docker logs -f warpdock-agent` on each host.
