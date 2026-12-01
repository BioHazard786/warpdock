# Warpdock contracts

Three programs talk here: the **web** app (dashboard, users, permissions), the **hub** (Go, relays to agents), and one **agent** per Docker host (Go, the only program that touches Docker). Web and hub share one SQLite file and talk over HTTP on a private network. Agents dial the hub and never accept connections.

```
browser ── web ──(internal HTTP)── hub ◀──(WebSocket, agent dials)── agent ── guard ── docker.sock
   └──────────(stream WebSocket, with a ticket)──┘
```

## 1. Database

- Web owns the schema (Drizzle). The hub needs `agents` exactly as in [`schema.sql`](schema.sql) and refuses to start without it.
- The hub writes only `agents.last_seen_at`. Timestamps are unix milliseconds.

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

While an agent is connected the hub writes `agents.last_seen_at` every 20 s. A newer connection with the same token replaces the older one.

### Methods

Parameters are checked by the agent; its guard and the host's `policy.yaml` decide what Docker may do whatever the hub asks.

| Method | Params | Result |
|---|---|---|
| `inventory` | `{}` | `{"stacks":[{"name","managed","workingDir","containers":[{"id","name","service","image","state","health"}]}]}`. `managed` stacks have a directory under the agent's stacks root; the others were started by something else and are read-only. |
| `host` | `{}` | `{"name","os","arch","docker","version","readOnly","cpus","cpuPercent","load":[1m,5m,15m],"memTotal","memUsed","diskTotal","diskUsed","uptime"}`: bytes, seconds; the disk is the one the stacks are on |
| `files` | `{"stack"}` | `{"files":{"compose.yaml":"…",".env":"…"}}`: regular files directly in the stack directory, up to 1 MiB each and 4 MiB in all |
| `plan` | `{"stack","files"?}` | `engine/internal/stack.Plan`. Without `files` it plans the files on disk (drift check). |
| `deploy` | `{"stack","files"?,"planHash","skipSnapshot"?}` | `{"id","outcome":"deployed"\|"rolled-back","reason"?}`. Runs to the end even if the connection drops. |
| `deploy.status` | `{"stack"}` | `{"running":bool,"last"?:{…deploy result},"error"?}` |
| `action` | `{"stack","op":"start"\|"stop"\|"restart"\|"down"}` | `{}`. `down` keeps volumes. |
| `container` | `{"container","op":"start"\|"stop"\|"restart"}` | `{}`. Only containers of a stack. |

`files` values are UTF-8 text. File names are plain names in the stack directory (no `/`).

## 4. Hub internal API (web → hub)

`Authorization: Bearer <WARPDOCK_INTERNAL_KEY>` on every request; the reverse proxy never routes `/internal/*`. Web checks the user's permissions before calling.

- `GET /internal/agents` → `{"agents":[{"id","hello":{…},"connectedAt"}]}`: connected agents.
- `POST /internal/agents/{id}/call` with `{"method","params"}` → `200 {"result":…}`, `502 {"error"}` when the agent refused, `413` when the call does not fit in a frame, `503` when it is offline, `504` on timeout. Timeouts: `deploy` 30 min, `plan` 10 min, `action` and `container` 5 min, others 1 min.
- `POST /internal/streams` with `{"agent","method":"logs"|"exec","params"}` → `{"ticket"}`, valid once, for 30 s.

## 5. Streams

1. Web gets a ticket (§4) and hands it to the browser.
2. The browser opens `GET /stream?ticket=…`. Its `Origin` must equal `WARPDOCK_PUBLIC_URL`.
3. The hub sends the agent a `stream` frame. The agent dials `GET /agent/stream/<id>` with its token within 10 s; only the agent the stream was asked of is accepted.
4. The hub then copies frames both ways, keeping their type, until either side closes, and pings both every 20 s.

| Method | Params | Agent → browser | Browser → agent |
|---|---|---|---|
| `logs` | `{"container","tail"?:200,"follow"?:true,"timestamps"?:false}` | binary frames of log output; with `timestamps`, each line starts with its RFC 3339 time (UTC) and a space | nothing |
| `exec` | `{"container","cmd"?:["sh"]}` | binary terminal output | binary keystrokes; text `{"resize":[cols,rows]}` |

When a stream cannot start or fails, the agent sends one text frame `{"error":"…"}` before closing; its output is always binary.

`exec` goes through the guard like everything else: a shell into a container that holds extra rights from `policy.yaml` is refused unless the stack has `exec: true`.
