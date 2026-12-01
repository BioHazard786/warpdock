// Stacks live on the hosts, not in the database: every call goes through the hub to the host's agent,
// whose guard and policy.yaml have the last word. Here we only check who may ask.
import { asc, eq } from "drizzle-orm";
import { z } from "zod";

import type { Db } from "@/db/client";
import { agents } from "@/db/schema";
import type { JsonObject } from "@/db/schema";
import type { Hub } from "@/server/hub-client";

import { requirePermission } from "./actor";
import type { Actor } from "./actor";
import { ownedAgent } from "./agents";
import { recordAudit } from "./audit";

// Mirrors engine/internal/stack (ops.go, plan.go, deploy.go).
export interface ContainerInfo {
  health?: string;
  id: string;
  image: string;
  name: string;
  service?: string;
  state: string;
}
export interface StackInfo {
  containers: ContainerInfo[];
  managed: boolean;
  name: string;
  workingDir?: string;
}
export interface Inventory {
  containers: ContainerInfo[];
  stacks: StackInfo[];
}
export interface Plan {
  changes: { details?: string[]; kind: string; service: string }[];
  drift: boolean;
  hash: string;
  recreate: string[] | null;
  remove: string[] | null;
  snapshot: {
    bytes: number;
    freeBytes: number;
    mounts: { destination: string; kind: string; name: string }[] | null;
    stop: string[] | null;
  };
  stack: string;
  violations:
    | { allow?: string; detail: string; rule: string; service?: string }[]
    | null;
}
export interface DeployResult {
  id: string;
  outcome: "deployed" | "rolled-back";
  reason?: string;
}

/** What the host remembers of the stack's last deploy; empty after its agent restarts. */
export interface DeployStatus {
  error?: string;
  last?: DeployResult;
  running: boolean;
}

// Page loads wait for every host, and Bun cuts a response that is silent for 10 s.
const INVENTORY_TIMEOUT_MS = 8000;

// Same rule as the agent's policy.StackName, so a typo fails here with a clear message.
const stackName = z
  .string()
  .regex(
    /^[a-z0-9][a-z0-9_-]*$/u,
    "Stack names are lowercase letters, digits, - and _"
  );
export const target = z.object({
  agentId: z.string().min(1),
  stack: stackName,
});
const files = z
  .record(
    z.string().regex(/^[^/\\]+$/u, "File names cannot contain slashes"),
    z.string()
  )
  .optional();

export const planInput = target.extend({ files });
export const deployInput = planInput.extend({
  planHash: z.string().min(1),
  skipSnapshot: z.boolean().optional(),
});
export const actionInput = target.extend({
  op: z.enum(["start", "stop", "restart", "down"]),
});
export const containerInput = z.object({
  agentId: z.string().min(1),
  container: z.string().min(1),
  op: z.enum(["start", "stop", "restart"]),
});
export const streamInput = z.object({
  agentId: z.string().min(1),
  container: z.string().min(1),
  method: z.enum(["logs", "exec"]),
});

/**
 * Runs a change on a host and records it whatever happens: a call that fails or times out
 * here may still have gone through on the host.
 */
const audited = async <T>(
  db: Db,
  actor: Actor,
  action: string,
  name: string,
  run: () => Promise<T>,
  details?: (result: T) => JsonObject
) => {
  try {
    const result = await run();
    await recordAudit(db, actor, action, name, details?.(result));
    return result;
  } catch (error) {
    await recordAudit(db, actor, action, name, {
      error: error instanceof Error ? error.message : String(error),
    });
    throw error;
  }
};

/** Every host of the organization with what runs on it; an offline host carries `error`. */
export const listStacks = async (db: Db, hub: Hub, actor: Actor) => {
  requirePermission(actor, { stack: ["read"] });
  const hosts = await db
    .select({ id: agents.id, name: agents.name })
    .from(agents)
    .where(eq(agents.organizationId, actor.orgId))
    .orderBy(asc(agents.name));
  return Promise.all(
    hosts.map(async (h) => {
      try {
        const inv = (await hub.call(
          h.id,
          "inventory",
          {},
          INVENTORY_TIMEOUT_MS
        )) as Inventory;
        return { ...h, ...inv, error: null };
      } catch (error) {
        return {
          ...h,
          containers: [],
          error: error instanceof Error ? error.message : String(error),
          stacks: [],
        };
      }
    })
  );
};

/** Files can hold secrets (.env), so reading them needs the same right as changing them. */
export const stackFiles = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  await ownedAgent(db, actor, agentId);
  const res = (await hub.call(agentId, "files", { stack })) as {
    files: Record<string, string>;
  };
  return res.files;
};

export const planStack = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = planInput.parse(input);
  await ownedAgent(db, actor, agentId);
  return (await hub.call(agentId, "plan", params)) as Plan;
};

export const deployStack = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = deployInput.parse(input);
  const host = await ownedAgent(db, actor, agentId);
  return audited(
    db,
    actor,
    "stack.deploy",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "deploy", params) as Promise<DeployResult>,
    (res) => ({
      deployId: res.id,
      outcome: res.outcome,
      ...(res.reason ? { reason: res.reason } : {}),
      ...(params.skipSnapshot ? { skipSnapshot: true } : {}),
    })
  );
};

/** Lets the editor pick up a deploy again after a reload or a lost connection. */
export const deployStatus = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  await ownedAgent(db, actor, agentId);
  return (await hub.call(
    agentId,
    "deploy.status",
    { stack },
    INVENTORY_TIMEOUT_MS
  )) as DeployStatus;
};

export const stackAction = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["operate"] });
  const { agentId, ...params } = actionInput.parse(input);
  const host = await ownedAgent(db, actor, agentId);
  await audited(
    db,
    actor,
    `stack.${params.op}`,
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "action", params)
  );
};

export const containerAction = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["operate"] });
  const { agentId, ...params } = containerInput.parse(input);
  const host = await ownedAgent(db, actor, agentId);
  await audited(
    db,
    actor,
    `container.${params.op}`,
    `${host.name}/${params.container}`,
    () => hub.call(agentId, "container", params)
  );
};

/** A one-use ticket the browser trades for the stream WebSocket within 30 s. */
export const streamTicket = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  const { agentId, container, method } = streamInput.parse(input);
  requirePermission(actor, { stack: [method] });
  const host = await ownedAgent(db, actor, agentId);
  const ticket = await hub.ticket(agentId, method, {
    container,
    // Always sent; the viewer decides whether to show them.
    ...(method === "logs" ? { timestamps: true } : {}),
  });
  if (method === "exec") {
    await recordAudit(db, actor, "container.exec", `${host.name}/${container}`);
  }
  return ticket;
};
