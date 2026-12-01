import { describe, expect, it } from "vitest";

import { createTestDb } from "@/test/db";
import { makeActor, makeOrg } from "@/test/factories";

import { resolveActor } from "./membership";

describe(resolveActor, () => {
  it("uses the session's active organization and the member's role there", async () => {
    const db = createTestDb();
    const a = await makeActor(db, "editor");
    const got = await resolveActor(db, a.userId, a.orgId);
    expect(got.actor).toEqual(a);
    expect(got.organizations).toEqual([
      { id: a.orgId, name: a.orgId, role: "editor", slug: a.orgId },
    ]);
  });

  it("falls back to the first membership when the active org is missing or foreign", async () => {
    const db = createTestDb();
    const a = await makeActor(db, "viewer");
    const foreign = await makeOrg(db);
    expect((await resolveActor(db, a.userId, null)).actor?.orgId).toBe(a.orgId);
    expect((await resolveActor(db, a.userId, foreign.id)).actor).toMatchObject({
      orgId: a.orgId,
      role: "viewer",
    });
  });

  it("returns no actor for a user without memberships", async () => {
    const db = createTestDb();
    const got = await resolveActor(db, "nobody", null);
    expect(got).toEqual({ actor: null, organizations: [] });
  });
});
