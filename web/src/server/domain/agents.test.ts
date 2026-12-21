import { createHash } from "node:crypto";

import { eq } from "drizzle-orm";
import { describe, expect, it } from "vitest";

import { agents } from "@/db/schema";
import type { Hub } from "@/server/hub-client";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { ForbiddenError, NotFoundError } from "./actor";
import { createAgent, deleteAgent, hostStats, listAgents } from "./agents";

const sha256 = (s: string) => createHash("sha256").update(s).digest("hex");

describe("agents", () => {
  it("returns the token once and stores only its hash", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const { id, token } = await createAgent(db, owner, { name: "Frankfurt" });

    // protocol §2: wda_ + 43 base64url chars.
    expect(token).toMatch(/^wda_[\w-]{43}$/);
    const [row] = await db.select().from(agents).where(eq(agents.id, id));
    expect(row.tokenHash).toBe(sha256(token));
    expect(JSON.stringify(row)).not.toContain(token);

    const list = await listAgents(db, owner);
    expect(list).toHaveLength(1);
    expect(list[0]).not.toHaveProperty("tokenHash");
    expect(list[0]).toMatchObject({ name: "Frankfurt", online: false });
  });

  it("validates input", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    await expect(createAgent(db, owner, { name: " " })).rejects.toThrow();
  });

  it("lets only owners and admins create or delete agents", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const editor = await makeActor(db, "editor", owner.orgId);
    const client = await makeActor(db, "client", owner.orgId);

    await expect(createAgent(db, editor, { name: "A" })).rejects.toThrow(
      ForbiddenError
    );
    const { id } = await createAgent(db, owner, { name: "A" });
    await expect(deleteAgent(db, editor, id)).rejects.toThrow(ForbiddenError);
    await expect(listAgents(db, editor)).resolves.toHaveLength(1);
    await expect(listAgents(db, client)).rejects.toThrow(ForbiddenError);
  });

  it("shows a host's resources to its own members only", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const client = await makeActor(db, "client", owner.orgId);
    const stranger = await makeActor(db);
    const { id } = await createAgent(db, owner, { name: "A" });
    const calls: unknown[] = [];
    const hub: Hub = {
      call: (...args) => {
        calls.push(args.slice(0, 2));
        return Promise.resolve({ cpus: 4 });
      },
      compat: () => Promise.resolve("behind"),
      ticket: () => Promise.resolve(""),
    };
    await expect(hostStats(db, hub, owner, id)).resolves.toEqual({
      compat: "behind",
      cpus: 4,
    });
    await expect(hostStats(db, hub, client, id)).rejects.toThrow(
      ForbiddenError
    );
    await expect(hostStats(db, hub, stranger, id)).rejects.toThrow(
      NotFoundError
    );
    expect(calls).toEqual([[id, "host"]]);
  });

  it("keeps agents inside their organization", async () => {
    const db = createTestDb();
    const a = await makeActor(db);
    const b = await makeActor(db);
    const { id } = await createAgent(db, a, { name: "A" });

    await expect(listAgents(db, b)).resolves.toHaveLength(0);
    await expect(deleteAgent(db, b, id)).rejects.toThrow(NotFoundError);
  });
});
