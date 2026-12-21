# Warpdock contracts

Three programs talk here: the **web** app (dashboard, users, permissions), the **hub** (Go, relays to agents), and one **agent** per Docker host (Go, the only program that touches Docker). Web and hub share one SQLite file and talk over HTTP on a private network. Agents dial the hub and never accept connections.

```
browser ── web ──(internal HTTP)── hub ◀──(WebSocket, agent dials)── agent ── guard ── docker.sock
   └──────────(stream WebSocket, with a ticket)──┘
```

## 1. Database

- Web owns the schema (Drizzle). The hub needs the tables in [`schema.sql`](schema.sql) exactly, and refuses to start without `agents`.
- The hub writes `agents.last_seen_at`, `events` and `hooks.last_used_at`, and reads `channels` and `hooks`. Timestamps are unix milliseconds.

## 2. Agent token

- Web creates `wda_<43 base64url chars>` (32 random bytes), stores its hex SHA-256 in `agents.token_hash`, and shows the token once.
- Deleting the row revokes the agent: the hub closes its connection at the next liveness write (≤ 20 s).

## 3. Control socket: `GET /agent/ws`

The agent sends `Authorization: Bearer <token>`; an unknown token gets `401`. The hub URL must be `wss://`, except for a loopback or single-label host (a Compose service name on the same host), where `ws://` is allowed.

JSON text frames, at most 8 MiB:

| Frame | Direction | Shape |
|---|---|---|
| hello | agent → hub, first frame | `{"type":"hello","hello":{"version","hostname","docker","readOnly","self"}}` |
| call | hub → agent | `{"type":"call","id":"7","method":"plan","params":{…}}` |
| reply | agent → hub | `{"type":"reply","id":"7","result":{…}}` or `{"type":"reply","id":"7","error":"…"}` |
| stream | hub → agent | `{"type":"stream","id":"<stream id>","method":"logs"\|"exec","params":{…}}` |
| ping | both | `{"type":"ping"}` every 20 s; either side drops the connection after 60 s of silence |
| event | agent → hub | `{"type":"event","event":{"id","kind","stack"?,"container"?,"deploy"?,"text","at"}}` |
| ack | hub → agent | `{"type":"ack","id":"<event id>"}`, once the event is stored. Until then the agent keeps it on disk and sends it again after reconnecting; the hub stores each `<agent>/<id>` once. |

Event kinds: `deploy.rolled-back`, `deploy.stuck`, `update.deployed`, `update.rolled-back`, `update.skipped`, `update.failed`, `container.unhealthy`, `container.crashing`, `proposal.created`, `git.failed`, `hook.failed`, `backup.failed`, `backup.skipped`, `backup.stale`, `drill.failed` from agents; `host.offline` (gone for 2 minutes) and `host.online` made by the hub.

While an agent is connected the hub writes `agents.last_seen_at` every 20 s. A newer connection with the same token replaces the older one.

### Methods

Parameters are checked by the agent; its guard and the host's `policy.yaml` decide what Docker may do whatever the hub asks.

| Method | Params | Result |
|---|---|---|
| `inventory` | `{}` | `{"stacks":[{"name","managed","workingDir","updates"?,"proposals"?,"elevated"?,"containers":[{"id","name","service","image","state","health","ports"?:["8080→80/tcp"],"urls"?:["https://…"]}]}]}`. `managed` stacks have a directory under the agent's stacks root; the others were started by something else and are read-only. `updates`: newer images waiting. `proposals`: proposals waiting for a human. `urls`: sites Traefik or caddy-docker-proxy labels route to the container. `elevated`: policy.yaml gives the stack rights beyond the default. |
| `host` | `{}` | `{"name","os","arch","docker","version","readOnly","cpus","cpuPercent","load":[1m,5m,15m],"memTotal","memUsed","diskTotal","diskUsed","uptime"}`: bytes, seconds; the disk is the one the stacks are on |
| `files` | `{"stack"}` | `{"files":{"compose.yaml":"…","conf/app.env":"…"}}`: the stack's text files, subdirectories included, up to 1 MiB each, 4 MiB and 500 files in all. Left out: symlinks, `.git`, directories rollbacks set aside, and directories a container bind-mounts read-write (its data). |
| `plan` | `{"stack","files"?,"restore"?,"proposal"?}` | `engine/internal/stack.Plan`; `snapshot.skipped` lists `{"path","reason"}` for folders the recreated services write that are left as they are. Without `files` it plans the files on disk (drift check). With `restore: {"id","data"}` (never with `files`) it plans undoing deploy `id` of the history: the files from before it, the images the stack ran then, and with `data` its volumes and directories. With `proposal: id` (alone) it plans that proposal's files. |
| `deploy` | `{"stack","files"?,"planHash","skipSnapshot"?,"by"?,"restore"?,"proposal"?}` | `{"id","outcome":"deployed"\|"rolled-back","reason"?}`. Runs to the end even if the connection drops. `by` is the panel's user ID, kept in the history. A deployed proposal is gone afterwards; one that rolled back stays, with its outcome. |
| `deploy.status` | `{"stack"}` | `{"running":bool,"last"?:{…deploy result},"error"?}`. After an agent restart, `last` is the newest history entry. |
| `history` | `{"stack"}` | `{"deploys":[{"id","outcome":"deployed"\|"rolled-back"\|"interrupted","reason"?,"trigger":"deploy"\|"restore"\|"update"\|"git"\|"hook"\|"api","by"?,"commit"?,"message"?,"proposal"?,"started","finished","changes":[…plan changes],"files":[names the deploy wrote],"data":bool}]}`, newest first, at most 20. `data`: the volumes and directories from before the deploy are still kept. `interrupted`: the agent stopped before changing anything. `commit`, `message`: a Git deploy's commit and its first line. |
| `proposals` | `{"stack"}` | `{"proposals":[{"id","source":"git"\|"hook"\|"api","commit"?,"message"?,"author"?,"created","files":[names],"deletes"?:[names],"outcome"?,"reason"?}]}`, newest first. A proposal is a set of files waiting on the host for a human; a newer one from the same source replaces it (from `api`, the same author's only), and a stack keeps at most 10. |
| `proposal` | `{"stack","id"}` | The same entry with `"files":{"name":"text"}` and `"binary"?:[names]` for files that are not UTF-8. |
| `proposals.reject` | `{"stack","id"}` | `{}`. The host deletes it. |
| `git` | `{"stack"}` | `null` for a plain stack, else `{"url","branch","path"?,"mode":"propose"\|"auto","interval"?,"publicKey","hostKey"?,"seen"?,"deployed"?,"tracked":[names],"checked","error"?}`. `publicKey`: the host's deploy key for the stack (`ssh-ed25519 …`); its private half never leaves the host. `hostKey`: the SSH server's key fingerprint, trusted on first use. `tracked`: the files of the commit deployed last, which `plan` and `deploy` with `files` refuse to change. |
| `git.link` | `{"stack","url","branch","path"?,"mode","interval"?}` | Same. Links the stack, or changes its link; the first link makes the key and the stack directory. `url`: `ssh://…`, `user@host:path` or `https://` with no credentials. `interval`: `1m` to `24h`, default `5m`. Reaches no server. |
| `git.check` | `{"stack"}` | Same, after fetching. A new commit (or, asked like this, the branch's head when it neither runs nor waits) becomes a proposal from source `git`; in `auto` mode the host then deploys it in the background. The host also checks by itself every `interval`. |
| `git.unlink` | `{"stack"}` | `{}`. The files stay; the key, the Git state and Git's waiting proposals go. |
| `hook` | `{"stack","mode":"propose"\|"auto"}` | `{}`, once the work is done but a deploy, which runs in the background. A deploy hook was called (§7). A Git stack runs `git.check` (without forcing), in its own mode. Another stack checks its images, pulls every newer one (held ones included) and makes a proposal from source `hook` that records them; in `auto` mode the host then deploys it. A deploy of it that rolls back holds those images, as an update's does. |
| `updates` | `{"stack"}` | `{"policy":{"auto","window","minAge"},"checked","error"?,"updates":[{"service","image","current","latest","since","held"}],"held":[digests],"last"?:{"at","outcome","detail"?,"deploy"?}}`: what the host last found; asks no registry. `held`: an update that rolled back or was undone, which auto-update skips. |
| `updates.check` | `{"stack"}` | Same, after asking the registries (one lookup per image). |
| `updates.pull` | `{"stack","services":[…]}` | Same. Pulls the newest image for those services; nothing restarts until the next deploy, whose plan lists them. |
| `updates.policy` | `{"stack","policy":{"auto","window":"HH:MM-HH:MM","minAge":"24h"}}` | Same. `window` is UTC. With `auto`, the agent checks, pulls and deploys inside the window, once a day, images it has known for `minAge`, unless the stack's files have drifted. |
| `backups` | `{"stack"}` | `{"configured","health":"off"\|"fresh"\|"stale"\|"failing","destination"?:"s3"\|"folder","lockDays"?,"every"?,"window"?,"running"?:"backup"\|"fetch"\|"drill","lastBackup"?,"lastCopy"?,"pending"?,"outageSeconds"?,"error"?,"copyError"?,"fetched"?:copy,"fetchError"?,"drill"?:{"at","ok","id"?,"reason"?}}`. What `backup.yaml` on the host asks for and how it is going; no method changes it. |
| `backups.run` | `{"stack","by"?}` | Same, at once; the backup and its upload run in the background. A backup is a snapshot without a deploy: history lists it with trigger `backup` and outcome `backed-up`, and `deploy` with `restore` puts it back. |
| `backups.copies` | `{"stack"}` | `{"copies":[{"key","host","stack","id","trigger","taken","bytes"}]}`, newest first: the stack's copies in the backup repository, from every host that shares it. |
| `backups.fetch` | `{"stack","key"}` | As `backups`, at once; the copy downloads in the background and appears as `fetched`. Its `id` then works as `restore.id` in `plan` and `deploy`. |
| `drill` | `{"stack"}` | As `backups`, at once; the host boots the stack's newest copy as a throwaway project and records the outcome in `drill`. |
| `action` | `{"stack","op":"start"\|"stop"\|"restart"\|"down"}` | `{}`. `down` keeps volumes. |
| `container` | `{"container","op":"start"\|"stop"\|"restart"}` | `{}`. Only containers of a stack. |

#### For API keys

The web app uses these, never the ones above, for a request made with an API key (§8). An agent from before them answers `unknown method`, so a key reads nothing from it.

| Method | Params | Result |
|---|---|---|
| `files.redacted` | `{"stack"}` | As `files`, secrets hidden. |
| `plan.redacted` | `{"stack","files"?,"proposal"?}` | As `plan`, secrets hidden; no `restore`. It asks no registry about an image, since a key's files could name one after a secret. |
| `proposals.redacted`, `proposal.redacted`, `history.redacted` | as without the suffix | As without the suffix, secrets hidden. A rollback's `reason` is the one scrubbed at rollback time. |
| `deploy.redacted` | `{"stack","files"?,"planHash","skipSnapshot"?,"by"?,"proposal"?}` | As `deploy`, the `reason` or error scrubbed; no `restore`. |
| `backups.redacted` | `{"stack"}` | As `backups`, with every error text and a drill's `reason` replaced. |
| `proposals.create` | `{"stack","files","author"}` | The proposal, source `api`. Text files only: no deletes, no env or secret files, none Git owns. |
| `logs.tail` | `{"stack","container","tail"?:100}` | `{"lines":[…]}`, timestamped, at most 500 lines and 256 KiB, secrets hidden. The container, by name or ID, must be the stack's. |

**Secrets** here are the values, 4 characters or longer (`true` and `false` excepted), in the stack's env files (`.env`, `*.env`, `.env.*` and whatever `env_file` names, relative to the compose file that names it) and Compose secret files, as they are now, as its history and waiting proposals keep them, and as the request brings them. Env files are returned as `NAME=__warpdock_hidden__` lines, without comments; elsewhere each value is replaced by `__warpdock_hidden__`. No method takes a file holding that marker.

`files` values are UTF-8 text. File names are relative slash paths inside the stack directory, at most 5 deep, with no `..`, `.git` or set-aside directory in them. A plan refuses files inside a directory a container bind-mounts read-write.

## 4. Hub internal API (web → hub)

`Authorization: Bearer <WARPDOCK_INTERNAL_KEY>` on every request; the reverse proxy never routes `/internal/*`. Web checks the user's permissions before calling.

- `POST /internal/channels/{id}/test` sends a test alert: `200`, `404`, or `502 {"error"}` when delivery failed.
- `GET /internal/agents` → `{"agents":[{"id","hello":{…},"connectedAt"}]}`: connected agents.
- `POST /internal/agents/{id}/call` with `{"method","params"}` → `200 {"result":…}`, `502 {"error"}` when the agent refused, `413` when the call does not fit in a frame, `503` when it is offline, `504` on timeout. Timeouts: `deploy`, `updates.pull` and `hook` 30 min, `updates.check` and `git.check` 5 min, `plan` 10 min, `action` and `container` 5 min, others 1 min.
- `POST /internal/streams` with `{"agent","method":"logs"|"exec"|"deploy"|"stats","params"}` → `{"ticket"}`, valid once, for 30 s.

## 5. Streams

1. Web gets a ticket (§4) and hands it to the browser.
2. The browser opens `GET /stream?ticket=…`. Its `Origin` must equal `WARPDOCK_PUBLIC_URL`.
3. The hub sends the agent a `stream` frame. The agent dials `GET /agent/stream/<id>` with its token within 10 s; only the agent the stream was asked of is accepted.
4. The hub then copies frames both ways, keeping their type, until either side closes, and pings both every 20 s.

| Method | Params | Agent → browser | Browser → agent |
|---|---|---|---|
| `logs` | `{"container","tail"?:200,"follow"?:true,"timestamps"?:false}` | binary frames of log output; with `timestamps`, each line starts with its RFC 3339 time (UTC) and a space | nothing |
| `exec` | `{"container","cmd"?:["sh"]}` | binary terminal output | binary keystrokes; text `{"resize":[cols,rows]}` |
| `stats` | `{"container"}` | one binary frame about every second, `{"cpu" (percent of one core),"memory","memoryLimit","rx","tx"}`; bytes, `rx` and `tx` since the container started | nothing |
| `deploy` | `{"stack","id"?,"wait"?}` | one binary frame per line of the deploy's log, `{"t","msg","level"?:"warn"\|"error"}`; it follows the log while the deploy runs and closes when it ends. Without `id`: the running deploy, else the newest. `wait`: wait up to 15 s for one to start. | nothing |

When a stream cannot start or fails, the agent sends one text frame `{"error":"…"}` before closing; its output is always binary.

`exec` goes through the guard like everything else: a shell into a container that holds extra rights from `policy.yaml` is refused unless the stack has `exec: true`.

## 6. Alerts

The hub sends each new event to every channel of the agent's workspace, trying three times.

| `channels.type` | `config` (clear) | `secret` (sealed) |
|---|---|---|
| `webhook` | `{}` | `{"url","signingSecret"}` |
| `telegram` | `{"chatId"}` | `{"botToken"}` |
| `discord`, `slack` | `{}` | `{"webhookUrl"}` |
| `ntfy` | `{"server","topic"}` | `{"token"}` |
| `email` | `{"to"}` | `{}` (SMTP comes from the hub's `WARPDOCK_SMTP_*`) |

`secret` is `v1:<base64url nonce>:<base64url ciphertext||tag>`, AES-256-GCM with key = SHA-256 of `WARPDOCK_INTERNAL_KEY` ([fixture](fixtures/secret-envelope.json)).

A webhook gets `{"kind","title","body","host"?,"stack"?,"url","timestamp"}` with `X-Warpdock-Event` and `X-Warpdock-Timestamp`; with a signing secret also `X-Warpdock-Signature: sha256=<hex HMAC-SHA256(secret, timestamp + "." + body)>`.

The hub refuses to connect to private, loopback and link-local addresses, checked after DNS, and follows no redirects. SMTP is the operator's own setting and may be local.

## 7. Deploy hooks: `POST /hooks/{id}`

Public, routed to the hub by the proxy. Web creates the `hooks` row: a random 32-byte secret, shown once and stored sealed like a channel's (§6), and the stack and mode it is for.

- The body is read up to 1 MiB (`413` past it) and otherwise ignored: a hook can only make the host check sources the stack already has, never send it files.
- Accepted credentials: `X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the raw body>` (GitHub, Gitea, Forgejo), `X-Gitlab-Token: <secret>`, or `Authorization: Bearer <secret>`, compared in constant time. An unknown hook and a bad credential both get `401`.
- `503` when the agent is offline; otherwise `202` at once. The hub then calls the agent's `hook` method (§3) and writes `last_used_at`. While one call runs, further requests for the same hook coalesce into a single call after it.

## 8. REST API: `/api/v1`, on the web app

`Authorization: Bearer wdk_…` on every request; cookies are ignored. A key acts as its member, with that member's role and stacks as they are now, narrowed by the key's scope (`read` < `propose` < `deploy`). `{host}` is a host's ID from `GET /stacks`.

| Request | Scope | Body or query | Answer |
|---|---|---|---|
| `GET /stacks` | read | | `{"hosts":[{"id","name","error","stacks":[…],"containers":[…]}]}` |
| `GET /stacks/{host}/{stack}/history` | read | | `{"deploys":[…]}` |
| `GET /stacks/{host}/{stack}/proposals` | read | | `{"proposals":[…]}` |
| `GET /stacks/{host}/{stack}/backups` | read | | as the agent's `backups.redacted` |
| `GET /stacks/{host}/{stack}/logs` | read | `?container=&tail=100` | `{"lines":[…]}` |
| `GET /stacks/{host}/{stack}/files` | propose | | `{"files":{"name":"text"}}` |
| `GET /stacks/{host}/{stack}/proposals/{id}` | propose | | the proposal and its files |
| `POST /stacks/{host}/{stack}/plan` | propose | `{"files"?}` or `{"proposal"?}` | the plan, with `hash` |
| `POST /stacks/{host}/{stack}/proposals` | propose | `{"files"}` | the proposal |
| `POST /stacks/{host}/{stack}/deploy` | deploy | `{"planHash","files"?,"proposal"?,"skipSnapshot"?}` | `{"id","outcome","reason"?}`, when the deploy is over |
| `POST /stacks/{host}/{stack}/action` | deploy | `{"op":"start"\|"stop"\|"restart"}` | `{}` |

Beyond the scope, the member's role must allow it, as in the panel: reading files, planning, proposing and deploying need the right to deploy, history and logs the right to read logs. Errors are `{"error"}`: `400` a bad body, `401` no valid key, `403` not allowed, `404` not found, `501` the host's agent is too old, `502`–`504` from the host (§4).
