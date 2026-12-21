// API keys: a member's own, for scripts and CI. A key acts as its member (role and stacks as they are
// now), narrowed by its scope, and dies with the membership.
import { randomBytes } from "node:crypto";

import { and, desc, eq } from "drizzle-orm";
import { z } from "zod";

import { member, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { apiKeys, KEY_SCOPES } from "@/db/schema";
import { can } from "@/lib/access";

import { NotFoundError } from "./actor";
import type { Actor } from "./actor";
import { hashToken } from "./agents";
import { recordAudit } from "./audit";
import { loadGrants } from "./grants";

const DAY_MS = 86_400_000;

export const keyInput = z.object({
  /** null: it does not expire. */
  days: z.union([z.literal(30), z.literal(90), z.literal(365)]).nullable(),
  name: z.string().trim().min(1, "Name is required").max(50),
  scope: z.enum(KEY_SCOPES),
});

/** Returns the plaintext token; it is never stored or shown again. */
export const createKey = async (db: Db, actor: Actor, input: unknown) => {
  const { days, name, scope } = keyInput.parse(input);
  const [mine] = await db
    .select({ id: member.id })
    .from(member)
    .where(
      and(
        eq(member.organizationId, actor.orgId),
        eq(member.userId, actor.userId)
      )
    );
  if (!mine) {
    throw new NotFoundError("Member not found.");
  }
  const token = `wdk_${randomBytes(32).toString("base64url")}`;
  await db.insert(apiKeys).values({
    expiresAt: days === null ? null : new Date(Date.now() + days * DAY_MS),
    memberId: mine.id,
    name,
    scope,
    tokenHash: hashToken(token),
  });
  await recordAudit(db, actor, "key.create", name, { days, scope });
  return { token };
};

const seesAll = (actor: Actor) => can(actor.role, { member: ["update"] });

const inWorkspace = (db: Db, actor: Actor) =>
  db
    .select({
      createdAt: apiKeys.createdAt,
      expiresAt: apiKeys.expiresAt,
      id: apiKeys.id,
      lastUsedAt: apiKeys.lastUsedAt,
      name: apiKeys.name,
      owner: user.name,
      scope: apiKeys.scope,
      userId: member.userId,
    })
    .from(apiKeys)
    .innerJoin(member, eq(member.id, apiKeys.memberId))
    .innerJoin(user, eq(user.id, member.userId))
    .where(
      and(
        eq(member.organizationId, actor.orgId),
        seesAll(actor) ? undefined : eq(member.userId, actor.userId)
      )
    )
    .orderBy(desc(apiKeys.createdAt));

/** Your own keys; owners and admins see the whole workspace's. */
export const listKeys = async (db: Db, actor: Actor) => {
  const rows = await inWorkspace(db, actor);
  const now = new Date();
  return rows.map(({ userId, ...key }) => ({
    ...key,
    expired: key.expiresAt !== null && key.expiresAt <= now,
    mine: userId === actor.userId,
  }));
};

export const revokeKey = async (
  db: Db,
  actor: Actor,
  input: { id: string }
) => {
  const rows = await inWorkspace(db, actor);
  const key = rows.find((k) => k.id === input.id);
  if (!key) {
    throw new NotFoundError("Key not found.");
  }
  await db.delete(apiKeys).where(eq(apiKeys.id, key.id));
  await recordAudit(db, actor, "key.revoke", key.name, { owner: key.owner });
};

/** Who a token is, or null: unknown, expired, or its member is gone or banned. */
export const keyActor = async (db: Db, token: string) => {
  const [row] = await db
    .select({
      banExpires: user.banExpires,
      banned: user.banned,
      email: user.email,
      expiresAt: apiKeys.expiresAt,
      id: apiKeys.id,
      name: apiKeys.name,
      orgId: member.organizationId,
      role: member.role,
      scope: apiKeys.scope,
      userId: member.userId,
    })
    .from(apiKeys)
    .innerJoin(member, eq(member.id, apiKeys.memberId))
    .innerJoin(user, eq(user.id, member.userId))
    .where(eq(apiKeys.tokenHash, hashToken(token)));
  const now = new Date();
  const expired = row?.expiresAt && row.expiresAt <= now;
  const banned = row?.banned && (!row.banExpires || row.banExpires > now);
  if (!row || expired || banned) {
    return null;
  }
  await db
    .update(apiKeys)
    .set({ lastUsedAt: now })
    .where(eq(apiKeys.id, row.id));
  const actor: Actor = {
    grants: await loadGrants(db, row.orgId, row.email, row.role),
    key: { email: row.email, name: row.name },
    orgId: row.orgId,
    role: row.role,
    userId: row.userId,
  };
  return { actor, scope: row.scope };
};
