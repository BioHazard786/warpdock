# Security review: scope

For whoever reviews the release candidate. Start with [how Warpdock is secured](../security.md) (the claims) and [the threat model](THREAT-MODEL.md) (who attacks what). Reporting channel for findings: [SECURITY.md](../../SECURITY.md).

## The claim to break

A fully compromised **panel** (web and hub, database included) cannot do on a host more than an unprivileged container can, under the host's default policy, and cannot delete off-site backups within their lock. Everything else is defence in depth.

## In scope

| Area | Where | What to try |
|---|---|---|
| The guard and the policy | `engine/internal/guard`, `engine/internal/policy`, `engine/internal/stack/load.go` | Get a container, volume, network, mount, namespace or image the policy forbids, through a compose file, a Docker request the agent makes, or timing between the plan and the guard. The escape corpus (`engine/internal/stack/escape_test.go`) lists the classes already covered. |
| Agent frames | `engine/internal/agent`, `protocol/PROTOCOL.md` §3, §5 | Any method that does more than its parameters say, path handling in stack names and file names, log and shell streams, the event outbox. |
| Hub and the internal API | `engine/internal/hub` | Reach `/internal/*` from outside, cross agents or workspaces, abuse tickets, `Origin` checks, hooks (`POST /hooks/{id}`), the alert channels' SSRF guard. |
| Web authorization | `web/src/server/domain`, `web/src/server/functions` | A call that skips the role or per-stack grant check, across workspaces; sessions, two-factor, OIDC sign-in, invitations. |
| API keys and redaction | `web/src/server/api`, `engine/internal/stack/redact.go` | A secret in an env file or Compose secret file that comes back through a key, a plan, history, a proposal, logs or an error. |
| Backups | `engine/internal/backup`, `engine/internal/stack/backup.go`, `drill.go` | Delete or shorten a copy through the agent or the panel; make a drill touch the host, the network or another stack; restore a copy to escape the policy. |
| Git and hooks | `engine/internal/stack/git.go` | A repository that plants a symlink, a path outside the stack, or credentials; trust-on-first-use of the SSH host key. |
| CLI, Action, MCP | `engine/internal/cli`, `action.yml` | Send a key to the wrong place, follow a symlink out of the uploaded folder. |
| Upgrades | `engine/internal/stack/format.go`, `web/src/db/migrate.ts` | State from an older or newer release that makes a new binary act outside its rules. |

## Out of scope

- Docker, the kernel and the host OS themselves.
- A compromised host (root on the host can edit the policy: stated in the model).
- Malicious images: the guard limits what a container may ask for, not what its code does.
- Stacks the host's policy grants extra rights to.
- Denial of service by someone who is allowed to stop stacks.

## How to start

```bash
make review          # vet, race tests, the escape corpus, govulncheck and bun audit, output in review/
make test-docker     # the guard and deploy loop against a real Docker daemon (long)
make test-upgrade    # older releases' state against this release
```

The release candidate is the tag `v0.6.0-rc1`; images are `ghcr.io/biohazard786/warpdock-{web,hub,agent,cli}:v0.6.0-rc1`.
