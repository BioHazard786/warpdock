// A limited member sees and touches the stacks they were given, and nothing else.
import { eq } from "drizzle-orm";
import { describe, expect, it } from "vitest";

import { user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { events } from "@/db/schema";
import type { Hub } from "@/server/hub-client";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { ForbiddenError, NotFoundError } from "./actor";
import type { Actor } from "./actor";
import * as agentsDomain from "./agents";
import * as alertsDomain from "./alerts";
import * as auditDomain from "./audit";
import { listLimits, setLimit } from "./grants";
import * as hooksDomain from "./hooks";
import { resolveActor } from "./membership";
import * as stacksDomain from "./stacks";

const FULL_ID = "a".repeat(64);
const OTHER_ID = "b".repeat(64);

const fakeHub = () => {
  const calls: { method: string; params: object }[] = [];
  const hub: Hub = {
    call: async (_agentId, method, params) => {
      calls.push({ method, params });
      if (method === "inventory") {
        return {
          containers: [{ id: "loose", name: "loose", state: "running" }],
          stacks: [
            { containers: [{ id: FULL_ID, name: "web-app-1" }], name: "web" },
            { containers: [{ id: OTHER_ID, name: "db-pg-1" }], name: "db" },
          ],
        };
      }
      if (method === "proposals") {
        return {
          proposals: [
            {
              author: "Ana",
              commit: "a1b2",
              id: "p1",
              message: "secret plan",
              source: "git",
            },
          ],
        };
      }
      return {};
    },
    compat: async () => "ok",
    ticket: async (_agentId, method, params) => {
      calls.push({ method, params });
      return "t1";
    },
  };
  return { calls, hub };
};

const emailOf = async (db: Db, actor: Actor) => {
  const [row] = await db
    .select({ email: user.email })
    .from(user)
    .where(eq(user.id, actor.userId));
  return row.email;
};

/** An owner with one host, and a member of the same workspace with `role`. */
const setup = async (role = "editor") => {
  const db = createTestDb();
  const owner = await makeActor(db);
  const { id: agentId } = await agentsDomain.createAgent(db, owner, {
    name: "box",
  });
  const member = await makeActor(db, role, owner.orgId);
  const email = await emailOf(db, member);
  const limit = async (stacks: string[] | null) => {
    await setLimit(db, owner, {
      email,
      stacks: stacks?.map((stack) => ({ agentId, stack })) ?? null,
    });
    const { actor } = await resolveActor(db, member.userId, owner.orgId);
    if (!actor) {
      throw new Error("no actor");
    }
    return actor;
  };
  return { agentId, db, email, limit, member, owner };
};

/** Every function that reads or changes a stack, a host or what happened on them. */
const refused = (db: Db, hub: Hub, actor: Actor, agentId: string) => {
  const at = { agentId, stack: "web" };
  const s = stacksDomain;
  const h = hooksDomain;
  return {
    backupStatus: () => s.backupStatus(db, hub, actor, at),
    checkGit: () => s.checkGit(db, hub, actor, at),
    containerAction: () =>
      s.containerAction(db, hub, actor, {
        ...at,
        container: FULL_ID,
        op: "stop",
      }),
    createHook: () =>
      h.createHook(
        db,
        actor,
        { ...at, mode: "auto" },
        "k".repeat(32),
        "http://p"
      ),
    createProposal: () =>
      s.createProposal(
        db,
        hub,
        { ...actor, key: { email: "a@example.com", name: "ci" } },
        { ...at, files: {} }
      ),
    deleteHook: () => h.deleteHook(db, actor, { ...at, id: "h1" }),
    deployStack: () => s.deployStack(db, hub, actor, { ...at, planHash: "x" }),
    deployStatus: () => s.deployStatus(db, hub, actor, at),
    fetchCopy: () => s.fetchCopy(db, hub, actor, { ...at, key: "k1" }),
    gitState: () => s.gitState(db, hub, actor, at),
    hostStats: () => agentsDomain.hostStats(db, hub, actor, agentId),
    linkGit: () =>
      s.linkGit(db, hub, actor, {
        ...at,
        branch: "main",
        mode: "propose",
        url: "https://example.com/r.git",
      }),
    listAudit: () => auditDomain.listAudit(db, actor),
    listCopies: () => s.listCopies(db, hub, actor, at),
    listHooks: () => h.listHooks(db, actor, at, "http://p"),
    listProposals: () => s.listProposals(db, hub, actor, at),
    logTail: () => s.logTail(db, hub, actor, { ...at, container: "c" }),
    planStack: () => s.planStack(db, hub, actor, at),
    proposalDetail: () => s.proposalDetail(db, hub, actor, { ...at, id: "p1" }),
    pullUpdates: () =>
      s.pullUpdates(db, hub, actor, { ...at, services: ["app"] }),
    rejectProposal: () => s.rejectProposal(db, hub, actor, { ...at, id: "p1" }),
    runBackup: () => s.runBackup(db, hub, actor, at),
    runDrill: () => s.runDrill(db, hub, actor, at),
    setUpdatePolicy: () =>
      s.setUpdatePolicy(db, hub, actor, {
        ...at,
        policy: { auto: false, minAge: "1h", window: "03:00-05:00" },
      }),
    stackAction: () => s.stackAction(db, hub, actor, { ...at, op: "down" }),
    stackFiles: () => s.stackFiles(db, hub, actor, at),
    stackHistory: () => s.stackHistory(db, hub, actor, at),
    stackUpdates: () => s.stackUpdates(db, hub, actor, at),
    streamTicket: () =>
      s.streamTicket(db, hub, actor, {
        ...at,
        container: FULL_ID,
        method: "logs",
      }),
    unlinkGit: () => s.unlinkGit(db, hub, actor, at),
  };
};

// Exports that answer a limited member with less rather than refusing (tested below).
const FILTERED = ["listStacks", "listAgents", "listEvents"];
// Not reachable on behalf of a member with these rights: helpers, and what only owners and admins may.
const NOT_FOR_MEMBERS = [
  "createAgent",
  "deleteAgent",
  "hashToken",
  "registerLocalAgent",
  "ownedAgent",
  "ownedStack",
  "recordAudit",
  "createChannel",
  "deleteChannel",
  "listChannels",
  "testChannel",
];

describe("backups", () => {
  it("shows a client that a backup failed, not why", async () => {
    const { agentId, db, member } = await setup("client");
    const hub: Hub = {
      call: async () => ({
        configured: true,
        copyError: "s3: bucket wd-prod",
        drill: { at: "", ok: false, reason: "app: password=hunter2" },
        error: "tar: /srv/secret",
        health: "failing",
      }),
      compat: async () => "ok",
      ticket: async () => "",
    };
    const shown = JSON.stringify(
      await stacksDomain.backupStatus(db, hub, member, {
        agentId,
        stack: "web",
      })
    );
    expect(shown).toContain("failing");
    expect(shown).not.toMatch(/wd-prod|hunter2|srv/u);
  });

  it("keeps copies from a member limited to a stack: another host's stack can share its name", async () => {
    const { agentId, db, limit } = await setup();
    const actor = await limit(["web"]);
    const { calls, hub } = fakeHub();
    const at = { agentId, stack: "web" };
    await expect(
      stacksDomain.listCopies(db, hub, actor, at)
    ).rejects.toThrow(ForbiddenError);
    await expect(
      stacksDomain.fetchCopy(db, hub, actor, { ...at, key: "k1" })
    ).rejects.toThrow(ForbiddenError);
    expect(calls).toEqual([]);
    await stacksDomain.runBackup(db, hub, actor, at);
    expect(calls.map((c) => c.method)).toEqual(["backups.run"]);
  });
});

describe("per-stack grants", () => {
  it("refuses a member with no grants everything, calling no host", async () => {
    const { agentId, db, limit } = await setup();
    const actor = await limit([]);
    const { calls, hub } = fakeHub();
    for (const [name, call] of Object.entries(
      refused(db, hub, actor, agentId)
    )) {
      await expect(call(), name).rejects.toThrow(ForbiddenError);
    }
    expect(calls).toEqual([]);
  });

  it("has a case for every exported function, so a new one cannot be forgotten", async () => {
    const { agentId, db, owner } = await setup();
    const covered = new Set([
      ...Object.keys(refused(db, fakeHub().hub, owner, agentId)),
      ...FILTERED,
      ...NOT_FOR_MEMBERS,
    ]);
    const exported = [
      stacksDomain,
      hooksDomain,
      alertsDomain,
      agentsDomain,
      auditDomain,
    ].flatMap((mod) =>
      Object.entries(mod)
        .filter(([, v]) => typeof v === "function")
        .map(([k]) => k)
    );
    expect(exported.filter((name) => !covered.has(name))).toEqual([]);
  });

  it("lists only granted stacks, their hosts and their alerts", async () => {
    const { agentId, db, limit, owner } = await setup();
    await agentsDomain.createAgent(db, owner, { name: "other-box" });
    await db.insert(events).values(
      ["web", "db", null].map((stack, i) => ({
        agentId,
        createdAt: new Date(i),
        id: `e${i}`,
        kind: "deploy.stuck",
        organizationId: owner.orgId,
        stack,
        text: stack ?? "host",
      }))
    );
    const actor = await limit(["web"]);
    const { hub } = fakeHub();
    const hosts = await stacksDomain.listStacks(db, hub, actor);
    expect(hosts.map((x) => [x.name, x.stacks.map((s) => s.name)])).toEqual([
      ["box", ["web"]],
    ]);
    expect(hosts[0].containers).toEqual([]);
    await expect(agentsDomain.listAgents(db, actor)).resolves.toMatchObject([
      { name: "box" },
    ]);
    await expect(alertsDomain.listEvents(db, actor)).resolves.toMatchObject([
      { stack: "web" },
    ]);
    const none = await limit([]);
    await expect(stacksDomain.listStacks(db, hub, none)).resolves.toEqual([]);
    await expect(alertsDomain.listEvents(db, none)).resolves.toEqual([]);
  });

  it("opens exactly the granted stack's containers, by full ID", async () => {
    const { agentId, db, limit } = await setup();
    const actor = await limit(["web"]);
    const { calls, hub } = fakeHub();
    const stop = (container: string, stack?: string) =>
      stacksDomain.containerAction(db, hub, actor, {
        agentId,
        container,
        op: "stop",
        stack,
      });

    await stop("web-app-1", "web");
    expect(calls.at(-1)?.params).toEqual({ container: FULL_ID, op: "stop" });

    await expect(stop(FULL_ID)).rejects.toThrow(ForbiddenError);
    await expect(stop(OTHER_ID, "db")).rejects.toThrow(ForbiddenError);
    // Naming a granted stack does not open another stack's container, or one outside any stack.
    for (const c of [OTHER_ID, "db-pg-1", OTHER_ID.slice(0, 12), "loose"]) {
      await expect(stop(c, "web"), c).rejects.toThrow(NotFoundError);
    }
    await expect(
      stacksDomain.streamTicket(db, hub, actor, {
        agentId,
        container: "db-pg-1",
        method: "logs",
        stack: "web",
      })
    ).rejects.toThrow(NotFoundError);
  });

  it("never limits owners and admins, and lifts a limit again", async () => {
    const admin = await setup("admin");
    await expect(admin.limit([])).resolves.toMatchObject({ grants: null });
    const editor = await setup("editor");
    await expect(editor.limit(["web"])).resolves.toMatchObject({
      grants: [`${editor.agentId}/web`],
    });
    await expect(editor.limit(null)).resolves.toMatchObject({ grants: null });
  });

  it("limits an email before it has joined, however it is written", async () => {
    const { agentId, db, owner } = await setup();
    await setLimit(db, owner, {
      email: "New.Client@Example.com",
      stacks: [{ agentId, stack: "web" }],
    });
    const joined = await makeActor(db, "client", owner.orgId);
    await db
      .update(user)
      .set({ email: "new.client@example.com" })
      .where(eq(user.id, joined.userId));
    const { actor } = await resolveActor(db, joined.userId, owner.orgId);
    expect(actor?.grants).toEqual([`${agentId}/web`]);
    await expect(listLimits(db, owner)).resolves.toEqual([
      { email: "new.client@example.com", stacks: [{ agentId, stack: "web" }] },
    ]);
  });

  it("keeps a member limited when the granted host is deleted", async () => {
    const { agentId, db, limit, member, owner } = await setup();
    await limit(["web"]);
    await agentsDomain.deleteAgent(db, owner, agentId);
    const { actor } = await resolveActor(db, member.userId, owner.orgId);
    expect(actor?.grants).toEqual([]);
  });

  it("lets only owners and admins set limits, on their own hosts", async () => {
    const { agentId, db, email, member, owner } = await setup();
    await expect(setLimit(db, member, { email, stacks: [] })).rejects.toThrow(
      ForbiddenError
    );
    await expect(listLimits(db, member)).rejects.toThrow(ForbiddenError);
    const stranger = await makeActor(db);
    await expect(
      setLimit(db, stranger, {
        email,
        stacks: [{ agentId, stack: "web" }],
      })
    ).rejects.toThrow(NotFoundError);
    await setLimit(db, owner, { email, stacks: [] });
    await expect(auditDomain.listAudit(db, owner)).resolves.toContainEqual(
      expect.objectContaining({ action: "member.limit", target: email })
    );
  });

  it("hides a waiting commit's message and author from clients", async () => {
    const client = await setup("client");
    const { hub } = fakeHub();
    const at = { agentId: client.agentId, stack: "web" };
    const [seen] = await stacksDomain.listProposals(
      client.db,
      hub,
      client.member,
      at
    );
    expect(seen).toEqual({ id: "p1", source: "git" });
    const [full] = await stacksDomain.listProposals(
      client.db,
      hub,
      client.owner,
      at
    );
    expect(full).toMatchObject({ author: "Ana", message: "secret plan" });
  });
});
