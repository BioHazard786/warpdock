# Local development

Go 1.27 and Bun. The same `.env` at the repository root serves every process.

```bash
cp .env.example .env
cd web && bun install && cd ..
```

Set the two secrets, `WARPDOCK_PUBLIC_URL=http://localhost:3000` and `WARPDOCK_DB_PATH` to an absolute path both processes can reach. Then, in separate terminals, `make dev-web`, `make dev-hub`, and (with a token from **Hosts** in `.env`) `make dev-agent`. The Vite dev server forwards agent and stream WebSockets, and deploy hooks, to the hub.

After editing `web/src/db/schema.ts`, run `cd web && bun run db:generate`, and keep `protocol/schema.sql` in step with the `agents` table. `make test` runs the unit tests; `make test-docker` runs the guard, deploy and agent tests against your Docker daemon (a few minutes; it creates and removes throwaway containers).

## Upgrade tests

`engine/testdata/upgrade/<tag>.tar.gz` and `web/src/test/upgrade/<tag>.db.gz` hold, for every release since v0.1.0, the host state that release's own agent wrote and the database its own migrations made. `make test-upgrade` starts the current code on each and checks it reads them, and that starting twice changes nothing.

After a release is tagged, add its fixtures with `tools/make-fixtures.sh vX.Y.Z` (needs Docker, Go, Bun, `jq` and `sqlite3`; it builds that tag's hub and agent, drives them through the hub's internal API and saves what they wrote), and commit them. The tests find fixtures by file name, so there is no list to edit.
