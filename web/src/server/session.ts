import { getRequest } from "@tanstack/react-start/server";

import { db } from "@/db/index";
import { auth } from "@/lib/auth";

import { resolveActor } from "./domain/membership";

/** The signed-in user, their organizations and the actor for the active one; null when signed out. */
export const getSessionContext = async () => {
  const session = await auth.api.getSession({ headers: getRequest().headers });
  if (!session) {
    return null;
  }
  const { actor, organizations } = await resolveActor(
    db,
    session.user.id,
    session.session.activeOrganizationId
  );
  const u = session.user as typeof session.user & {
    role?: string | null;
    twoFactorEnabled?: boolean | null;
  };
  return {
    actor,
    organizations,
    user: {
      email: u.email,
      id: u.id,
      isAdmin: u.role === "admin",
      name: u.name,
      twoFactorEnabled: Boolean(u.twoFactorEnabled),
    },
  };
};
