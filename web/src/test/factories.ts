import { member, organization, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import type { Actor } from "@/server/domain/actor";

let seq = 0;
const next = () => {
  seq += 1;
  return seq;
};

export const makeUser = async (
  db: Db,
  overrides: Partial<typeof user.$inferInsert> = {}
) => {
  const n = next();
  const [row] = await db
    .insert(user)
    .values({
      email: `user${n}@example.com`,
      id: `u${n}`,
      name: `User ${n}`,
      ...overrides,
    })
    .returning();
  return row;
};

export const makeOrg = async (db: Db, id = `o${next()}`) => {
  const [row] = await db
    .insert(organization)
    .values({ createdAt: new Date(), id, name: id, slug: id })
    .returning();
  return row;
};

/** A user who belongs to a fresh organization with the given role. */
export const makeActor = async (
  db: Db,
  role = "owner",
  orgId?: string
): Promise<Actor> => {
  const org = orgId ?? (await makeOrg(db)).id;
  const u = await makeUser(db);
  await db.insert(member).values({
    createdAt: new Date(),
    id: `mem${next()}`,
    organizationId: org,
    role,
    userId: u.id,
  });
  return { grants: null, orgId: org, role, userId: u.id };
};
