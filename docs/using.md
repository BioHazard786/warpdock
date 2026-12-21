# Using Warpdock

Deploying, alerts and settings. Installing is in [install.md](install.md), backups in [backups.md](backups.md).

## Deploying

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

To deploy, `POST …/plan` with the files, then `POST …/deploy` with the same files and the plan's `hash` as `planHash`. Every endpoint is in [PROTOCOL.md](../protocol/PROTOCOL.md#8-rest-api-apiv1-on-the-web-app).

**Keys never see the values in `.env`** and other env and secret files: they come back as `__warpdock_hidden__`, and the same values are blanked wherever else they show up (files, plans, logs, failure reasons). Any value of 4 characters or more counts, so an ordinary one (`DB_USER=postgres`) is blanked too, in `image: postgres:16` as well; a key cannot send that marker back, so leave such files out of what it writes. A proposal from a key cannot change env or secret files at all.

No key opens a shell, takes a stack down, undoes a deploy, or touches hosts, members, alert channels or grants. The audit log names the key. Revoke your own on **Settings**; owners and admins see and revoke everyone's. Removing a member removes their keys. API keys need agents updated to this release.

### CLI, GitHub Action and MCP

All three use an API key and nothing else. `warpdock` is one binary: build it with `cd engine && go build ./cmd/warpdock`, or run the `ghcr.io/biohazard786/warpdock-cli` image.

Keep the CLI at the panel's release: it says once on stderr when it is newer than the panel or more than a minor release older, and carries on.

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

## Alerts

**Alerts** lists what happened on your hosts: rolled-back deploys, updates, containers that turn unhealthy or keep restarting, and hosts whose agent has been gone for two minutes. Owners and admins add channels there (Telegram, Discord, Slack, ntfy, a signed webhook, or email), each with a **Test** button. The agent keeps events on disk until the hub has them, so nothing is lost while the panel is down.

Channel secrets are encrypted with a key derived from `WARPDOCK_INTERNAL_KEY`: after changing it, add the channels again. For safety the hub never posts to private or loopback addresses, so a webhook or ntfy server needs a public address. Email goes through the SMTP server set in `.env` (`WARPDOCK_SMTP_*`).

## Settings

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
