import { and, desc, eq } from "drizzle-orm";

import { user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { auditLog } from "@/db/schema";
import type { JsonObject } from "@/db/schema";

import { requirePermission, requireUnlimited } from "./actor";
import type { Actor } from "./actor";

export const recordAudit = async (
  db: Db,
  actor: Actor,
  action: string,
  target: string,
  meta?: JsonObject
) => {
  await db.insert(auditLog).values({
    action,
    actorId: actor.userId,
    meta: actor.key ? { ...meta, key: actor.key.name } : meta,
    organizationId: actor.orgId,
    target,
  });
};

export const listAudit = async (db: Db, actor: Actor, limit = 200) => {
  requirePermission(actor, { audit: ["read"] });
  requireUnlimited(actor);
  return db
    .select({
      action: auditLog.action,
      actor: user.name,
      createdAt: auditLog.createdAt,
      id: auditLog.id,
      meta: auditLog.meta,
      target: auditLog.target,
    })
    .from(auditLog)
    .leftJoin(user, eq(user.id, auditLog.actorId))
    .where(and(eq(auditLog.organizationId, actor.orgId)))
    .orderBy(desc(auditLog.createdAt))
    .limit(limit);
};
