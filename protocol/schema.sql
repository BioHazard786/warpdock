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
