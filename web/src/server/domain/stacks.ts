// Stacks live on the hosts, not in the database: every call goes through the hub to the host's agent,
// whose guard and policy.yaml have the last word. Here we only check who may ask.
import { and, asc, eq, inArray } from "drizzle-orm";
import { z } from "zod";

import { member, user } from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { agents } from "@/db/schema";
import type { JsonObject } from "@/db/schema";
import { can } from "@/lib/access";
import { isFilePath } from "@/lib/file-path";
import type { Hub } from "@/server/hub-client";

import {
  ForbiddenError,
  mayAccess,
  NotFoundError,
  requirePermission,
  requireStack,
} from "./actor";
import type { Actor } from "./actor";
import { ownedAgent, ownedStack } from "./agents";
import { recordAudit } from "./audit";

// Mirrors engine/internal/stack (ops.go, plan.go, deploy.go).
export interface ContainerInfo {
  health?: string;
  id: string;
  image: string;
  name: string;
  /** Published on the host, as "8080→80/tcp". */
  ports?: string[];
  service?: string;
  state: string;
  /** Where proxy labels route to it. */
  urls?: string[];
}
export interface StackInfo {
  containers: ContainerInfo[];
  /** How its backups are doing: fresh, stale or failing; absent when they are off. */
  backup?: string;
  /** policy.yaml gives it rights beyond the default: whoever deploys it may control the host. */
  elevated?: boolean;
  managed: boolean;
  name: string;
  /** Proposals waiting for a human. */
  proposals?: number;
  /** Newer images waiting. */
  updates?: number;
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
  restore?: { data: boolean; id: string };
  snapshot: {
    bytes: number;
    freeBytes: number;
    mounts: { destination: string; kind: string; name: string }[] | null;
    /** Folders the stack writes that stay as they are; older agents do not say. */
    skipped?: { path: string; reason: string }[];
    stop: string[] | null;
  };
  stack: string;
  violations:
    | { allow?: string; detail: string; rule: string; service?: string }[]
    | null;
}
/** interrupted: the agent stopped before it changed anything, and started the stack again. */
export type DeployOutcome = "deployed" | "rolled-back" | "interrupted";
export interface DeployResult {
  id: string;
  outcome: DeployOutcome;
  reason?: string;
}

/** One deploy as the host recorded it (engine/internal/stack/history.go). */
export interface HistoryEntry {
  /** A user ID on the host; here, the member's name. */
  by?: string;
  changes: Plan["changes"];
  /** The data from before the deploy is still on the host. */
  data: boolean;
  files: string[];
  finished: string;
  id: string;
  /** backed-up: a scheduled or manual backup, no deploy. */
  outcome: DeployOutcome | "backed-up";
  reason?: string;
  /** A Git deploy: the commit and its first line. */
  commit?: string;
  message?: string;
  /** The proposal it deployed. */
  proposal?: string;
  started: string;
  trigger: string;
}

/** engine/internal/stack/git.go */
export interface GitState {
  branch: string;
  checked: string;
  deployed?: string;
  error?: string;
  /** SHA-256 fingerprint of the SSH server's key, trusted on first use. */
  hostKey?: string;
  interval?: string;
  mode: "propose" | "auto";
  path?: string;
  /** Add it to the repository as a read-only deploy key. */
  publicKey: string;
  seen?: string;
  /** The files Git owns: those of the commit deployed last. */
  tracked: string[];
  url: string;
}

/** A set of files waiting on the host for someone to deploy or reject it. */
export interface Proposal {
  author?: string;
  commit?: string;
  created: string;
  /** Files it deletes. */
  deletes?: string[];
  /** Files it writes. */
  files: string[];
  id: string;
  message?: string;
  /** Set once a deploy of it rolled back; it stays until replaced or rejected. */
  outcome?: DeployOutcome;
  reason?: string;
  source: "api" | "git" | "hook";
}
export interface ProposalDetail extends Omit<Proposal, "files"> {
  /** Files that are not UTF-8 text, by name only. */
  binary?: string[];
  files: Record<string, string>;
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
    z
      .string()
      .refine(
        isFilePath,
        "Use a relative path inside the stack, at most 5 folders deep"
      ),
    z.string()
  )
  .optional();

const deployId = z.string().regex(/^[\w.-]+$/u);
// Undo a deploy: back to how the stack was before it. The host takes the files from its history.
const restore = z
  .object({
    data: z.boolean(),
    id: deployId,
  })
  .optional();

// A proposal waiting on the host (engine/internal/stack/proposal.go), deployed as it is.
const proposal = deployId.optional();
const alone = (v: { files?: object; proposal?: string; restore?: object }) =>
  !(v.proposal && (v.files || v.restore));
const ALONE = "A proposal is deployed as it is, without other files or an undo";
const planFields = target.extend({ files, proposal, restore });
export const planInput = planFields.refine(alone, ALONE);
export const deployInput = planFields
  .extend({
    planHash: z.string().min(1),
    skipSnapshot: z.boolean().optional(),
  })
  .refine(alone, ALONE);
export const proposalInput = target.extend({ id: deployId });

// The agent checks these again (engine/internal/stack/git.go); here they fail with a clear message.
export const gitLinkInput = target.extend({
  branch: z
    .string()
    .regex(/^[A-Za-z0-9._/][A-Za-z0-9._/-]*$/u, "Not a branch name"),
  interval: z
    .string()
    .regex(/^\d+[mh]$/u, "Use minutes or hours, e.g. 5m")
    .optional(),
  mode: z.enum(["propose", "auto"]),
  path: z
    .string()
    .refine(isFilePath, "A folder inside the repository, like stacks/web")
    .optional(),
  url: z
    .string()
    .min(1)
    .refine(
      (u) => !/^https:\/\/[^/]*@/u.test(u),
      "Put no credentials in the URL: use SSH with the host's deploy key"
    ),
});
export const actionInput = target.extend({
  op: z.enum(["start", "stop", "restart", "down"]),
});
export const containerInput = z.object({
  agentId: z.string().min(1),
  container: z.string().min(1),
  op: z.enum(["start", "stop", "restart"]),
  /** The container's stack; needed from a member who is limited to some stacks. */
  stack: stackName.optional(),
});
export const streamInput = z.discriminatedUnion("method", [
  z.object({
    agentId: z.string().min(1),
    container: z.string().min(1),
    method: z.enum(["logs", "exec", "stats"]),
    stack: stackName.optional(),
  }),
  // A deploy's output: deploy `id`, or with `wait` the one about to start.
  z.object({
    agentId: z.string().min(1),
    id: deployId.optional(),
    method: z.literal("deploy"),
    stack: stackName,
    wait: z.boolean().optional(),
  }),
]);

/**
 * API keys get the agent's redacted answers. An agent from before keys knows none of these methods,
 * so it refuses them rather than answer with secrets.
 */
const hostMethod = (actor: Actor, name: string) =>
  actor.key ? `${name}.redacted` : name;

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
  const theirs = hosts.filter(
    (h) => actor.grants?.some((g) => g.startsWith(`${h.id}/`)) ?? true
  );
  return Promise.all(
    theirs.map(async (h) => {
      try {
        const inv = (await hub.call(
          h.id,
          "inventory",
          {},
          INVENTORY_TIMEOUT_MS
        )) as Inventory;
        const shown = actor.grants
          ? {
              containers: [],
              stacks: inv.stacks.filter((x) => mayAccess(actor, h.id, x.name)),
            }
          : inv;
        return { ...h, ...shown, error: null };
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
  await ownedStack(db, actor, agentId, stack);
  const res = (await hub.call(agentId, hostMethod(actor, "files"), {
    stack,
  })) as {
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
  await ownedStack(db, actor, agentId, params.stack);
  return (await hub.call(agentId, hostMethod(actor, "plan"), params)) as Plan;
};

export const deployStack = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = deployInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  const action = params.proposal ? "stack.approve" : "stack.deploy";
  return audited(
    db,
    actor,
    params.restore ? "stack.restore" : action,
    `${host.name}/${params.stack}`,
    () =>
      hub.call(agentId, hostMethod(actor, "deploy"), {
        ...params,
        by: actor.userId,
      }) as Promise<DeployResult>,
    (res) => ({
      deployId: res.id,
      outcome: res.outcome,
      ...(res.reason ? { reason: res.reason } : {}),
      ...(params.skipSnapshot ? { skipSnapshot: true } : {}),
      ...(params.restore ? { restore: params.restore } : {}),
      ...(params.proposal ? { proposal: params.proposal } : {}),
    })
  );
};

/** A stack's Git link, with the public half of the host's deploy key; null when it has none. */
export const gitState = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  return (await hub.call(agentId, "git", { stack })) as GitState | null;
};

export const linkGit = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = gitLinkInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  return audited(
    db,
    actor,
    "stack.git-link",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "git.link", params) as Promise<GitState>,
    () => ({ branch: params.branch, mode: params.mode, url: params.url })
  );
};

/** Fetches now; a new commit becomes a proposal, deployed at once in auto mode. */
export const checkGit = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  return audited(
    db,
    actor,
    "stack.git-check",
    `${host.name}/${stack}`,
    () => hub.call(agentId, "git.check", { stack }) as Promise<GitState>
  );
};

/** The stack keeps its files and becomes a plain one; the host forgets the deploy key. */
export const unlinkGit = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  await audited(db, actor, "stack.git-unlink", `${host.name}/${stack}`, () =>
    hub.call(agentId, "git.unlink", { stack })
  );
};

/** What waits on the host for a human: commit, message and author, never file contents. */
export const listProposals = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
): Promise<Proposal[]> => {
  requirePermission(actor, { stack: ["read"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  const res = (await hub.call(agentId, hostMethod(actor, "proposals"), {
    stack,
  })) as {
    proposals: Proposal[];
  };
  // A client sees that something waits, not the team's commit messages and names.
  return can(actor.role, { stack: ["logs"] })
    ? res.proposals
    : res.proposals.map(
        ({ author: _a, commit: _c, message: _m, ...rest }) => rest
      );
};

/** A proposal's files: like the stack's own, they can hold secrets. */
export const proposalDetail = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = proposalInput.parse(input);
  await ownedStack(db, actor, agentId, params.stack);
  return (await hub.call(
    agentId,
    hostMethod(actor, "proposal"),
    params
  )) as ProposalDetail;
};

const createInput = target.extend({ files: files.unwrap() });

/** An API key's files, waiting on the host for a person to deploy or reject. */
export const createProposal = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { key } = actor;
  if (!key) {
    throw new ForbiddenError();
  }
  const { agentId, ...params } = createInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  return audited(
    db,
    actor,
    "stack.propose",
    `${host.name}/${params.stack}`,
    () =>
      hub.call(agentId, "proposals.create", {
        ...params,
        author: `${key.email} · ${key.name}`,
      }) as Promise<Proposal>,
    (res) => ({ proposal: res.id })
  );
};

const tailInput = target.extend({
  container: z.string().min(1),
  tail: z.coerce.number().int().min(1).max(500).default(100),
});

/** The last lines of a container's log for an API key, the stack's secrets hidden by the host. */
export const logTail = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["logs"] });
  const { agentId, ...params } = tailInput.parse(input);
  await ownedStack(db, actor, agentId, params.stack);
  return (await hub.call(agentId, "logs.tail", params)) as { lines: string[] };
};

export const rejectProposal = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = proposalInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  await audited(
    db,
    actor,
    "stack.reject",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "proposals.reject", params),
    () => ({ proposal: params.id })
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
  await ownedStack(db, actor, agentId, stack);
  return (await hub.call(
    agentId,
    "deploy.status",
    { stack },
    INVENTORY_TIMEOUT_MS
  )) as DeployStatus;
};

/**
 * The host's record of a stack's deploys, newest first. Failure reasons can quote container
 * output, so this needs the right to read logs. Only this workspace's members are named.
 */
export const stackHistory = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
): Promise<HistoryEntry[]> => {
  requirePermission(actor, { stack: ["logs"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  const { deploys } = (await hub.call(agentId, hostMethod(actor, "history"), {
    stack,
  })) as {
    deploys: HistoryEntry[];
  };
  const ids = [...new Set(deploys.flatMap((d) => (d.by ? [d.by] : [])))];
  const rows = ids.length
    ? await db
        .select({ id: user.id, name: user.name })
        .from(member)
        .innerJoin(user, eq(user.id, member.userId))
        .where(
          and(eq(member.organizationId, actor.orgId), inArray(user.id, ids))
        )
    : [];
  const names = new Map(rows.map((r) => [r.id, r.name]));
  return deploys.map((d) =>
    d.by ? { ...d, by: names.get(d.by) ?? "a former member" } : d
  );
};

/** engine/internal/stack/update.go */
export interface UpdatePolicy {
  auto: boolean;
  /** Minimum time the host must have known an image before installing it, e.g. "24h". */
  minAge: string;
  /** "03:00-05:00", UTC. */
  window: string;
}
export interface Updates {
  checked: string;
  error?: string;
  held: string[];
  last?: {
    at: string;
    deploy?: string;
    detail?: string;
    outcome: "nothing" | "skipped" | "deployed" | "rolled-back" | "failed";
  };
  policy: UpdatePolicy;
  updates: {
    current: string;
    held: boolean;
    image: string;
    latest: string;
    service: string;
    since: string;
  }[];
}

export const pullInput = target.extend({
  services: z.array(z.string().regex(/^[\w.-]+$/u)).min(1),
});
export const policyInput = target.extend({
  policy: z.object({
    auto: z.boolean(),
    minAge: z.string().regex(/^\d+[hm]$/u, "Use hours or minutes, e.g. 24h"),
    window: z
      .string()
      .regex(/^\d{2}:\d{2}-\d{2}:\d{2}$/u, "Use HH:MM-HH:MM, in UTC"),
  }),
});

/** Newer images under the tags a stack uses, as the host last found them; check asks the registries. */
export const stackUpdates = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown,
  check = false
) => {
  requirePermission(actor, { stack: [check ? "deploy" : "read"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  return (await hub.call(
    agentId,
    check ? "updates.check" : "updates",
    { stack },
    check ? undefined : INVENTORY_TIMEOUT_MS
  )) as Updates;
};

/** Downloads newer images. Nothing restarts until the stack is deployed. */
export const pullUpdates = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = pullInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  return audited(
    db,
    actor,
    "stack.pull",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "updates.pull", params) as Promise<Updates>,
    () => ({ services: params.services })
  );
};

export const setUpdatePolicy = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, ...params } = policyInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  return audited(
    db,
    actor,
    "stack.auto-update",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "updates.policy", params) as Promise<Updates>,
    () => ({ ...params.policy })
  );
};

export const stackAction = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["operate"] });
  const { agentId, ...params } = actionInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  await audited(
    db,
    actor,
    `stack.${params.op}`,
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "action", params)
  );
};

/**
 * A limited member's container must be shown to be in a stack of theirs: found by full ID or name
 * under it in the host's inventory, and passed on by ID, which (like its stack) never changes.
 */
const grantedContainer = async (
  hub: Hub,
  actor: Actor,
  agentId: string,
  stack: string | undefined,
  container: string
) => {
  if (actor.grants === null) {
    return container;
  }
  if (!stack) {
    throw new ForbiddenError("You do not have access to this container.");
  }
  const inv = (await hub.call(
    agentId,
    "inventory",
    {},
    INVENTORY_TIMEOUT_MS
  )) as Inventory;
  const found = inv.stacks
    .find((s) => s.name === stack)
    ?.containers.find((c) => c.id === container || c.name === container);
  if (!found) {
    throw new NotFoundError("Container not found.");
  }
  return found.id;
};

export const containerAction = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  requirePermission(actor, { stack: ["operate"] });
  const { agentId, container, op, stack } = containerInput.parse(input);
  if (stack) {
    requireStack(actor, agentId, stack);
  }
  const host = await ownedAgent(db, actor, agentId);
  const id = await grantedContainer(hub, actor, agentId, stack, container);
  await audited(db, actor, `container.${op}`, `${host.name}/${container}`, () =>
    hub.call(agentId, "container", { container: id, op })
  );
};

/** A one-use ticket the browser trades for the stream WebSocket within 30 s. */
export const streamTicket = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  const req = streamInput.parse(input);
  // A deploy's output can quote containers, like their logs. Resource use is no secret from
  // anyone who sees what runs.
  const needed = { deploy: "logs", exec: "exec", logs: "logs", stats: "read" };
  requirePermission(actor, {
    stack: [needed[req.method] as "exec" | "logs" | "read"],
  });
  if (req.stack) {
    requireStack(actor, req.agentId, req.stack);
  }
  const host = await ownedAgent(db, actor, req.agentId);
  if (req.method === "deploy") {
    const { agentId, method, ...params } = req;
    return hub.ticket(agentId, method, params);
  }
  const { agentId, container, method, stack } = req;
  const id = await grantedContainer(hub, actor, agentId, stack, container);
  const ticket = await hub.ticket(agentId, method, {
    container: id,
    // Always sent; the viewer decides whether to show them.
    ...(method === "logs" ? { timestamps: true } : {}),
  });
  if (method === "exec") {
    await recordAudit(db, actor, "container.exec", `${host.name}/${container}`);
  }
  return ticket;
};

/** A copy in the host's backup repository (engine/internal/backup/store.go). */
export interface BackupCopy {
  bytes: number;
  host: string;
  id: string;
  key: string;
  stack: string;
  taken: string;
  trigger: string;
}
/** engine/internal/stack/backup.go; everything about it is set in backup.yaml on the host. */
export interface BackupStatus {
  configured: boolean;
  copyError?: string;
  /** s3 or folder; absent: snapshots stay on the host. */
  destination?: string;
  drill?: { at: string; id?: string; ok: boolean; reason?: string };
  error?: string;
  /** Absent when backup.yaml skips the stack. */
  every?: string;
  fetchError?: string;
  fetched?: BackupCopy;
  health: "off" | "fresh" | "stale" | "failing";
  lastBackup?: string;
  lastCopy?: string;
  lockDays?: number;
  outageSeconds?: number;
  /** Snapshots waiting to be uploaded. */
  pending?: number;
  running?: "backup" | "fetch" | "drill";
  /** "02:00-04:00", UTC. */
  window?: string;
}

/** How a stack's backups are doing. Error texts can quote paths and containers, like logs. */
export const backupStatus = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
): Promise<BackupStatus> => {
  requirePermission(actor, { stack: ["read"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  const status = (await hub.call(
    agentId,
    hostMethod(actor, "backups"),
    { stack },
    INVENTORY_TIMEOUT_MS
  )) as BackupStatus;
  if (can(actor.role, { stack: ["logs"] })) {
    return status;
  }
  const {
    copyError: _c,
    drill,
    error: _e,
    fetchError: _f,
    ...shown
  } = status;
  return drill
    ? { ...shown, drill: { at: drill.at, id: drill.id, ok: drill.ok } }
    : shown;
};

/** API keys only read backup status. */
const person = (actor: Actor) => {
  requirePermission(actor, { stack: ["deploy"] });
  if (actor.key) {
    throw new ForbiddenError();
  }
};

/**
 * Copies are found by stack name in a repository that several hosts can share, so a grant for
 * `web` on one host says nothing about a copy of another host's `web`.
 */
const allStacks = (actor: Actor) => {
  if (actor.grants !== null) {
    throw new ForbiddenError(
      "Copies can come from other hosts, so they need access to all stacks."
    );
  }
};

export const listCopies = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  person(actor);
  allStacks(actor);
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  const res = (await hub.call(agentId, "backups.copies", { stack })) as {
    copies: BackupCopy[] | null;
  };
  return res.copies ?? [];
};

/** Takes a backup now; the host answers at once and works in the background. */
export const runBackup = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  person(actor);
  const { agentId, stack } = target.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  return audited(
    db,
    actor,
    "stack.backup",
    `${host.name}/${stack}`,
    () =>
      hub.call(agentId, "backups.run", {
        by: actor.userId,
        stack,
      }) as Promise<BackupStatus>
  );
};

export const fetchInput = target.extend({
  key: z.string().regex(/^[\w-]+$/u),
});

/** Brings a copy onto the host, where restoring it is an ordinary undo. */
export const fetchCopy = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  person(actor);
  allStacks(actor);
  const { agentId, ...params } = fetchInput.parse(input);
  const host = await ownedStack(db, actor, agentId, params.stack);
  return audited(
    db,
    actor,
    "stack.fetch-copy",
    `${host.name}/${params.stack}`,
    () => hub.call(agentId, "backups.fetch", params) as Promise<BackupStatus>,
    () => ({ copy: params.key })
  );
};

/** Boots the newest copy beside the stack to prove it restores. */
export const runDrill = async (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: unknown
) => {
  person(actor);
  const { agentId, stack } = target.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  return audited(
    db,
    actor,
    "stack.drill",
    `${host.name}/${stack}`,
    () => hub.call(agentId, "drill", { stack }) as Promise<BackupStatus>
  );
};
