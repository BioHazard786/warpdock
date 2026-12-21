#!/usr/bin/env bash
# Makes the upgrade fixtures for one release tag: the host state (DataDir + stacks) its real agent
# wrote, and the web database its own migrations produce (shared with the hub, as in production). Needs Docker, go, bun, jq, sqlite3, curl.
#
#   tools/make-fixtures.sh v0.4.0      # writes engine/testdata/upgrade/v0.4.0.tar.gz
#
# Not part of CI: fixtures are made once per release and committed. The agent and hub are built from
# the tag itself and driven through the hub's internal API, so the files are what that release writes.
set -euo pipefail

tag=${1:?usage: make-fixtures.sh vX.Y.Z}
minor=$(echo "$tag" | sed -E 's/^v[0-9]+\.([0-9]+)\..*/\1/')
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
port=$((20000 + RANDOM % 20000))
key=fixture-internal-key-fixture-internal-key
token=wda_fixturefixturefixturefixturefixturefixture00
stack=fxup
hubpid= agentpid=

cleanup() {
  [ -n "$agentpid" ] && kill "$agentpid" 2>/dev/null || true
  [ -n "$hubpid" ] && kill "$hubpid" 2>/dev/null || true
  docker compose -p "$stack" down -v >/dev/null 2>&1 || true
  docker volume rm -f "${stack}_data" >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

echo "== $tag: building from the tag"
mkdir "$work/src"
git -C "$root" archive "$tag" | tar -x -C "$work/src"
(cd "$work/src/engine" && go build -o "$work/hub" ./cmd/warpdock-hub && go build -o "$work/agent" ./cmd/warpdock-agent)

echo "== $tag: database (the tag's own migrations, then a workspace, a member and the agent)"
db="$work/warpdock.db"
(cd "$root/web" && bun -e "
import { Database } from 'bun:sqlite';
import { drizzle } from 'drizzle-orm/bun-sqlite';
import { migrate } from 'drizzle-orm/bun-sqlite/migrator';
const sqlite = new Database('$db', { create: true });
migrate(drizzle(sqlite), { migrationsFolder: '$work/src/web/drizzle' });
")
hash=$(printf %s "$token" | sha256sum | cut -d' ' -f1)
sqlite3 "$db" "
INSERT INTO organization (id, name, slug, created_at) VALUES ('org', 'Fixture', 'fixture', 1700000000000);
INSERT INTO user (id, name, email) VALUES ('u1', 'Fixture Owner', 'owner@fixture.test');
INSERT INTO member (id, organization_id, user_id, role, created_at) VALUES ('m1', 'org', 'u1', 'owner', 1700000000000);
INSERT INTO agents (id, organization_id, name, token_hash, created_at) VALUES ('fx', 'org', 'fixture', '$hash', 1700000000000);"

mkdir -p "$work/data" "$work/stacks" "$work/dest"
cat > "$work/backup.yaml" <<EOF
password: fixture password fixture
destination: { folder: $work/dest }
EOF
chmod 600 "$work/backup.yaml"

echo "== $tag: starting hub and agent"
WARPDOCK_HUB_PORT=$port WARPDOCK_INTERNAL_KEY=$key WARPDOCK_PUBLIC_URL=http://127.0.0.1:$port \
  WARPDOCK_DB_PATH=$db "$work/hub" > "$work/hub.log" 2>&1 &
hubpid=$!
WARPDOCK_HUB_URL=ws://127.0.0.1:$port/agent/ws WARPDOCK_AGENT_TOKEN=$token \
  WARPDOCK_POLICY=$work/none.yaml WARPDOCK_STACKS_DIR=$work/stacks WARPDOCK_DATA_DIR=$work/data \
  WARPDOCK_HEALTH_WINDOW=3s WARPDOCK_BACKUP_CONFIG=$work/backup.yaml "$work/agent" > "$work/agent.log" 2>&1 &
agentpid=$!

call() { # method, params-json -> result json
  curl -fsS -X POST "http://127.0.0.1:$port/internal/agents/fx/call" \
    -H "Authorization: Bearer $key" -H 'Content-Type: application/json' \
    -d "{\"method\":\"$1\",\"params\":$2}" --max-time 300 | jq -c .result
}
for _ in $(seq 60); do
  curl -fsS "http://127.0.0.1:$port/internal/agents" -H "Authorization: Bearer $key" | grep -q fixture 2>/dev/null && break
  curl -fsS "http://127.0.0.1:$port/internal/agents" -H "Authorization: Bearer $key" | grep -q '"id":"fx"' && break
  sleep 0.5
done

compose() { # v: what the app writes, so each deploy changes the stack
  jq -cn --arg v "$1" '{"compose.yaml": ("services:\n  app:\n    image: busybox\n    command: [\"sh\", \"-c\", \"echo " + $v + " > /data/v; sleep 3600\"]\n    volumes: [\"data:/data\"]\nvolumes:\n  data: {}\n")}'
}
deploy() {
  files=$(compose "$1")
  plan=$(call plan "{\"stack\":\"$stack\",\"files\":$files}")
  call deploy "{\"stack\":\"$stack\",\"files\":$files,\"planHash\":$(echo "$plan" | jq .hash),\"by\":\"fixture\"}"
}

echo "== $tag: two deploys (an undo point with data)"
deploy v1
sleep 1
deploy v2

if [ "$minor" -ge 2 ]; then
  echo "== $tag: update policy"
  call updates.policy "{\"stack\":\"$stack\",\"policy\":{\"auto\":false,\"window\":\"02:00-04:00\",\"minAge\":\"24h\"}}" > /dev/null
fi
if [ "$minor" -ge 4 ]; then
  echo "== $tag: a proposal"
  call proposals.create "{\"stack\":\"$stack\",\"author\":\"fixture\",\"files\":$(compose v3)}" > /dev/null
fi
if [ "$minor" -ge 5 ]; then
  echo "== $tag: a backup"
  call backups.run "{\"stack\":\"$stack\",\"by\":\"fixture\"}" > /dev/null
  for _ in $(seq 120); do
    [ "$(call backups "{\"stack\":\"$stack\"}" | jq -r '.running // empty')" = "" ] && break
    sleep 1
  done
fi

echo "== $tag: stopping"
call action "{\"stack\":\"$stack\",\"op\":\"down\"}" > /dev/null
kill "$agentpid" "$hubpid"; wait "$agentpid" "$hubpid" 2>/dev/null || true
agentpid= hubpid=
[ "$minor" -ge 5 ] && cp -r "$work/dest" "$work/data/fixture-dest"

out="$root/engine/testdata/upgrade"
mkdir -p "$out"
tar -C "$work" -czf "$out/$tag.tar.gz" data stacks
echo "== $tag: wrote $out/$tag.tar.gz ($(du -h "$out/$tag.tar.gz" | cut -f1))"

echo "== $tag: web database"
sqlite3 "$db" 'PRAGMA wal_checkpoint(TRUNCATE);' > /dev/null
mkdir -p "$root/web/src/test/upgrade"
gzip -c "$db" > "$root/web/src/test/upgrade/$tag.db.gz"
echo "== $tag: wrote web/src/test/upgrade/$tag.db.gz"
