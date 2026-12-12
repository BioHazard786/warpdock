import { describe, expect, it } from "vitest";

import { auditLog, hooks } from "@/db/schema";
import { openSecret } from "@/lib/secrets";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { ForbiddenError, NotFoundError } from "./actor";
import { createAgent } from "./agents";
import { createHook, deleteHook, listHooks } from "./hooks";

const KEY = "internal-key-internal-key-internal-key";
const BASE = "https://dock.example.com";

const setup = async () => {
  const db = createTestDb();
  const owner = await makeActor(db);
  const { id } = await createAgent(db, owner, { name: "box" });
  return { agentId: id, db, owner };
};

describe("deploy hooks", () => {
  it("shows the secret once and stores it sealed", async () => {
    const { agentId, db, owner } = await setup();
    const t = { agentId, stack: "web" };
    const made = await createHook(db, owner, { ...t, mode: "auto" }, KEY, BASE);
    expect(made.url).toBe(`${BASE}/hooks/${made.id}`);
    expect(made.secret.length).toBeGreaterThanOrEqual(32);
    const [row] = await db.select().from(hooks);
    expect(row.secret).not.toContain(made.secret);
    await expect(openSecret(KEY, row.secret)).resolves.toBe(made.secret);
    const listed = await listHooks(db, owner, t, BASE);
    expect(listed.map((h) => Object.keys(h).toSorted())).toStrictEqual([
      ["createdAt", "id", "lastUsedAt", "mode", "url"],
    ]);
  });

  it("refuses an unknown mode", async () => {
    const { agentId, db, owner } = await setup();
    await expect(
      createHook(
        db,
        owner,
        { agentId, mode: "sometimes", stack: "web" },
        KEY,
        BASE
      )
    ).rejects.toThrow("mode");
  });

  it("keeps hooks to deployers of this workspace, with an audit trail", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const t = { agentId, stack: "web" };
    await expect(
      createHook(db, viewer, { ...t, mode: "propose" }, KEY, BASE)
    ).rejects.toThrow(ForbiddenError);
    await expect(listHooks(db, viewer, t, BASE)).rejects.toThrow(
      ForbiddenError
    );
    const { id } = await createHook(
      db,
      owner,
      { ...t, mode: "propose" },
      KEY,
      BASE
    );
    await deleteHook(db, owner, { ...t, id });
    await expect(listHooks(db, owner, t, BASE)).resolves.toStrictEqual([]);
    const rows = await db.select().from(auditLog);
    expect(
      rows.filter((r) => r.target === "box/web").map((r) => r.action)
    ).toStrictEqual(["stack.hook-create", "stack.hook-delete"]);
  });

  it("never reaches another workspace's hosts or hooks", async () => {
    const { agentId, db, owner } = await setup();
    const stranger = await makeActor(db);
    const t = { agentId, stack: "web" };
    await expect(
      createHook(db, stranger, { ...t, mode: "propose" }, KEY, BASE)
    ).rejects.toThrow(NotFoundError);
    const { id } = await createHook(
      db,
      owner,
      { ...t, mode: "propose" },
      KEY,
      BASE
    );
    await expect(deleteHook(db, stranger, { ...t, id })).rejects.toThrow(
      NotFoundError
    );
  });
});
