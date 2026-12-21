import { Database } from "bun:sqlite";
import path from "node:path";

import { describe, expect, it } from "vitest";

import { createDb } from "./client";
import { migrateOrRefuse } from "./migrate";

const folder = path.join(process.cwd(), "drizzle");

const open = () => {
  const sqlite = new Database(":memory:");
  return { db: createDb(sqlite), sqlite };
};

describe("the migration guard", () => {
  it("migrates a new database, and again without changing it", () => {
    const { db, sqlite } = open();
    migrateOrRefuse(db, sqlite, folder);
    migrateOrRefuse(db, sqlite, folder);
    const rows = sqlite
      .query("SELECT count(*) AS n FROM __drizzle_migrations")
      .get() as { n: number };
    expect(rows.n).toBeGreaterThan(0);
  });

  it("refuses a database a newer release has migrated", () => {
    const { db, sqlite } = open();
    migrateOrRefuse(db, sqlite, folder);
    sqlite.run(
      "INSERT INTO __drizzle_migrations (hash, created_at) VALUES ('x', 99999999999999)"
    );
    expect(() => migrateOrRefuse(db, sqlite, folder)).toThrow(
      "Downgrading is not supported"
    );
  });
});
