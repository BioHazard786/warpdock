import { describe, expect, it } from "vitest";

import { invitation } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { createTestDb } from "@/test/db";
import { makeOrg, makeUser } from "@/test/factories";

import { authorizeSignup, SignupDeniedError } from "./signup";

const HOUR = 60 * 60 * 1000;

const invite = async (
  db: Db,
  overrides: Partial<typeof invitation.$inferInsert> = {}
) => {
  const org = await makeOrg(db);
  const inviter = await makeUser(db);
  const [row] = await db
    .insert(invitation)
    .values({
      email: "new@x.com",
      expiresAt: new Date(Date.now() + HOUR),
      id: crypto.randomUUID(),
      inviterId: inviter.id,
      organizationId: org.id,
      role: "editor",
      status: "pending",
      ...overrides,
    })
    .returning();
  return row;
};

describe(authorizeSignup, () => {
  it("makes the very first account the instance admin", async () => {
    const db = createTestDb();
    await expect(authorizeSignup(db, { email: "a@x.com" })).resolves.toBe(
      "admin"
    );
  });

  it("requires the setup token for the first account when one is configured", async () => {
    const db = createTestDb();
    const opts = { setupToken: "s3cret" };
    await expect(
      authorizeSignup(db, { email: "a@x.com", setupToken: "nope" }, opts)
    ).rejects.toBeInstanceOf(SignupDeniedError);
    await expect(
      authorizeSignup(db, { email: "a@x.com" }, opts)
    ).rejects.toBeInstanceOf(SignupDeniedError);
    await expect(
      authorizeSignup(db, { email: "a@x.com", setupToken: "s3cret" }, opts)
    ).resolves.toBe("admin");
  });

  it("rejects uninvited sign-ups once someone exists", async () => {
    const db = createTestDb();
    await makeUser(db);
    await expect(
      authorizeSignup(db, { email: "stranger@x.com" })
    ).rejects.toBeInstanceOf(SignupDeniedError);
  });

  it("accepts a pending invitation for the same email (case-insensitive)", async () => {
    const db = createTestDb();
    const inv = await invite(db);
    await expect(
      authorizeSignup(db, { email: "New@X.com", invitationId: inv.id })
    ).resolves.toBe("user");
  });

  it("rejects an invitation that is expired, cancelled, for another email, or unknown", async () => {
    const db = createTestDb();
    const expired = await invite(db, { expiresAt: new Date(Date.now() - 1) });
    const cancelled = await invite(db, { status: "canceled" });
    const other = await invite(db, { email: "someone@x.com" });
    const cases = [
      { email: "new@x.com", invitationId: expired.id },
      { email: "new@x.com", invitationId: cancelled.id },
      { email: "new@x.com", invitationId: other.id },
      { email: "new@x.com", invitationId: "made-up" },
    ];
    for (const c of cases) {
      await expect(authorizeSignup(db, c)).rejects.toBeInstanceOf(
        SignupDeniedError
      );
    }
  });
});
