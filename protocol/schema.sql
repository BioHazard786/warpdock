-- The tables the hub reads and writes. The web app's Drizzle schema owns the database and must
-- produce exactly these columns (web/src/db/schema.ts); the hub's tests apply this file.
CREATE TABLE agents (
  id              TEXT PRIMARY KEY,
  organization_id TEXT NOT NULL,
  name            TEXT NOT NULL,
  token_hash      TEXT NOT NULL UNIQUE, -- hex SHA-256 of the agent token
  created_at      INTEGER NOT NULL,     -- unix ms
  last_seen_at    INTEGER               -- unix ms, written by the hub only
);

-- Where a workspace's alerts go. Written by the web app; the hub reads them to deliver.
CREATE TABLE channels (
  id              TEXT PRIMARY KEY,
  organization_id TEXT NOT NULL,
  name            TEXT NOT NULL,
  type            TEXT NOT NULL,  -- webhook, telegram, discord, slack, ntfy, email
  config          TEXT NOT NULL,  -- JSON, in the clear
  secret          TEXT,           -- sealed JSON (PROTOCOL.md §6)
  created_at      INTEGER NOT NULL
);

-- What happened on the hosts. Written by the hub only, each event once.
CREATE TABLE events (
  id              TEXT PRIMARY KEY, -- <agent id>/<event id>
  organization_id TEXT NOT NULL,
  agent_id        TEXT,             -- null once the host is removed
  kind            TEXT NOT NULL,
  stack           TEXT,
  container       TEXT,
  deploy          TEXT,
  text            TEXT NOT NULL,
  created_at      INTEGER NOT NULL  -- unix ms, when it happened on the host
);

-- Deploy hooks: a URL a CI or Git host calls to make a stack check for new commits or images.
-- Written by the web app; the hub reads them and writes last_used_at.
CREATE TABLE hooks (
  id              TEXT PRIMARY KEY,  -- in the hook's URL
  organization_id TEXT NOT NULL,
  agent_id        TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
  stack           TEXT NOT NULL,
  mode            TEXT NOT NULL,     -- propose or auto, for a stack without Git
  secret          TEXT NOT NULL,     -- sealed (PROTOCOL.md §6): the HMAC key or token
  created_at      INTEGER NOT NULL,
  last_used_at    INTEGER            -- unix ms, written by the hub
);
