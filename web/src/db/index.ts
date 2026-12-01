import { Database } from "bun:sqlite";
import { mkdirSync } from "node:fs";
import path from "node:path";

import { migrate } from "drizzle-orm/bun-sqlite/migrator";

import { createDb } from "./client";

const file = process.env.WARPDOCK_DB_PATH || "./data/warpdock.db";
mkdirSync(path.dirname(file), { recursive: true });
const sqlite = new Database(file, { create: true });
// WAL + busy_timeout let the Go engine write to the same file concurrently.
sqlite.run("PRAGMA journal_mode = WAL");
sqlite.run("PRAGMA busy_timeout = 5000");
sqlite.run("PRAGMA foreign_keys = ON");

export const db = createDb(sqlite);

migrate(db, {
  migrationsFolder:
    process.env.MIGRATIONS_DIR ?? path.join(process.cwd(), "drizzle"),
});
