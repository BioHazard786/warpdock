import { can } from "@/lib/access";
import type { Permissions } from "@/lib/access";

/** The signed-in user acting inside their active organization. */
export interface Actor {
  /** null: every stack. Otherwise only these, as "agentId/stack". */
  grants: string[] | null;
  /** Set when the request came with one of this member's API keys. */
  key?: { email: string; name: string };
  orgId: string;
  role: string;
  userId: string;
}

export class ForbiddenError extends Error {
  constructor(message = "You do not have permission to do that.") {
    super(message);
    this.name = "ForbiddenError";
  }
}

/** A refusal as the browser gets it: a server function's error arrives with its message only. */
export const isForbidden = (error: unknown) =>
  error instanceof Error && error.message.startsWith("You do not have ");

export class NotFoundError extends Error {
  constructor(message = "Not found.") {
    super(message);
    this.name = "NotFoundError";
  }
}

export const requirePermission = (actor: Actor, permissions: Permissions) => {
  if (!can(actor.role, permissions)) {
    throw new ForbiddenError();
  }
};

export const grantKey = (agentId: string, stack: string) =>
  `${agentId}/${stack}`;

export const mayAccess = (actor: Actor, agentId: string, stack: string) =>
  actor.grants?.includes(grantKey(agentId, stack)) ?? true;

export const requireStack = (actor: Actor, agentId: string, stack: string) => {
  if (!mayAccess(actor, agentId, stack)) {
    throw new ForbiddenError("You do not have access to this stack.");
  }
};

/** For what is about more than one stack: the audit log, a host's resources. */
export const requireUnlimited = (actor: Actor) => {
  if (actor.grants !== null) {
    throw new ForbiddenError();
  }
};
