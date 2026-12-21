import type { Database } from "bun:sqlite";
import { readFileSync } from "node:fs";
import path from "node:path";

import { migrate } from "drizzle-orm/bun-sqlite/migrator";

import type { Db } from "./client";

/**
 * Applies the migrations in `folder`, unless the database already carries one this build does not
 * have: an older panel must not run against a newer schema. Drizzle records each migration with
 * its journal timestamp, so the newest one in the database is compared with the newest in the journal.
 */
export const migrateOrRefuse = (
  db: Db,
  sqlite: Database,
  folder: string
): void => {
  const journal = JSON.parse(
    readFileSync(path.join(folder, "meta", "_journal.json"), "utf-8")
  ) as { entries: { when: number }[] };
  const newest = Math.max(...journal.entries.map((e) => e.when));
  let at: number | null = null;
  try {
    at =
      sqlite
        .query<{ at: number | null }, []>(
          "SELECT max(created_at) AS at FROM __drizzle_migrations"
        )
        .get()?.at ?? null;
  } catch {
    // No such table yet: a new database.
  }
  if (at !== null && at > newest) {
    throw new Error(
      "The database was migrated by a newer Warpdock than this one. Downgrading is not supported: run the newer release, or restore a backup of the database."
    );
  }
  migrate(db, { migrationsFolder: folder });
};
