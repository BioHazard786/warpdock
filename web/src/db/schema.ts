// Warpdock tables. Drizzle owns the schema; the hub reads `agents` with raw SQL and must see exactly
// the columns in protocol/schema.sql, so renaming anything here means updating engine/internal/store.
// Timestamps are unix milliseconds everywhere (integer), JSON lives in text columns.
import { sql } from "drizzle-orm";
import {
  index,
  integer,
  primaryKey,
  sqliteTable,
  text,
} from "drizzle-orm/sqlite-core";

import { member, organization, user } from "./auth-schema";

/** JSON stored in text columns; typed so server functions can serialise it. */
export type Json =
  | string
  | number
  | boolean
  | null
  | Json[]
  | { [key: string]: Json };
export type JsonObject = Record<string, Json>;

const id = () =>
  text("id")
    .primaryKey()
    .$defaultFn(() => crypto.randomUUID());

const nowMs = sql`(cast(unixepoch('subsecond') * 1000 as integer))`;

const createdAt = () =>
  integer("created_at", { mode: "timestamp_ms" }).default(nowMs).notNull();

const orgId = () =>
  text("organization_id")
    .notNull()
    .references(() => organization.id, { onDelete: "cascade" });

/** One per Docker host. The token is shown once; only its SHA-256 (hex) is stored. */
export const agents = sqliteTable(
  "agents",
  {
    createdAt: createdAt(),
    id: id(),
    // Hub-owned: bumped every 20 s while the agent is connected.
    lastSeenAt: integer("last_seen_at", { mode: "timestamp_ms" }),
    name: text("name").notNull(),
    organizationId: orgId(),
    tokenHash: text("token_hash").notNull().unique(),
  },
  (t) => [index("agents_org_idx").on(t.organizationId)]
);

export const KEY_SCOPES = ["read", "propose", "deploy"] as const;
export type KeyScope = (typeof KEY_SCOPES)[number];

/**
 * A member's key for the API: it is that member, narrowed by its scope, and goes when they do.
 * Shown once; only its SHA-256 (hex) is stored.
 */
export const apiKeys = sqliteTable(
  "api_keys",
  {
    createdAt: createdAt(),
    expiresAt: integer("expires_at", { mode: "timestamp_ms" }),
    id: id(),
    lastUsedAt: integer("last_used_at", { mode: "timestamp_ms" }),
    memberId: text("member_id")
      .notNull()
      .references(() => member.id, { onDelete: "cascade" }),
    name: text("name").notNull(),
    scope: text("scope", { enum: KEY_SCOPES }).notNull(),
    tokenHash: text("token_hash").notNull().unique(),
  },
  (t) => [index("api_keys_member_idx").on(t.memberId)]
);

export const auditLog = sqliteTable(
  "audit_log",
  {
    action: text("action").notNull(),
    actorId: text("actor_id").references(() => user.id, {
      onDelete: "set null",
    }),
    createdAt: createdAt(),
    id: id(),
    meta: text("meta", { mode: "json" }).$type<JsonObject>(),
    organizationId: orgId(),
    target: text("target"),
  },
  (t) => [index("audit_org_idx").on(t.organizationId, t.createdAt)]
);

/** Where a workspace's alerts go. The secret is sealed (lib/secrets.ts); the hub opens it to send. */
export const channels = sqliteTable(
  "channels",
  {
    config: text("config", { mode: "json" }).$type<JsonObject>().notNull(),
    createdAt: createdAt(),
    id: id(),
    name: text("name").notNull(),
    organizationId: orgId(),
    secret: text("secret"),
    type: text("type").notNull(),
  },
  (t) => [index("channels_org_idx").on(t.organizationId)]
);

/**
 * A member who sees only the stacks in `stack_grants`; without a row here, all of the workspace's.
 * Apart from the grants, so that losing the last one (a deleted host) opens nothing.
 *
 * Keyed by email, lowercase, so an invitation is limited before anyone accepts it.
 */
export const memberLimits = sqliteTable(
  "member_limits",
  {
    email: text("email").notNull(),
    organizationId: orgId(),
  },
  (t) => [primaryKey({ columns: [t.organizationId, t.email] })]
);

export const stackGrants = sqliteTable(
  "stack_grants",
  {
    agentId: text("agent_id")
      .notNull()
      .references(() => agents.id, { onDelete: "cascade" }),
    email: text("email").notNull(),
    organizationId: orgId(),
    stack: text("stack").notNull(),
  },
  (t) => [
    primaryKey({
      columns: [t.organizationId, t.email, t.agentId, t.stack],
    }),
  ]
);

/** What happened on the hosts. Hub-owned: written there, each event once (protocol/schema.sql). */
export const events = sqliteTable(
  "events",
  {
    agentId: text("agent_id").references(() => agents.id, {
      onDelete: "set null",
    }),
    container: text("container"),
    createdAt: integer("created_at", { mode: "timestamp_ms" }).notNull(),
    deploy: text("deploy"),
    id: text("id").primaryKey(),
    kind: text("kind").notNull(),
    organizationId: orgId(),
    stack: text("stack"),
    text: text("text").notNull(),
  },
  (t) => [index("events_org_idx").on(t.organizationId, t.createdAt)]
);

/** A deploy hook's URL makes a stack check for new commits or images. The secret is sealed; the hub opens it. */
export const hooks = sqliteTable(
  "hooks",
  {
    agentId: text("agent_id")
      .notNull()
      .references(() => agents.id, { onDelete: "cascade" }),
    createdAt: createdAt(),
    id: id(),
    // Hub-owned: when a call last got through.
    lastUsedAt: integer("last_used_at", { mode: "timestamp_ms" }),
    mode: text("mode", { enum: ["propose", "auto"] }).notNull(),
    organizationId: orgId(),
    secret: text("secret").notNull(),
    stack: text("stack").notNull(),
  },
  (t) => [index("hooks_stack_idx").on(t.agentId, t.stack)]
);
