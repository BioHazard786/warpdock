import { and, eq } from "drizzle-orm";
import { describe, expect, it } from "vitest";

import { member, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { apiKeys, auditLog, KEY_SCOPES } from "@/db/schema";
import type { KeyScope } from "@/db/schema";
import type { Actor } from "@/server/domain/actor";
import { createAgent } from "@/server/domain/agents";
import { createKey, listKeys, revokeKey } from "@/server/domain/api-keys";
import { setLimit } from "@/server/domain/grants";
import { HubError } from "@/server/hub-client";
import type { Hub } from "@/server/hub-client";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { handleApi } from "./v1";

const fakeHub = (refuse?: string) => {
  const calls: { method: string; params: Record<string, unknown> }[] = [];
  const answers: Record<string, unknown> = {
    "deploy.redacted": { id: "d1", outcome: "deployed" },
    "files.redacted": { files: { ".env": "A=__warpdock_hidden__\n" } },
    "backups.redacted": { configured: true, health: "fresh" },
    "history.redacted": { deploys: [{ id: "d1" }] },
    inventory: {
      containers: [],
      stacks: [
        { containers: [], managed: true, name: "web" },
        { containers: [], managed: true, name: "db" },
      ],
    },
    "logs.tail": { lines: ["hello"] },
    "plan.redacted": { hash: "h1" },
    "proposal.redacted": { id: "p1" },
    "proposals.create": { id: "p2", source: "api" },
    "proposals.redacted": { proposals: [{ id: "p1", source: "git" }] },
  };
  const hub: Hub = {
    call: async (_agentId, method, params) => {
      calls.push({ method, params: params as Record<string, unknown> });
      if (refuse) {
        throw new HubError(refuse, 502);
      }
      return answers[method] ?? {};
    },
    compat: async () => "ok",
    ticket: async () => {
      throw new Error("no key gets a stream");
    },
  };
  return { calls, hub };
};

const setup = async () => {
  const db = createTestDb();
  const owner = await makeActor(db);
  const { id } = await createAgent(db, owner, { name: "box" });
  return { agentId: id, db, owner };
};

const keyFor = async (db: Db, actor: Actor, scope: KeyScope = "deploy") => {
  const { token } = await createKey(db, actor, {
    days: 30,
    name: "ci",
    scope,
  });
  return token;
};

const send = (
  db: Db,
  hub: Hub,
  token: string | null,
  path: string,
  body?: unknown
) =>
  handleApi(
    db,
    hub,
    new Request(`http://panel/api/v1/${path}`, {
      body: body === undefined ? undefined : JSON.stringify(body),
      headers: token ? { Authorization: `Bearer ${token}` } : {},
      method: body === undefined ? "GET" : "POST",
    })
  );

const routes = (agentId: string): [KeyScope, string, string, unknown?][] => {
  const at = `stacks/${agentId}/web`;
  return [
    ["read", "inventory", "stacks"],
    ["read", "backups.redacted", `${at}/backups`],
    ["read", "history.redacted", `${at}/history`],
    ["read", "proposals.redacted", `${at}/proposals`],
    ["read", "logs.tail", `${at}/logs?container=web-app-1&tail=5`],
    ["propose", "files.redacted", `${at}/files`],
    ["propose", "proposal.redacted", `${at}/proposals/p1`],
    ["propose", "plan.redacted", `${at}/plan`, {}],
    [
      "propose",
      "proposals.create",
      `${at}/proposals`,
      { files: { "compose.yaml": "services: {}" } },
    ],
    ["deploy", "deploy.redacted", `${at}/deploy`, { planHash: "h1" }],
    ["deploy", "action", `${at}/action`, { op: "restart" }],
  ];
};

describe("the API", () => {
  it("gives each scope its routes and no others, redacted", async () => {
    const { agentId, db, owner } = await setup();
    for (const scope of KEY_SCOPES) {
      const token = await keyFor(db, owner, scope);
      for (const [needs, method, path, body] of routes(agentId)) {
        const { calls, hub } = fakeHub();
        const res = await send(db, hub, token, path, body);
        const may = KEY_SCOPES.indexOf(scope) >= KEY_SCOPES.indexOf(needs);
        expect([scope, path, res.status]).toStrictEqual([
          scope,
          path,
          may ? 200 : 403,
        ]);
        expect(calls.map((c) => c.method)).toStrictEqual(may ? [method] : []);
      }
    }
  });

  it("answers a malformed path with 400, not a crash", async () => {
    const { agentId, db, owner } = await setup();
    const token = await keyFor(db, owner, "read");
    const { calls, hub } = fakeHub();
    const res = await send(db, hub, token, `stacks/${agentId}/%E0%A4%A/history`);
    expect(res.status).toBe(400);
    expect(calls).toStrictEqual([]);
  });

  it("says which release the panel is, for the CLI to compare", async () => {
    const { agentId, db, owner } = await setup();
    const token = await keyFor(db, owner, "read");
    const { hub } = fakeHub();
    const res = await send(db, hub, token, `stacks/${agentId}/web/history`);
    expect(res.headers.get("X-Warpdock-Version")).toBe("dev");
    const refused = await send(db, hub, null, "stacks");
    expect(refused.headers.get("X-Warpdock-Version")).toBe("dev");
  });

  it("answers nobody without a key", async () => {
    const { db } = await setup();
    const { calls, hub } = fakeHub();
    for (const token of [null, "", "wdk_nope", "wda_nope"]) {
      const res = await send(db, hub, token, "stacks");
      expect(res.status).toBe(401);
    }
    expect(calls).toStrictEqual([]);
  });

  it("forgets a key that expired, was revoked, or whose member is gone or banned", async () => {
    const { db, owner } = await setup();
    const { hub } = fakeHub();
    const status = async (token: string) => {
      const res = await send(db, hub, token, "stacks");
      return res.status;
    };
    const editor = await makeActor(db, "editor", owner.orgId);

    const expired = await keyFor(db, editor);
    await db.update(apiKeys).set({ expiresAt: new Date(Date.now() - 1000) });
    await expect(status(expired)).resolves.toBe(401);

    const revoked = await keyFor(db, editor);
    await expect(status(revoked)).resolves.toBe(200);
    const [{ id }] = (await listKeys(db, editor)).filter((k) => !k.expired);
    await revokeKey(db, editor, { id });
    await expect(status(revoked)).resolves.toBe(401);

    const banned = await keyFor(db, editor);
    await db
      .update(user)
      .set({ banned: true })
      .where(eq(user.id, editor.userId));
    await expect(status(banned)).resolves.toBe(401);
    await db
      .update(user)
      .set({ banned: false })
      .where(eq(user.id, editor.userId));
    await expect(status(banned)).resolves.toBe(200);

    await db
      .delete(member)
      .where(
        and(
          eq(member.userId, editor.userId),
          eq(member.organizationId, owner.orgId)
        )
      );
    await expect(status(banned)).resolves.toBe(401);
    await expect(db.select().from(apiKeys)).resolves.toStrictEqual([]);
  });

  it("is its member: their role and their stacks", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const editor = await makeActor(db, "editor", owner.orgId);
    const [{ email }] = await db
      .select({ email: user.email })
      .from(user)
      .where(eq(user.id, editor.userId));
    await setLimit(db, owner, {
      email,
      stacks: [{ agentId, stack: "web" }],
    });
    const { calls, hub } = fakeHub();

    const look = await keyFor(db, viewer);
    const res = await send(db, hub, look, `stacks/${agentId}/web/files`);
    expect(res.status).toBe(403);
    expect(calls).toStrictEqual([]);

    const theirs = await keyFor(db, editor);
    const list = await send(db, hub, theirs, "stacks");
    await expect(list.json()).resolves.toMatchObject({
      hosts: [{ stacks: [{ name: "web" }] }],
    });
    const other = await send(db, hub, theirs, `stacks/${agentId}/db/files`);
    expect(other.status).toBe(403);

    const stranger = await makeActor(db);
    const outside = await keyFor(db, stranger);
    const theirHost = await send(
      db,
      hub,
      outside,
      `stacks/${agentId}/web/files`
    );
    expect(theirHost.status).toBe(404);
    expect(calls.map((c) => c.method)).toStrictEqual(["inventory"]);
  });

  it("takes the stack from the path, names the key, and cannot take a stack down", async () => {
    const { agentId, db, owner } = await setup();
    const token = await keyFor(db, owner);
    const { calls, hub } = fakeHub();
    const at = `stacks/${agentId}/web`;

    await send(db, hub, token, `${at}/proposals`, {
      agentId: "elsewhere",
      author: "someone else",
      files: { "compose.yaml": "services: {}" },
      stack: "db",
    });
    const [{ email }] = await db
      .select({ email: user.email })
      .from(user)
      .where(eq(user.id, owner.userId));
    expect(calls[0].params).toStrictEqual({
      author: `${email} · ci`,
      files: { "compose.yaml": "services: {}" },
      stack: "web",
    });
    const [row] = await db
      .select()
      .from(auditLog)
      .where(eq(auditLog.action, "stack.propose"));
    expect(row).toMatchObject({
      actorId: owner.userId,
      meta: { key: "ci", proposal: "p2" },
      target: "box/web",
    });

    const down = await send(db, hub, token, `${at}/action`, { op: "down" });
    expect(down.status).toBe(400);
    const bad = await send(db, hub, token, `${at}/nothing`);
    expect(bad.status).toBe(404);
    expect(calls).toHaveLength(1);
  });

  it("says so when the host's agent is too old, and hides why an action failed", async () => {
    const { agentId, db, owner } = await setup();
    const token = await keyFor(db, owner);
    const at = `stacks/${agentId}/web`;

    const old = fakeHub('unknown method "files.redacted"');
    const res = await send(db, old.hub, token, `${at}/files`);
    expect(res.status).toBe(501);
    await expect(res.json()).resolves.toMatchObject({
      error: expect.stringContaining("Update"),
    });

    const failing = fakeHub("invalid value hunter2");
    const action = await send(db, failing.hub, token, `${at}/action`, {
      op: "start",
    });
    expect(action.status).toBe(502);
    await expect(action.text()).resolves.not.toContain("hunter2");
  });

  it("shows members their own keys, owners and admins everyone's", async () => {
    const { db, owner } = await setup();
    const editor = await makeActor(db, "editor", owner.orgId);
    const admin = await makeActor(db, "admin", owner.orgId);
    await keyFor(db, owner);
    await keyFor(db, editor);
    const stranger = await makeActor(db);
    await keyFor(db, stranger);

    const own = await listKeys(db, editor);
    expect(own).toHaveLength(1);
    await expect(listKeys(db, admin)).resolves.toHaveLength(2);

    const others = await listKeys(db, owner);
    const notEditors = others.find((k) => !k.mine);
    expect(notEditors?.id).toBe(own[0].id);
    const owners = others.find((k) => k.mine);
    await expect(
      revokeKey(db, editor, { id: owners?.id ?? "" })
    ).rejects.toThrow("Key not found");
    await expect(revokeKey(db, stranger, { id: own[0].id })).rejects.toThrow(
      "Key not found"
    );
    await revokeKey(db, admin, { id: own[0].id });
    await expect(listKeys(db, editor)).resolves.toStrictEqual([]);
    // The token itself is stored nowhere.
    const rows = await db.select().from(apiKeys);
    expect(rows.every((r) => /^[0-9a-f]{64}$/u.test(r.tokenHash))).toBeTruthy();
  });
});
