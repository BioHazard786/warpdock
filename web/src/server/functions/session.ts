import { createServerFn } from "@tanstack/react-start";
import { count } from "drizzle-orm";

import { user } from "@/db/auth-schema";
import { db } from "@/db/index";

import { oidc } from "../env";
import { getSessionContext } from "../session";

export const getSessionFn = createServerFn({ method: "GET" }).handler(() =>
  getSessionContext()
);

/** The sign-in provider's display name, or null. Safe to show signed out. */
export const oidcNameFn = createServerFn({ method: "GET" }).handler(
  () => oidc()?.name ?? null
);

/** True until the first account exists, so /setup knows whether to show itself. */
export const needsSetupFn = createServerFn({ method: "GET" }).handler(
  async () => {
    const [{ n }] = await db.select({ n: count() }).from(user);
    return n === 0;
  }
);
