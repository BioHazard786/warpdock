# Warpdock contracts

Three programs talk here: the **web** app (dashboard, users, permissions), the **hub** (Go, relays to agents), and one **agent** per Docker host (Go, the only program that touches Docker). Web and hub share one SQLite file and talk over HTTP on a private network. Agents dial the hub and never accept connections.

```
browser ── web ──(internal HTTP)── hub ◀──(WebSocket, agent dials)── agent ── guard ── docker.sock
   └──────────(stream WebSocket, with a ticket)──┘
```

## 1. Database

- Web owns the schema (Drizzle). The hub needs the tables in [`schema.sql`](schema.sql) exactly, and refuses to start without `agents`.
- The hub writes `agents.last_seen_at` and `events`, and reads `channels`. Timestamps are unix milliseconds.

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

Event kinds: `deploy.rolled-back`, `deploy.stuck`, `update.deployed`, `update.rolled-back`, `update.skipped`, `update.failed`, `container.unhealthy`, `container.crashing` from agents; `host.offline` (gone for 2 minutes) and `host.online` made by the hub.

While an agent is connected the hub writes `agents.last_seen_at` every 20 s. A newer connection with the same token replaces the older one.

### Methods

Parameters are checked by the agent; its guard and the host's `policy.yaml` decide what Docker may do whatever the hub asks.

| Method | Params | Result |
|---|---|---|
| `inventory` | `{}` | `{"stacks":[{"name","managed","workingDir","updates"?,"containers":[{"id","name","service","image","state","health","ports"?:["8080→80/tcp"],"urls"?:["https://…"]}]}]}`. `managed` stacks have a directory under the agent's stacks root; the others were started by something else and are read-only. `updates`: newer images waiting. `urls`: sites Traefik or caddy-docker-proxy labels route to the container. |
| `host` | `{}` | `{"name","os","arch","docker","version","readOnly","cpus","cpuPercent","load":[1m,5m,15m],"memTotal","memUsed","diskTotal","diskUsed","uptime"}`: bytes, seconds; the disk is the one the stacks are on |
| `files` | `{"stack"}` | `{"files":{"compose.yaml":"…",".env":"…"}}`: regular files directly in the stack directory, up to 1 MiB each and 4 MiB in all |
| `plan` | `{"stack","files"?,"restore"?}` | `engine/internal/stack.Plan`. Without `files` it plans the files on disk (drift check). With `restore: {"id","data"}` (never with `files`) it plans undoing deploy `id` of the history: the files from before it, the images the stack ran then, and with `data` its volumes and directories. |
| `deploy` | `{"stack","files"?,"planHash","skipSnapshot"?,"by"?,"restore"?}` | `{"id","outcome":"deployed"\|"rolled-back","reason"?}`. Runs to the end even if the connection drops. `by` is the panel's user ID, kept in the history. |
| `deploy.status` | `{"stack"}` | `{"running":bool,"last"?:{…deploy result},"error"?}`. After an agent restart, `last` is the newest history entry. |
| `history` | `{"stack"}` | `{"deploys":[{"id","outcome":"deployed"\|"rolled-back"\|"interrupted","reason"?,"trigger":"deploy","by"?,"started","finished","changes":[…plan changes],"files":[names the deploy wrote],"data":bool}]}`, newest first, at most 20. `data`: the volumes and directories from before the deploy are still kept. `interrupted`: the agent stopped before changing anything. |
| `updates` | `{"stack"}` | `{"policy":{"auto","window","minAge"},"checked","error"?,"updates":[{"service","image","current","latest","since","held"}],"held":[digests],"last"?:{"at","outcome","detail"?,"deploy"?}}`: what the host last found; asks no registry. `held`: an update that rolled back or was undone, which auto-update skips. |
| `updates.check` | `{"stack"}` | Same, after asking the registries (one lookup per image). |
| `updates.pull` | `{"stack","services":[…]}` | Same. Pulls the newest image for those services; nothing restarts until the next deploy, whose plan lists them. |
| `updates.policy` | `{"stack","policy":{"auto","window":"HH:MM-HH:MM","minAge":"24h"}}` | Same. `window` is UTC. With `auto`, the agent checks, pulls and deploys inside the window, once a day, images it has known for `minAge`, unless the stack's files have drifted. |
| `action` | `{"stack","op":"start"\|"stop"\|"restart"\|"down"}` | `{}`. `down` keeps volumes. |
| `container` | `{"container","op":"start"\|"stop"\|"restart"}` | `{}`. Only containers of a stack. |

`files` values are UTF-8 text. File names are plain names in the stack directory (no `/`).

## 4. Hub internal API (web → hub)

`Authorization: Bearer <WARPDOCK_INTERNAL_KEY>` on every request; the reverse proxy never routes `/internal/*`. Web checks the user's permissions before calling.

- `POST /internal/channels/{id}/test` sends a test alert: `200`, `404`, or `502 {"error"}` when delivery failed.
- `GET /internal/agents` → `{"agents":[{"id","hello":{…},"connectedAt"}]}`: connected agents.
- `POST /internal/agents/{id}/call` with `{"method","params"}` → `200 {"result":…}`, `502 {"error"}` when the agent refused, `413` when the call does not fit in a frame, `503` when it is offline, `504` on timeout. Timeouts: `deploy` 30 min, `plan` 10 min, `action` and `container` 5 min, others 1 min.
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

