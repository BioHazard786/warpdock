// Alerts: what happened on the hosts (events, written by the hub) and where it is sent (channels,
// whose secrets are sealed here and opened only by the hub).
import { and, desc, eq, or } from "drizzle-orm";
import { z } from "zod";

import type { Db } from "@/db/client";
import { agents, channels, events } from "@/db/schema";
import { channelInput } from "@/lib/channel-schema";
import { sealSecret } from "@/lib/secrets";

import { NotFoundError, requirePermission } from "./actor";
import type { Actor } from "./actor";
import { recordAudit } from "./audit";

/** Newest first. Their texts can quote container output, so they need the right to read logs. */
export const listEvents = async (db: Db, actor: Actor, limit = 200) => {
  requirePermission(actor, { stack: ["logs"] });
  if (actor.grants?.length === 0) {
    return [];
  }
  // In the query, not after it: the newest 200 of theirs, not theirs among the newest 200.
  const theirs = actor.grants?.map((g) => {
    const [agentId = "", stack = ""] = g.split("/");
    return and(eq(events.agentId, agentId), eq(events.stack, stack));
  });
  const rows = await db
    .select({
      agentId: events.agentId,
      container: events.container,
      createdAt: events.createdAt,
      deploy: events.deploy,
      host: agents.name,
      id: events.id,
      kind: events.kind,
      stack: events.stack,
      text: events.text,
    })
    .from(events)
    .leftJoin(agents, eq(agents.id, events.agentId))
    .where(and(eq(events.organizationId, actor.orgId), theirs && or(...theirs)))
    .orderBy(desc(events.createdAt))
    .limit(limit);
  return rows;
};

/** Without their secrets: those never leave the server. */
export const listChannels = async (db: Db, actor: Actor) => {
  requirePermission(actor, { channel: ["read"] });
  const rows = await db
    .select({
      config: channels.config,
      createdAt: channels.createdAt,
      id: channels.id,
      name: channels.name,
      type: channels.type,
    })
    .from(channels)
    .where(eq(channels.organizationId, actor.orgId))
    .orderBy(channels.name);
  return rows;
};

export const createChannel = async (
  db: Db,
  actor: Actor,
  input: unknown,
  keyText: string
) => {
  requirePermission(actor, { channel: ["create"] });
  const data = channelInput.parse(input);
  const [row] = await db
    .insert(channels)
    .values({
      config: data.config,
      name: data.name,
      organizationId: actor.orgId,
      secret: await sealSecret(keyText, JSON.stringify(data.secret)),
      type: data.type,
    })
    .returning({ id: channels.id });
  await recordAudit(db, actor, "channel.create", data.name, {
    type: data.type,
  });
  return row.id;
};

export const channelId = z.object({ id: z.string().min(1) });

const ownedChannel = async (db: Db, actor: Actor, id: string) => {
  const [row] = await db
    .select({ id: channels.id, name: channels.name })
    .from(channels)
    .where(and(eq(channels.id, id), eq(channels.organizationId, actor.orgId)));
  if (!row) {
    throw new NotFoundError("Channel not found.");
  }
  return row;
};

export const deleteChannel = async (db: Db, actor: Actor, input: unknown) => {
  requirePermission(actor, { channel: ["delete"] });
  const row = await ownedChannel(db, actor, channelId.parse(input).id);
  await db.delete(channels).where(eq(channels.id, row.id));
  await recordAudit(db, actor, "channel.delete", row.name);
};

/** Sends a test alert through the hub, which holds the only key to the channel's secret. */
export const testChannel = async (
  db: Db,
  actor: Actor,
  input: unknown,
  send: (id: string) => Promise<unknown>
) => {
  requirePermission(actor, { channel: ["create"] });
  const row = await ownedChannel(db, actor, channelId.parse(input).id);
  await send(row.id);
};
