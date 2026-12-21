import { and, asc, eq, or } from "drizzle-orm";

import { member, organization, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { can } from "@/lib/access";

import type { Actor } from "./actor";
import { loadGrants } from "./grants";

/**
 * Whether this user may see who else is in the organization a request names: a client may not.
 * Every organization named is checked, whichever of them the endpoint would go by.
 */
export const seesMembers = async (
  db: Db,
  userId: string,
  named: { id?: string | null; slug?: string | null }
) => {
  const rows = await db
    .select({ role: member.role })
    .from(member)
    .innerJoin(organization, eq(organization.id, member.organizationId))
    .where(
      and(
        eq(member.userId, userId),
        or(
          named.id ? eq(organization.id, named.id) : undefined,
          named.slug ? eq(organization.slug, named.slug) : undefined
        )
      )
    );
  return rows.every((r) => can(r.role, { stack: ["logs"] }));
};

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
  let actor: Actor | null = null;
  if (current) {
    const [who] = await db
      .select({ email: user.email })
      .from(user)
      .where(eq(user.id, userId));
    actor = {
      grants: await loadGrants(db, current.id, who.email, current.role),
      orgId: current.id,
      role: current.role,
      userId,
    };
  }
  return { actor, organizations };
};
