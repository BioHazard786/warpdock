// Per-stack grants: which of a workspace's stacks a member sees. The member's role says what they may
// do with them. Owners and admins are never limited.
import { and, asc, eq, inArray } from "drizzle-orm";
import { z } from "zod";

import type { Db } from "@/db/client";
import { agents, memberLimits, stackGrants } from "@/db/schema";
import { can } from "@/lib/access";

import { grantKey, NotFoundError, requirePermission } from "./actor";
import type { Actor } from "./actor";
import { recordAudit } from "./audit";

/** What a member of `role` with this email may see; null for everything. */
export const loadGrants = async (
  db: Db,
  orgId: string,
  email: string,
  role: string
) => {
  if (can(role, { member: ["update"] })) {
    return null;
  }
  const who = email.toLowerCase();
  const [limited] = await db
    .select({ email: memberLimits.email })
    .from(memberLimits)
    .where(
      and(eq(memberLimits.organizationId, orgId), eq(memberLimits.email, who))
    );
  if (!limited) {
    return null;
  }
  const rows = await db
    .select({ agentId: stackGrants.agentId, stack: stackGrants.stack })
    .from(stackGrants)
    .where(
      and(eq(stackGrants.organizationId, orgId), eq(stackGrants.email, who))
    );
  return rows.map((r) => grantKey(r.agentId, r.stack));
};

export const limitInput = z.object({
  email: z.email().transform((e) => e.toLowerCase()),
  /** null: every stack. */
  stacks: z
    .array(
      z.object({
        agentId: z.string().min(1),
        stack: z.string().regex(/^[a-z0-9][a-z0-9_-]*$/u, "Not a stack name"),
      })
    )
    .nullable(),
});

export const setLimit = async (db: Db, actor: Actor, input: unknown) => {
  requirePermission(actor, { member: ["update"] });
  const { email, stacks } = limitInput.parse(input);
  const hosts = [...new Set(stacks?.map((s) => s.agentId))];
  if (hosts.length > 0) {
    const owned = await db
      .select({ id: agents.id })
      .from(agents)
      .where(
        and(eq(agents.organizationId, actor.orgId), inArray(agents.id, hosts))
      );
    if (owned.length !== hosts.length) {
      throw new NotFoundError("Host not found.");
    }
  }
  const theirs = and(
    eq(stackGrants.organizationId, actor.orgId),
    eq(stackGrants.email, email)
  );
  // bun:sqlite transactions are synchronous; all or nothing, so a failure never widens access.
  db.transaction((tx) => {
    tx.delete(stackGrants).where(theirs).run();
    tx.delete(memberLimits)
      .where(
        and(
          eq(memberLimits.organizationId, actor.orgId),
          eq(memberLimits.email, email)
        )
      )
      .run();
    if (stacks) {
      tx.insert(memberLimits)
        .values({ email, organizationId: actor.orgId })
        .run();
      for (const s of stacks) {
        tx.insert(stackGrants)
          .values({ ...s, email, organizationId: actor.orgId })
          .onConflictDoNothing()
          .run();
      }
    }
  });
  await recordAudit(db, actor, "member.limit", email, {
    stacks: stacks?.map((s) => `${s.agentId}/${s.stack}`) ?? "all",
  });
};

/** Every limited email of the workspace with what it may see. */
export const listLimits = async (db: Db, actor: Actor) => {
  requirePermission(actor, { member: ["update"] });
  const limited = await db
    .select({ email: memberLimits.email })
    .from(memberLimits)
    .where(eq(memberLimits.organizationId, actor.orgId))
    .orderBy(asc(memberLimits.email));
  const rows = await db
    .select({
      agentId: stackGrants.agentId,
      email: stackGrants.email,
      stack: stackGrants.stack,
    })
    .from(stackGrants)
    .where(eq(stackGrants.organizationId, actor.orgId))
    .orderBy(asc(stackGrants.stack));
  return limited.map(({ email }) => ({
    email,
    stacks: rows
      .filter((r) => r.email === email)
      .map(({ agentId, stack }) => ({ agentId, stack })),
  }));
};
