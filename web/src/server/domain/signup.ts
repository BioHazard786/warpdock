import { createHash, timingSafeEqual } from "node:crypto";

import { and, count, eq, gt, sql } from "drizzle-orm";

import { invitation, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";

export class SignupDeniedError extends Error {
  constructor(message = "Sign-up requires an invitation.") {
    super(message);
    this.name = "SignupDeniedError";
  }
}

export interface SignupCredentials {
  email: string;
  invitationId?: string | null;
  setupToken?: string | null;
}

const digest = (s: string) => createHash("sha256").update(s).digest();

const openInvitation = () =>
  and(eq(invitation.status, "pending"), gt(invitation.expiresAt, new Date()));

/**
 * Nobody self-registers: the first account claims the instance (guarded by the
 * setup token when configured) and every later account needs a pending
 * organization invitation addressed to its email.
 */
export const authorizeSignup = async (
  db: Db,
  creds: SignupCredentials,
  opts: { setupToken?: string } = {}
): Promise<"admin" | "user"> => {
  const [{ n }] = await db.select({ n: count() }).from(user);
  if (n === 0) {
    if (
      opts.setupToken &&
      !timingSafeEqual(digest(creds.setupToken ?? ""), digest(opts.setupToken))
    ) {
      throw new SignupDeniedError("A valid setup token is required.");
    }
    return "admin";
  }
  if (!creds.invitationId) {
    throw new SignupDeniedError();
  }
  const [inv] = await db
    .select({ email: invitation.email })
    .from(invitation)
    .where(and(eq(invitation.id, creds.invitationId), openInvitation()));
  if (inv?.email.toLowerCase() !== creds.email.toLowerCase()) {
    throw new SignupDeniedError();
  }
  return "user";
};

/**
 * An account made by the sign-in provider carries no invite link, so the address
 * it vouches for is the credential. No invitation exists before the first
 * account, so a provider can never claim the instance.
 */
export const authorizeProviderSignup = async (
  db: Db,
  creds: { email: string; emailVerified?: boolean }
): Promise<"user"> => {
  if (creds.emailVerified !== true) {
    throw new SignupDeniedError();
  }
  const [inv] = await db
    .select({ id: invitation.id })
    .from(invitation)
    .where(
      and(
        eq(sql`lower(${invitation.email})`, creds.email.toLowerCase()),
        openInvitation()
      )
    )
    .limit(1);
  if (!inv) {
    throw new SignupDeniedError();
  }
  return "user";
};
