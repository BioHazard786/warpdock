# Deploying Warpdock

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

## 1. Run the panel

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

## 2. Hook up your proxy

### Caddy (recommended)

Use [`deploy/Caddyfile.sample`](deploy/Caddyfile.sample): change the domain (and the ports, if you changed them), then reload Caddy.

### Nginx

Use [`deploy/nginx.conf.sample`](deploy/nginx.conf.sample): change the domain, add certificate paths, then `nginx -t && systemctl reload nginx`.

### Anything else

- `/agent/ws`, `/agent/stream/*` and `/stream` go to the hub, with WebSocket upgrade, and so does `/hooks/*` (plain POSTs). Everything else goes to web.
- **Never route `/internal/*`** to the hub. Web reaches it directly; it is guarded by `WARPDOCK_INTERNAL_KEY`, but it should not be on the internet at all.
- Let requests to web run long: a deploy request waits for the health gate (the hub allows 30 minutes).
- Pass `Host`, and **overwrite** `X-Forwarded-For` with the real client address. Sign-in rate limits use its first entry, so a client must not be able to choose it.

## 3. First sign-in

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

## 4. Add a host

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

## 5. The host's policy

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

## 6. Deploying

On a stack, edit `compose.yaml` and any other file (`.env` included), then **Plan**. The plan shows what changes, which containers get recreated, what breaks the policy, and how much data gets snapshotted. **Deploy** then:

1. writes a journal on the host,
2. snapshots the stack's volumes, the bind directories inside its own folder, and [granted folders elsewhere](#data-outside-the-stack-directory),
3. writes the files and runs Compose,
4. watches the new containers for the health window,
5. on any failure, puts back the old files, images and data.

While it runs, the stack page shows what it does: pulls, the snapshot, each container Compose creates, the health gate, a rollback. It runs to the end even if the browser or the hub goes away. If the agent itself dies mid-deploy, it finishes the rollback when it starts again. A deploy is refused when the snapshot would not fit on the disk; tick **Skip the data snapshot** to deploy without one. Images the host lacks are pulled first, while the old version still runs. After a reload the stack page picks a running deploy up again.

### Undo

On a stack's **History** tab, **Undo** on a deploy that went through puts back the files from before it and the images the stack ran then. An image the host no longer has is pulled again by its digest. Tick **Also put back the data** to restore its volumes and directories too, while the host still keeps that deploy's data snapshot: everything written since leaves them, and goes into a fresh snapshot first. An undo is a deploy like any other, planned first, health-gated and rolled back if it fails, so an undo can be undone too. Files a later deploy added are left alone.

### Git stacks

On a stack's **Files** tab, **Deploy from Git** links it to a branch: the repository's URL, the branch, and the folder holding its `compose.yaml` (one repository can hold many stacks). For an SSH URL the host makes a deploy key for the stack and shows its public half: add it to the repository as a **read-only deploy key** (GitHub: Settings → Deploy keys). The private key never leaves the host. Public repositories work over HTTPS with no key; URLs with passwords or tokens are refused.

The host checks the branch every 5 minutes (or as set), and **Check now** checks at once. Each new commit becomes a [proposal](#proposals) that waits for someone, or, with **Deploy at once**, deploys by itself, snapshot, health gate and rollback included. A commit the policy refuses, or whose deploy fails, waits as a proposal and sends an alert. The first check records the SSH server's key; if it ever changes, checks stop until you link the stack again.

Files the deployed commit has are Git's: the editor shows them read-only, and a commit that deletes one deletes it on the host. Files that are not in the repository, like `.env` with its secrets, stay the host's and stay editable. Nothing is checked out: the host reads the commit's files directly, so symlinks and submodules are refused, as are files over 1 MiB, more than 4 MiB or 500 files, and folders more than 5 deep. **Unlink** keeps the files and makes it a plain stack.

### Proposals

Some changes wait for a person: a commit pushed to a Git stack in **propose** mode, or new images a deploy hook pulled. The host keeps each as a **proposal**, never the panel. The stack page shows a banner for it, and the stack list a "to approve" badge. **Review** shows each file as a diff against the stack's own, **Plan it** plans it like any deploy, and **Deploy** runs it (snapshot, health gate and rollback included). **Reject** drops it. A newer commit replaces the waiting one. A proposal whose deploy rolled back keeps waiting and says why. Anyone who can see the stack sees that something waits; reviewing and deploying it needs the right to deploy, since files can hold secrets.

### Deploy hooks

A stack's **Updates** tab can make **deploy hooks**: URLs your CI calls after it pushes an image or a commit, so the host acts now instead of at its next check. **New hook** shows the URL and a secret, once.

- **GitHub, Gitea, Forgejo**: add a webhook with the URL, content type JSON, and the secret as its secret. **GitLab**: the secret is the webhook's token.
- **Anything else**: `curl -fsS -X POST -H "Authorization: Bearer <secret>" <url>`.

On a Git stack the hook checks the branch. On another stack it pulls every newer image the stack uses, held ones included (you asked for what CI just pushed), and then, as the hook was made, proposes them for someone to approve or deploys them at once, snapshot, health gate and rollback included. A failure sends an alert. A hook can only make the host fetch what the stack already names; the request's body is ignored. Delete a hook to stop its URL working.

### API keys

Scripts and CI use the panel through its API. On **Settings**, **New key** makes a key for yourself in the current workspace: a name, a scope and an expiry. It is shown once. The key does what you can do, on the stacks you can see, narrowed by its scope:

| Scope | Can |
|---|---|
| `read` | list stacks, history, proposals, the last lines of a container's log |
| `propose` | also read files, plan, and propose changes for someone to approve |
| `deploy` | also deploy, start, stop and restart |

```bash
H="Authorization: Bearer wdk_…"
curl -fsS -H "$H" https://dock.example.com/api/v1/stacks          # host IDs and stack names
curl -fsS -H "$H" https://dock.example.com/api/v1/stacks/HOST/web/files
# propose a compose.yaml for someone to review in the panel
jq -Rs '{files: {"compose.yaml": .}}' compose.yaml |
  curl -fsS -H "$H" -d @- https://dock.example.com/api/v1/stacks/HOST/web/proposals
```

To deploy, `POST …/plan` with the files, then `POST …/deploy` with the same files and the plan's `hash` as `planHash`. Every endpoint is in [PROTOCOL.md](protocol/PROTOCOL.md#8-rest-api-apiv1-on-the-web-app).

**Keys never see the values in `.env`** and other env and secret files: they come back as `__warpdock_hidden__`, and the same values are blanked wherever else they show up (files, plans, logs, failure reasons). Any value of 4 characters or more counts, so an ordinary one (`DB_USER=postgres`) is blanked too, in `image: postgres:16` as well; a key cannot send that marker back, so leave such files out of what it writes. A proposal from a key cannot change env or secret files at all.

No key opens a shell, takes a stack down, undoes a deploy, or touches hosts, members, alert channels or grants. The audit log names the key. Revoke your own on **Settings**; owners and admins see and revoke everyone's. Removing a member removes their keys. API keys need agents updated to this release.

### CLI, GitHub Action and MCP

All three use an API key and nothing else. `warpdock` is one binary: build it with `cd engine && go build ./cmd/warpdock`, or run the `ghcr.io/biohazard786/warpdock-cli` image.

```bash
export WARPDOCK_URL=https://dock.example.com   # https, except on localhost
export WARPDOCK_API_KEY=wdk_…

warpdock stacks                      # hosts and their stacks
warpdock pull prod/web               # the stack's files, into ./web
warpdock plan prod/web ./web         # what deploying that folder would change
warpdock propose prod/web ./web      # someone reviews and deploys it in the panel
warpdock deploy prod/web ./web       # plan and deploy; exits 1 if refused or rolled back
warpdock history prod/web
warpdock logs prod/web web-api-1 200
```

A folder is sent as its text files; symlinks and `.git` are left out, and so are env files when proposing. Files the folder does not have stay as they are on the host: nothing is deleted. `pull` leaves out files that hold hidden values.

**GitHub Action.** A key with scope `propose` turns every push into a proposal to approve in the panel; `mode: deploy` with a `deploy` key puts it live.

```yaml
on:
  push:
    branches: [main]
jobs:
  warpdock:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: BioHazard786/warpdock@main
        with:
          url: https://dock.example.com
          key: ${{ secrets.WARPDOCK_API_KEY }}
          stack: prod/web
          directory: stacks/web
```

**MCP.** `warpdock mcp` lets an AI assistant list stacks, read their files (secrets hidden), plan, propose changes, and read history and logs. It has no deploy tool, whatever the key can do. Give it a `propose` key. In Claude Code:

```bash
claude mcp add warpdock -e WARPDOCK_URL=https://dock.example.com -e WARPDOCK_API_KEY=wdk_… -- warpdock mcp
```

Other clients take the same command and two variables. Without the binary, the command is `docker run -i --rm -e WARPDOCK_URL -e WARPDOCK_API_KEY ghcr.io/biohazard786/warpdock-cli mcp`.

### Single sign-on (OIDC)

Invited people can sign in through your identity provider (Keycloak, Authentik, Dex, Google and others). Register Warpdock there as a confidential client with the redirect URI `<WARPDOCK_PUBLIC_URL>/api/auth/callback/oidc`, then set:

```bash
WARPDOCK_OIDC_ISSUER=https://id.example.com   # must serve /.well-known/openid-configuration
WARPDOCK_OIDC_CLIENT_ID=warpdock
WARPDOCK_OIDC_CLIENT_SECRET=…
WARPDOCK_OIDC_NAME=Example ID                 # the button reads "Continue with Example ID"
```

- There is no open sign-up: a new account needs a pending invitation for the same email. Send the invite link as usual.
- The provider's ID token must carry the email and `email_verified: true`. Microsoft Entra ID sends no `email_verified`, so it is refused.
- Someone who already has a password can use either; the two are joined by the verified email.
- Signing in through the provider does **not** ask for Warpdock's two-factor code. Require it at the provider.
- The first account is still made on `/setup`.

### Updates

The agent asks the registries once a day whether the tags your stacks use (`nginx:1.27`, `:latest`) name newer images, one lookup per image. A stack's **Updates** show what it found; **Check now** asks again. **Update** pulls the new images, which restarts nothing, then plans: the plan lists each service as `new version` and the deploy runs like any other, snapshot and rollback included. If the tag moves again between plan and deploy, the deploy is refused.

Turn on **auto-update** per stack to let the host do this itself: once a day inside a window (UTC), for images it has known for at least the minimum age, even while the panel is offline. It skips a stack whose files no longer match what runs. An update that rolls back, or that someone undoes, is **held**: auto-update never installs that image again, only a newer one. After a rollback the tag is pointed back at the image that worked, unless another stack on the host uses the same tag.

Images that only removed history entries could go back to are deleted from the host; Docker keeps any a container still uses.

An image no registry can answer for (one built on the host, say) is reported on the stack's Updates and does not stop the others from updating; give its service `pull_policy: never` to leave it out.

Private registries: log in on the host (`docker login`) and add `-v /root/.docker/config.json:/root/.docker/config.json:ro` to the agent's command.

Every deploy is recorded on the host, in `WARPDOCK_DATA_DIR`: what changed, who ran it, how it ended, its output, and the stack's files from before it. The newest three of each stack also keep their data snapshot and what a rolled-back version left behind: its volumes as archives there, its bind directories renamed to `.<name>.failed-<deploy>` next to the original (and those an undo replaced, to `.<name>.replaced-<deploy>`). Older deploys lose their data; after twenty, the record goes too.

#### Data outside the stack directory

A writable folder elsewhere on the host, `/srv/app/data:/data` say, is snapshotted and restored only if all of these hold:

- `policy.yaml` lists it (or a folder above it) in the stack's `binds`, and not in `skip_snapshot`,
- no other stack or container mounts it, or anything above or below it, and no other stack is granted it,
- the agent sees it at the same path. The binary always does; the agent container needs it in its volumes: `-v /srv/app/data:/srv/app/data`,
- it is a folder (not a single file or a symlink), and not a system folder such as `/etc`, `/var`, `/var/log` or `/home`, not a home folder itself (`/home/alice`; grant a folder inside it), the stacks root or the agent's data directory.

The plan lists each folder that is left out, and why. Restoring one **empties it** and copies the snapshot back, after reading the snapshot through. Every deploy that recreates its container copies it, so a large folder costs disk and downtime; `skip_snapshot` turns that off.

`compose.yaml` is read like the `docker compose` CLI does: `COMPOSE_PROFILES` in `.env` and `compose.override.yaml` included. `include` works for files directly in the stack directory (`include: [db.yaml]`); a service, volume or network declared in two of them is an error. Refused: includes from subdirectories or elsewhere, `build`, `extends` from another file and `label_file`.

Files can sit in subfolders (`conf/nginx.conf`, up to 5 deep); type the path when adding one. Folders that a container mounts read-write, like `./data:/var/lib/postgresql/data`, hold its data: they are not listed and a deploy won't write into them. Mount config folders `:ro` to keep them editable.

A stack's **Containers** show each running one's CPU, memory and network over the last three minutes, the ports it publishes, and links to the sites its Traefik or Caddy labels route to it. **Logs** can follow all containers at once, merged by time, and search them.

Stacks started outside Warpdock (no directory under the stacks root) are listed read-only, until you adopt them.

### Adopting existing stacks

`adopt` brings a Compose project you started some other way (`docker compose up`, Portainer, a script) under Warpdock without restarting it. List the projects Warpdock does not manage yet, with the directory each was started from:

```bash
docker exec warpdock-agent /warpdock-agent adopt
```

Then adopt one. The agent container only sees the stacks root, so run a one-off agent with the project's directory mounted at the same path:

```bash
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/stacks:/opt/stacks -v /var/lib/warpdock:/var/lib/warpdock -v /etc/warpdock:/etc/warpdock:ro \
  -v /home/me/myapp:/home/me/myapp:ro \
  ghcr.io/biohazard786/warpdock-agent:latest adopt myapp /home/me/myapp
```

(Or run the `warpdock-agent` binary on the host: `warpdock-agent adopt myapp /home/me/myapp`.)

It copies the files Compose reads (`compose.yaml`, the override, includes, `.env`, `env_file`s) to `/opt/stacks/myapp`, keeping the **project name**, so named volumes like `myapp_db` carry over. Bind mounts of the old directory (`./data:/data`) are rewritten to their absolute paths, so the data stays where it is and the containers' configuration does not change. It then plans the stack and prints:

- whether the first deploy recreates anything (normally nothing),
- the folders that are **not snapshotted**: rewritten binds are outside the stack directory, so a rollback or undo restores the stack's files, images and named volumes but leaves what is in them. Back them up yourself,
- the `policy.yaml` lines the stack needs, ready to paste: the binds outside the stack directory, any capabilities, devices and so on. Add them, restart the agent, and the panel manages the stack from then on.

It never deploys and never touches the old directory. It refuses a name that already has a directory under the stacks root, a compose file with `build`, and bind paths written through variables (`${DIR}/data`), which would otherwise move. Keep the old directory: the stack's data still lives there.

Portainer keeps a stack's files in its data volume, under `compose/<id>`; `adopt` says so for such stacks. Mount that directory instead.

## 7. Alerts

**Alerts** lists what happened on your hosts: rolled-back deploys, updates, containers that turn unhealthy or keep restarting, and hosts whose agent has been gone for two minutes. Owners and admins add channels there (Telegram, Discord, Slack, ntfy, a signed webhook, or email), each with a **Test** button. The agent keeps events on disk until the hub has them, so nothing is lost while the panel is down.

Channel secrets are encrypted with a key derived from `WARPDOCK_INTERNAL_KEY`: after changing it, add the channels again. For safety the hub never posts to private or loopback addresses, so a webhook or ntfy server needs a public address. Email goes through the SMTP server set in `.env` (`WARPDOCK_SMTP_*`).

## 8. Settings

One file, `.env`, for Compose, the web app and the hub. Apply changes with `docker compose up -d`.

| Variable | Default | What it does |
|---|---|---|
| `WARPDOCK_PUBLIC_URL` | required | Public dashboard URL: cookies, invite links, and the only `Origin` the hub accepts for streams |
| `WARPDOCK_AUTH_SECRET` | required | Signs sessions. Changing it signs everyone out. |
| `WARPDOCK_INTERNAL_KEY` | required | Guards the hub's internal API. At least 32 characters. |
| `WARPDOCK_SETUP_TOKEN` | empty | Asked for on `/setup` |
| `WARPDOCK_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, `_NAME` | empty | [Single sign-on](#single-sign-on-oidc); the name defaults to `SSO` |
| `WARPDOCK_PORT` | `3000` | Host port of web |
| `WARPDOCK_HUB_PORT` | `8080` | Host port of the hub |
| `WARPDOCK_VERSION` | `latest` | Image tag, e.g. `v0.1.0` |
| `COMPOSE_PROFILES` | empty | `agent` also runs an agent on this server |
| `WARPDOCK_AGENT_TOKEN` | empty | That agent's token: `wda_` and at least 43 random characters |
| `WARPDOCK_SMTP_HOST`, `_PORT`, `_USERNAME`, `_PASSWORD`, `_FROM` | empty, port `587` | The mail server for email alerts |

## 9. Backups

Two things need backing up: each host's stacks, which the agent does, and the panel's own database, [below](#the-panels-database).

### Stacks

Backups are off until a host has `/etc/warpdock/backup.yaml`. Everything about them is set in that file: the panel can take a backup, run a drill and restore a copy, but it cannot switch backups off, change where they go or delete a copy.

```yaml
schedule:
  window: "02:00-04:00"   # UTC; backups that run daily or less often start in it
  every: 24h
stacks:
  media: { skip: true }
  db: { every: 6h }
destination:              # leave out to keep backups on the host only
  s3:
    endpoint: s3.eu-central-003.backblazeb2.com   # no https://
    bucket: warpdock-prod
    access_key: "..."
    secret_key: "..."
    # region, prefix, and insecure: true for plain http, are optional
  # or: folder: /mnt/nas/warpdock
password: "..."           # encrypts the copies; at least 12 characters
host: prod-1              # what copies are filed under; default: the Docker host's name
keep: { daily: 7, weekly: 4, monthly: 6 }
lock: 30d                 # S3 Object Lock, compliance mode; whole days, 2d or more
drill: { every: 168h }    # leave out to drill only when asked
```

`chmod 600` it: the agent refuses one that others can read. Restart the agent after editing. **Keep the password somewhere that is not this host.** Without it the copies cannot be read, by you or anyone.

What happens:

- **A backup** stops the stack's services that hold data, copies their volumes and folders as a deploy's snapshot does, and starts them again. The upload runs after they are back. It is listed in the stack's History, where **Restore** puts it back like an undo.
- **Copies** are encrypted and deduplicated with [Kopia](https://kopia.io). Deploys' snapshots are uploaded too. The host keeps the data of its newest backup; older ones are downloaded again from the stack's **Backups** tab.
- **A drill** downloads the newest copy and boots it as a throwaway project beside the stack, with no published ports, no proxy labels and no network out, waits for it to be healthy and removes it. It needs room for the copy's data a second time. A stack that needs the outside world or rights from `policy.yaml` to start fails its drill.
- **Alerts** go out when a backup fails, is skipped for lack of disk space or is overdue, and when a drill fails.

A `folder` destination must already exist, and the agent's container needs it mounted: add `-v /mnt/nas/warpdock:/mnt/nas/warpdock` to its command. A folder cannot be locked.

#### The bucket

Object Lock is decided when a bucket is created, and `lock` when the agent first writes to it. Try `lock: 2d` in a throwaway bucket first: **compliance locks cannot be lifted by anyone, you included, and you pay for the storage until they end.**

- **AWS S3**: create the bucket with Object Lock enabled (this turns on versioning). Give the key `s3:ListBucket`, `s3:ListBucketVersions`, `s3:GetBucketObjectLockConfiguration`, `s3:GetObject`, `s3:GetObjectVersion`, `s3:PutObject`, `s3:PutObjectRetention` and `s3:DeleteObject`, and **not** `s3:DeleteObjectVersion` or `s3:BypassGovernanceRetention`. Add a lifecycle rule that removes noncurrent versions some days after `lock`, or deleted data is kept forever.
- **Backblaze B2**: create the bucket with Object Lock enabled and use an application key for that bucket only. Set the bucket's lifecycle to drop hidden versions some days after `lock`.
- **MinIO**: `mc mb --with-lock`, and a user whose policy has the same rights as the AWS list.

Other S3 services may accept uploads and not honour Object Lock. Check before you rely on it.

#### Restoring on the host, or on a new one

The agent's image restores without a panel. Put the same `backup.yaml` on the host, stop the host's agent if one is running, and:

```bash
docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/stacks:/opt/stacks -v /var/lib/warpdock:/var/lib/warpdock -v /etc/warpdock:/etc/warpdock:ro \
  ghcr.io/biohazard786/warpdock-agent:latest restore db
```

It shows the plan and asks first, then deploys the newest copy of `db` with the usual health check and rollback. `--list` shows the copies, `--copy <key>` picks one and `--from <host>` narrows them to one host's. The new host's `policy.yaml` applies; if it refuses the stack, the command prints the lines that would allow it.

If copies were deleted with a stolen bucket key, they are hidden and not gone until their lock ends. `--at 2026-12-10T03:00:00Z` reads the bucket as it was at a time before that happened.

### The panel's database

The panel's state is one SQLite file: users, workspaces, hosts, audit log.

```bash
docker compose exec web bun -e "new (require('bun:sqlite').Database)('/data/warpdock.db').run(\"VACUUM INTO '/data/backup.db'\")"
docker compose cp web:/data/backup.db ./warpdock-$(date +%F).db
docker compose exec web rm /data/backup.db
```

To restore:

```bash
docker compose down
docker compose run --rm -T --no-deps web sh -c \
  'rm -f /data/warpdock.db-wal /data/warpdock.db-shm && cat > /data/warpdock.db' < warpdock-2026-01-31.db
docker compose up -d
```

## 10. Updating

```bash
docker compose pull && docker compose up -d
```

Migrations run when web starts; the hub waits for it. Update agents with `docker pull ghcr.io/biohazard786/warpdock-agent:latest`, then recreate the container with the same command. Take a backup first.

## Local development

Go 1.27 and Bun. The same `.env` at the repository root serves every process.

```bash
cp .env.example .env
cd web && bun install && cd ..
```

Set the two secrets, `WARPDOCK_PUBLIC_URL=http://localhost:3000` and `WARPDOCK_DB_PATH` to an absolute path both processes can reach. Then, in separate terminals, `make dev-web`, `make dev-hub`, and (with a token from **Hosts** in `.env`) `make dev-agent`. The Vite dev server forwards agent and stream WebSockets, and deploy hooks, to the hub.

After editing `web/src/db/schema.ts`, run `cd web && bun run db:generate`, and keep `protocol/schema.sql` in step with the `agents` table. `make test` runs the unit tests; `make test-docker` runs the guard, deploy and agent tests against your Docker daemon (a few minutes; it creates and removes throwaway containers).

## Troubleshooting

- **`port is already allocated`**: set `WARPDOCK_PORT` or `WARPDOCK_HUB_PORT` to something free.
- **The hub logs "waiting for the web app to create the database"**: web isn't up yet, or they don't share the `data` volume.
- **Sign-in does nothing, or "Invalid origin"**: `WARPDOCK_PUBLIC_URL` must match the address in your browser exactly.
- **Host stays offline**: `/agent/ws` must reach the hub with the upgrade headers; `docker logs warpdock-agent` says why. A `401` means the token is wrong or the host was removed.
- **Logs never appear**: `/stream` and `/agent/stream/*` must reach the hub too, and the browser's origin must equal `WARPDOCK_PUBLIC_URL`.
- **"policy: ... is writable by group or others"**: `chmod go-w /etc/warpdock/policy.yaml`.
- **A deploy rolls back**: the toast says which container failed and why. Give slow starters a `start_period` in their healthcheck (it is added to the window), or raise `WARPDOCK_HEALTH_WINDOW`.
- **Logs**: `docker compose logs -f hub web`, and `docker logs -f warpdock-agent` on each host.
