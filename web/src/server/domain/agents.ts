import { createHash, randomBytes } from "node:crypto";

import { and, asc, count, eq } from "drizzle-orm";
import { z } from "zod";

import { organization } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { agents } from "@/db/schema";
import type { Compat } from "@/lib/agent-version";
import type { Hub } from "@/server/hub-client";

import {
  NotFoundError,
  requirePermission,
  requireStack,
  requireUnlimited,
} from "./actor";
import type { Actor } from "./actor";
import { recordAudit } from "./audit";

// The hub bumps last_seen_at every 20 s while an agent is connected.
const ONLINE_WINDOW_MS = 60_000;

export const agentInput = z.object({
  name: z.string().trim().min(1, "Name is required").max(100),
});

export const hashToken = (token: string) =>
  createHash("sha256").update(token).digest("hex");

export const listAgents = async (db: Db, actor: Actor) => {
  requirePermission(actor, { agent: ["read"] });
  const rows = await db
    .select({
      createdAt: agents.createdAt,
      id: agents.id,
      lastSeenAt: agents.lastSeenAt,
      name: agents.name,
    })
    .from(agents)
    .where(eq(agents.organizationId, actor.orgId))
    .orderBy(asc(agents.name));
  const now = Date.now();
  // A limited member sees the hosts that run something of theirs.
  const theirs = rows.filter(
    (r) => actor.grants?.some((g) => g.startsWith(`${r.id}/`)) ?? true
  );
  return theirs.map((r) => ({
    ...r,
    online:
      r.lastSeenAt !== null && now - r.lastSeenAt.getTime() < ONLINE_WINDOW_MS,
  }));
};

/** Returns the plaintext token (protocol §2); it is never stored or shown again. */
export const createAgent = async (db: Db, actor: Actor, input: unknown) => {
  requirePermission(actor, { agent: ["create"] });
  const data = agentInput.parse(input);
  const token = `wda_${randomBytes(32).toString("base64url")}`;
  const [row] = await db
    .insert(agents)
    .values({
      ...data,
      organizationId: actor.orgId,
      tokenHash: hashToken(token),
    })
    .returning({ id: agents.id });
  await recordAudit(db, actor, "agent.create", row.id, { name: data.name });
  return { id: row.id, token };
};

/** Deleting the row revokes the token; the hub drops the connection within 20 s. */
export const deleteAgent = async (db: Db, actor: Actor, id: string) => {
  requirePermission(actor, { agent: ["delete"] });
  const row = await ownedAgent(db, actor, id);
  await db.delete(agents).where(eq(agents.id, id));
  await recordAudit(db, actor, "agent.delete", id, { name: row.name });
};

/** What the machine is and how busy it is. Mirrors the agent's `host` method (protocol §3). */
export interface HostStats {
  arch: string;
  /** The agent's version against the panel's; the hub's verdict, not part of the agent's reply. */
  compat?: Compat;
  cpuPercent: number;
  cpus: number;
  diskTotal: number;
  diskUsed: number;
  docker: string;
  load: [number, number, number];
  memTotal: number;
  memUsed: number;
  name: string;
  os: string;
  readOnly: boolean;
  uptime: number;
  version: string;
}

const STATS_TIMEOUT_MS = 8000;

export const hostStats = async (db: Db, hub: Hub, actor: Actor, id: string) => {
  requirePermission(actor, { agent: ["read"] });
  requireUnlimited(actor);
  await ownedAgent(db, actor, id);
  const [stats, compat] = await Promise.all([
    hub.call(id, "host", {}, STATS_TIMEOUT_MS) as Promise<HostStats>,
    hub.compat(id),
  ]);
  return { ...stats, compat };
};

/**
 * Registers the agent that runs next to the panel (compose's `agent` profile), whose token comes from
 * .env. Only with the very first workspace: later ones belong to clients, and a host somebody removed
 * must stay removed.
 */
export const registerLocalAgent = async (
  db: Db,
  actor: Actor,
  token: string
) => {
  const [{ n }] = await db.select({ n: count() }).from(organization);
  if (n !== 1) {
    return;
  }
  const [row] = await db
    .insert(agents)
    .values({
      name: "This server",
      organizationId: actor.orgId,
      tokenHash: hashToken(token),
    })
    .onConflictDoNothing()
    .returning({ id: agents.id, name: agents.name });
  if (row) {
    await recordAudit(db, actor, "agent.create", row.id, { name: row.name });
  }
};

/** The agent's name if it belongs to the actor's organization, else NotFoundError. */
export const ownedAgent = async (db: Db, actor: Actor, id: string) => {
  const [row] = await db
    .select({ id: agents.id, name: agents.name })
    .from(agents)
    .where(and(eq(agents.id, id), eq(agents.organizationId, actor.orgId)));
  if (!row) {
    throw new NotFoundError("Host not found.");
  }
  return row;
};

/** ownedAgent, for something about one stack on it: the member must have that stack. */
export const ownedStack = async (
  db: Db,
  actor: Actor,
  agentId: string,
  stack: string
) => {
  requireStack(actor, agentId, stack);
  return await ownedAgent(db, actor, agentId);
};
