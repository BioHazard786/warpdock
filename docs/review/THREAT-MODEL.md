# Threat model

## Assets

| Asset | Held by | Worst loss |
|---|---|---|
| Root on a Docker host | `docker.sock`, in the agent only | An attacker runs anything on the host |
| Other stacks' data | Volumes and folders on the host | Another client's data is read or replaced |
| Secrets in stack files | The host's stack directories | A password or key reaches someone who should not have it |
| Off-site backups | The bucket, and `backup.yaml` on the host | Copies deleted, or read by someone without the password |
| The panel's database | Web and hub's shared SQLite file | Sessions, members, hashed API keys and agent tokens, sealed channel secrets |

## Attackers

| Attacker | Starts with | Boundary that should hold |
|---|---|---|
| A person in a client workspace | A role (viewer, client, editor) in one workspace | Other workspaces, stacks outside their grants, anything above their role |
| An editor | The right to deploy files | The host's policy: the compose file cannot reach beyond its stack |
| A leaked API key | A `read`, `propose` or `deploy` key | The key's scope; no shell, no secrets, no hosts, members, channels or grants |
| A fully compromised panel | Code execution in web and hub, the database, the internal key | The guard on each host and the policy, `backup.yaml` and the lock |
| A malicious Git repository or image | Files or an image a stack names | No checkout (so no symlinks), the same plan, policy, guard and health gate as any deploy |
| Someone on the network | A route to the proxy | Authentication on every endpoint but sign-in and the signed hooks; `/internal/*` and agent sockets not exposed |
| A stolen agent token | One host's token | That host's stream and replies only; revoked within 20 seconds of removing the host |
| A stolen bucket key | The agent's S3 key | Locked copies stay; hiding them with delete markers is recoverable with `restore --at` |

## Not defended

Root on the host; what an image's own code does; stacks granted rights in `policy.yaml`; secrets typed into `compose.yaml`; a `deploy` key's reach (it can run a container that prints any file of the stack). See [what this does not protect against](../security.md#what-this-does-not-protect-against).

## Where each claim is tested

| Claim | Test |
|---|---|
| A compose file cannot ask for what the policy forbids, at plan time and in the guard | `engine/internal/stack/escape_test.go` (`TestEscapeCorpus`, Docker), `engine/internal/guard`, `engine/internal/policy` |
| Rollback, undo and recovery after a crash | `engine/internal/stack/deploy_test.go`, `audit_test.go`, `TestRecoverAfterCrashAtEveryPhase` |
| Per-stack grants and workspaces | `web/src/server/domain/grants.test.ts` (fails when a server function lacks the check) |
| Keys get redacted answers | `engine/internal/stack/redact_test.go`, `redact_docker_test.go`, `web/src/server/api/v1.test.ts` |
| Copies survive the bucket key | `engine/internal/backup/lock_docker_test.go` (MinIO with Object Lock) |
| Drills run isolated | `engine/internal/stack/drill_test.go`, `backup_docker_test.go` |
| The protocol does not change inside v1 | `engine/internal/agent/contract_test.go` |
| Older state and databases still work, newer ones are refused | `engine/internal/stack/upgrade_test.go`, `format_test.go`, `web/src/db/migrate.test.ts` |
