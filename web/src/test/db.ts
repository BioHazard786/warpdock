import { Database } from "bun:sqlite";
import path from "node:path";

import { migrate } from "drizzle-orm/bun-sqlite/migrator";

import { createDb } from "@/db/client";
import type { Db } from "@/db/client";

/** Fresh in-memory database with every migration in ./drizzle applied. */
export const createTestDb = (): Db => {
  const sqlite = new Database(":memory:");
  sqlite.run("PRAGMA foreign_keys = ON");
  const db = createDb(sqlite);
  migrate(db, { migrationsFolder: path.join(process.cwd(), "drizzle") });
  return db;
};
