import { eq } from "drizzle-orm";
import { describe, expect, it } from "vitest";

import { auditLog } from "@/db/schema";
import { HubError } from "@/server/hub-client";
import type { Hub } from "@/server/hub-client";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { ForbiddenError, NotFoundError } from "./actor";
import { createAgent } from "./agents";
import {
  deployStack,
  deployStatus,
  listStacks,
  planStack,
  stackAction,
  stackFiles,
  pullUpdates,
  setUpdatePolicy,
  stackHistory,
  stackUpdates,
  streamTicket,
} from "./stacks";

/** Records every call; `offline` agents fail like the hub does for a disconnected host. */
const fakeHub = (offline: string[] = []) => {
  const calls: { agentId: string; method: string; params: object }[] = [];
  const hub: Hub = {
    call: async (agentId, method, params) => {
      calls.push({ agentId, method, params });
      if (offline.includes(agentId)) {
        throw new HubError("The host is offline.", 503);
      }
      if (method === "deploy.status") {
        return { running: true };
      }
      if (method === "deploy") {
        return { id: "d1", outcome: "rolled-back", reason: "health" };
      }
      if (method === "history") {
        return {
          deploys: [
            { by: "u-owner", id: "d2", outcome: "deployed" },
            { by: "u-gone", id: "d1", outcome: "rolled-back" },
            { id: "d0", outcome: "interrupted" },
          ],
        };
      }
      if (method === "files") {
        return { files: { ".env": "X=1" } };
      }
      return {
        containers: [],
        stacks: [{ containers: [], managed: true, name: "web" }],
      };
    },
    ticket: async (agentId, method, params) => {
      calls.push({ agentId, method, params });
      return "t1";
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

describe("stacks", () => {
  it("lists every host and reports an offline one instead of failing", async () => {
    const { agentId, db, owner } = await setup();
    const { id: down } = await createAgent(db, owner, { name: "down" });
    const { hub } = fakeHub([down]);
    const hosts = await listStacks(db, hub, owner);
    expect(hosts.map((h) => [h.name, h.error, h.stacks.length])).toEqual([
      ["box", null, 1],
      ["down", "The host is offline.", 0],
    ]);
    expect(hosts[0].id).toBe(agentId);
  });

  it("never calls another organization's agent", async () => {
    const { agentId, db } = await setup();
    const stranger = await makeActor(db);
    const { calls, hub } = fakeHub();
    await expect(listStacks(db, hub, stranger)).resolves.toEqual([]);
    for (const fn of [stackFiles, planStack]) {
      await expect(
        fn(db, hub, stranger, { agentId, stack: "web" })
      ).rejects.toThrow(NotFoundError);
    }
    expect(calls).toEqual([]);
  });

  it("keeps files, deploys, operations and shells behind their roles", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const client = await makeActor(db, "client", owner.orgId);
    const { calls, hub } = fakeHub();
    const t = { agentId, stack: "web" };

    await expect(listStacks(db, hub, client)).resolves.toHaveLength(1);
    await expect(stackFiles(db, hub, viewer, t)).rejects.toThrow(
      ForbiddenError
    );
    await expect(
      stackAction(db, hub, viewer, { ...t, op: "stop" })
    ).rejects.toThrow(ForbiddenError);
    await expect(
      streamTicket(db, hub, viewer, { agentId, container: "c", method: "exec" })
    ).rejects.toThrow(ForbiddenError);
    await expect(
      streamTicket(db, hub, client, { agentId, container: "c", method: "logs" })
    ).rejects.toThrow(ForbiddenError);
    await expect(
      streamTicket(db, hub, viewer, { agentId, container: "c", method: "logs" })
    ).resolves.toBe("t1");
    // Resource use is for anyone who sees what runs.
    await expect(
      streamTicket(db, hub, client, {
        agentId,
        container: "c",
        method: "stats",
      })
    ).resolves.toBe("t1");
    expect(calls.map((c) => c.method)).toEqual(["inventory", "logs", "stats"]);
  });

  it("rejects bad stack and file names before reaching the host", async () => {
    const { agentId, db, owner } = await setup();
    const { calls, hub } = fakeHub();
    await expect(
      planStack(db, hub, owner, { agentId, stack: "../etc" })
    ).rejects.toThrow();
    await expect(
      planStack(db, hub, owner, { agentId, files: { "a/b": "" }, stack: "web" })
    ).rejects.toThrow();
    expect(calls).toEqual([]);
  });

  it("audits a change even when the host's answer never arrives", async () => {
    const { agentId, db, owner } = await setup();
    const { hub } = fakeHub([agentId]);
    const t = { agentId, stack: "web" };
    await expect(
      deployStack(db, hub, owner, { ...t, planHash: "h1" })
    ).rejects.toThrow(HubError);
    await expect(
      stackAction(db, hub, owner, { ...t, op: "down" })
    ).rejects.toThrow(HubError);
    const rows = await db.select().from(auditLog);
    expect(
      rows.filter((r) => r.target === "box/web").map((r) => [r.action, r.meta])
    ).toEqual([
      ["stack.deploy", { error: "The host is offline." }],
      ["stack.down", { error: "The host is offline." }],
    ]);
  });

  it("shows a running deploy to those who may deploy", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const stranger = await makeActor(db);
    const { hub } = fakeHub();
    const t = { agentId, stack: "web" };
    await expect(deployStatus(db, hub, owner, t)).resolves.toEqual({
      running: true,
    });
    await expect(deployStatus(db, hub, viewer, t)).rejects.toThrow(
      ForbiddenError
    );
    await expect(deployStatus(db, hub, stranger, t)).rejects.toThrow(
      NotFoundError
    );
  });

  it("passes the plan hash through and audits the deploy outcome", async () => {
    const { agentId, db, owner } = await setup();
    const { calls, hub } = fakeHub();
    const res = await deployStack(db, hub, owner, {
      agentId,
      files: { "compose.yaml": "services: {}" },
      planHash: "h1",
      stack: "web",
    });
    expect(res.outcome).toBe("rolled-back");
    expect(calls[0]).toEqual({
      agentId,
      method: "deploy",
      params: {
        files: { "compose.yaml": "services: {}" },
        by: owner.userId,
        planHash: "h1",
        stack: "web",
      },
    });
    const [row] = await db
      .select()
      .from(auditLog)
      .where(eq(auditLog.action, "stack.deploy"));
    expect(row).toMatchObject({
      action: "stack.deploy",
      meta: { deployId: "d1", outcome: "rolled-back", reason: "health" },
      target: "box/web",
    });
  });

  it("names who deployed, only from this workspace, for those who may read logs", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const client = await makeActor(db, "client", owner.orgId);
    const outsider = await makeActor(db);
    const { hub } = fakeHub();
    const asOwner: Hub = {
      ...hub,
      call: async (id, method, params) => {
        const res = (await hub.call(id, method, params)) as {
          deploys: { by?: string }[];
        };
        // The host echoes whatever IDs the panel sent it, including another workspace's user.
        res.deploys[0].by = owner.userId;
        res.deploys[1].by = outsider.userId;
        return res;
      },
    };
    const t = { agentId, stack: "web" };
    const h = await stackHistory(db, asOwner, viewer, t);
    expect(h.map((e) => [e.id, e.by])).toEqual([
      ["d2", `User ${owner.userId.slice(1)}`],
      ["d1", "a former member"],
      ["d0", undefined],
    ]);
    await expect(stackHistory(db, hub, client, t)).rejects.toThrow(
      ForbiddenError
    );
  });

  it("passes an undo through to the host and audits it as a restore", async () => {
    const { agentId, db, owner } = await setup();
    const { calls, hub } = fakeHub();
    const restore = { data: true, id: "20261201T100000.000000" };
    await deployStack(db, hub, owner, {
      agentId,
      planHash: "h1",
      restore,
      stack: "web",
    });
    expect(calls[0].params).toStrictEqual({
      by: owner.userId,
      planHash: "h1",
      restore,
      stack: "web",
    });
    const [row] = await db
      .select()
      .from(auditLog)
      .where(eq(auditLog.action, "stack.restore"));
    expect(row?.meta).toMatchObject({ restore });
    await expect(
      planStack(db, hub, owner, {
        agentId,
        restore: { data: false, id: "../x" },
        stack: "web",
      })
    ).rejects.toThrow("Invalid");
  });

  it("lets anyone who sees a stack read its updates, and only deployers change them", async () => {
    const { agentId, db, owner } = await setup();
    const client = await makeActor(db, "client", owner.orgId);
    const { calls, hub } = fakeHub();
    const t = { agentId, stack: "web" };
    await stackUpdates(db, hub, client, t);
    await expect(stackUpdates(db, hub, client, t, true)).rejects.toThrow(
      ForbiddenError
    );
    await expect(
      pullUpdates(db, hub, client, { ...t, services: ["app"] })
    ).rejects.toThrow(ForbiddenError);
    const policy = { auto: true, minAge: "24h", window: "03:00-05:00" };
    await setUpdatePolicy(db, hub, owner, { ...t, policy });
    await expect(
      setUpdatePolicy(db, hub, owner, {
        ...t,
        policy: { ...policy, window: "3am" },
      })
    ).rejects.toThrow("HH:MM");
    expect(calls.map((c) => [c.method, c.params])).toStrictEqual([
      ["updates", { stack: "web" }],
      ["updates.policy", { policy, stack: "web" }],
    ]);
    const [row] = await db
      .select()
      .from(auditLog)
      .where(eq(auditLog.action, "stack.auto-update"));
    expect(row?.meta).toStrictEqual(policy);
  });

  it("streams a deploy's output to those who may read logs", async () => {
    const { agentId, db, owner } = await setup();
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const client = await makeActor(db, "client", owner.orgId);
    const { calls, hub } = fakeHub();
    const req = {
      agentId,
      method: "deploy",
      stack: "web",
      wait: true,
    } as const;
    await expect(streamTicket(db, hub, viewer, req)).resolves.toBe("t1");
    await expect(streamTicket(db, hub, client, req)).rejects.toThrow(
      ForbiddenError
    );
    await expect(
      streamTicket(db, hub, viewer, { ...req, stack: "../x" })
    ).rejects.toThrow("Stack names");
    expect(calls).toStrictEqual([
      { agentId, method: "deploy", params: { stack: "web", wait: true } },
    ]);
  });
});
