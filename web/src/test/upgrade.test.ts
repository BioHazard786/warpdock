import { Database } from "bun:sqlite";
import { mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { gunzipSync } from "node:zlib";

import { describe, expect, it } from "vitest";

import { createDb } from "@/db/client";
import { migrateOrRefuse } from "@/db/migrate";

// What an earlier release's own migrations made, plus a workspace, a member and a host
// (tools/make-fixtures.sh). Adding a release's fixture file adds it here.
const fixtures = path.join(process.cwd(), "src", "test", "upgrade");
const tags = readdirSync(fixtures)
  .filter((f) => f.endsWith(".db.gz"))
  .map((f) => f.replace(".db.gz", ""));

// The columns the hub reads (engine/internal/store CheckSchema): a migrated database must have them.
const HUB_TABLES = {
  agents: "id, organization_id, name, token_hash, created_at, last_seen_at",
  channels: "id, organization_id, name, type, config, secret, created_at",
  events:
    "id, organization_id, agent_id, kind, stack, container, deploy, text, created_at",
  hooks:
    "id, organization_id, agent_id, stack, mode, secret, created_at, last_used_at",
};

const open = (tag: string) => {
  const dir = mkdtempSync(path.join(tmpdir(), "wd-upgrade-"));
  const file = path.join(dir, `${tag}.db`);
  writeFileSync(
    file,
    gunzipSync(readFileSync(path.join(fixtures, `${tag}.db.gz`)))
  );
  return new Database(file);
};

describe("upgrading a database from", () => {
  it("has a fixture for every release since v0.1.0", () => {
    expect(tags).toContain("v0.1.0");
    expect(tags.length).toBeGreaterThanOrEqual(5);
  });

  for (const tag of tags) {
    it(`${tag} keeps what it had and gains what is new`, () => {
      const sqlite = open(tag);
      const db = createDb(sqlite);
      const folder = path.join(process.cwd(), "drizzle");

      migrateOrRefuse(db, sqlite, folder);

      const one = (sql: string) =>
        sqlite.query(sql).get() as Record<string, unknown>;
      expect(one("SELECT name FROM organization WHERE id = 'org'").name).toBe(
        "Fixture"
      );
      expect(one("SELECT email FROM user WHERE id = 'u1'").email).toBe(
        "owner@fixture.test"
      );
      expect(one("SELECT role FROM member WHERE id = 'm1'").role).toBe("owner");
      expect(one("SELECT name FROM agents WHERE id = 'fx'").name).toBe(
        "fixture"
      );

      // What this release added exists and can be queried; the hub's columns are all there.
      for (const table of ["api_keys", "stack_grants"]) {
        expect(() =>
          sqlite.query(`SELECT * FROM ${table} LIMIT 0`).all()
        ).not.toThrow();
      }
      for (const [table, columns] of Object.entries(HUB_TABLES)) {
        expect(() =>
          sqlite.query(`SELECT ${columns} FROM ${table} LIMIT 0`).all()
        ).not.toThrow();
      }

      // Migrating again changes nothing.
      const applied = () =>
        sqlite.query("SELECT count(*) AS n FROM __drizzle_migrations").get();
      const before = applied();
      migrateOrRefuse(db, sqlite, folder);
      expect(applied()).toEqual(before);
    });
  }
});
