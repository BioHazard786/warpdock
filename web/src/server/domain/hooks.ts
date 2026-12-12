// Deploy hooks: a URL a CI or Git host calls to make a stack check for new commits or images.
// The hub answers it (engine/internal/hub); here we only create, list and delete them.
import { and, asc, eq } from "drizzle-orm";
import { z } from "zod";

import type { Db } from "@/db/client";
import { hooks } from "@/db/schema";
import { sealSecret } from "@/lib/secrets";

import { NotFoundError, requirePermission } from "./actor";
import type { Actor } from "./actor";
import { ownedStack } from "./agents";
import { recordAudit } from "./audit";
import { target } from "./stacks";

const SECRET_BYTES = 32;

export const hookInput = target.extend({ mode: z.enum(["propose", "auto"]) });
export const hookIdInput = target.extend({ id: z.string().min(1) });

export interface Hook {
  createdAt: Date;
  id: string;
  lastUsedAt: Date | null;
  mode: "propose" | "auto";
  url: string;
}

const hookUrl = (baseUrl: string, id: string) => `${baseUrl}/hooks/${id}`;

/** The secret is in the answer and nowhere else: the database keeps it sealed for the hub. */
export const createHook = async (
  db: Db,
  actor: Actor,
  input: unknown,
  keyText: string,
  baseUrl: string
) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, mode, stack } = hookInput.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  const secret = Buffer.from(
    crypto.getRandomValues(new Uint8Array(SECRET_BYTES))
  ).toString("base64url");
  const [row] = await db
    .insert(hooks)
    .values({
      agentId,
      mode,
      organizationId: actor.orgId,
      secret: await sealSecret(keyText, secret),
      stack,
    })
    .returning({ id: hooks.id });
  await recordAudit(db, actor, "stack.hook-create", `${host.name}/${stack}`, {
    hook: row.id,
    mode,
  });
  return { id: row.id, secret, url: hookUrl(baseUrl, row.id) };
};

export const listHooks = async (
  db: Db,
  actor: Actor,
  input: unknown,
  baseUrl: string
): Promise<Hook[]> => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, stack } = target.parse(input);
  await ownedStack(db, actor, agentId, stack);
  const rows = await db
    .select({
      createdAt: hooks.createdAt,
      id: hooks.id,
      lastUsedAt: hooks.lastUsedAt,
      mode: hooks.mode,
    })
    .from(hooks)
    .where(
      and(
        eq(hooks.agentId, agentId),
        eq(hooks.stack, stack),
        eq(hooks.organizationId, actor.orgId)
      )
    )
    .orderBy(asc(hooks.createdAt));
  return rows.map((r) => ({ ...r, url: hookUrl(baseUrl, r.id) }));
};

export const deleteHook = async (db: Db, actor: Actor, input: unknown) => {
  requirePermission(actor, { stack: ["deploy"] });
  const { agentId, id, stack } = hookIdInput.parse(input);
  const host = await ownedStack(db, actor, agentId, stack);
  const deleted = await db
    .delete(hooks)
    .where(
      and(
        eq(hooks.id, id),
        eq(hooks.agentId, agentId),
        eq(hooks.stack, stack),
        eq(hooks.organizationId, actor.orgId)
      )
    )
    .returning({ id: hooks.id });
  if (deleted.length === 0) {
    throw new NotFoundError("Hook not found.");
  }
  await recordAudit(db, actor, "stack.hook-delete", `${host.name}/${stack}`, {
    hook: id,
  });
};
