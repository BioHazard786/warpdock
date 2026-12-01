import { asc, eq } from "drizzle-orm";

import { member, organization } from "@/db/auth-schema";
import type { Db } from "@/db/client";

import type { Actor } from "./actor";

/**
 * Picks the organization a request acts in: the session's active one if the
 * user still belongs to it, otherwise their oldest membership.
 */
export const resolveActor = async (
  db: Db,
  userId: string,
  activeOrgId: string | null | undefined
) => {
  const organizations = await db
    .select({
      id: organization.id,
      name: organization.name,
      role: member.role,
      slug: organization.slug,
    })
    .from(member)
    .innerJoin(organization, eq(organization.id, member.organizationId))
    .where(eq(member.userId, userId))
    .orderBy(asc(member.createdAt));
  const current =
    organizations.find((o) => o.id === activeOrgId) ?? organizations[0];
  const actor: Actor | null = current
    ? { orgId: current.id, role: current.role, userId }
    : null;
  return { actor, organizations };
};
