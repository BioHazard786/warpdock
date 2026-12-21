// The REST API (protocol/PROTOCOL.md): Bearer keys only, never cookies. Every route names the least
// scope it takes and calls the same domain function the panel does, so roles and grants hold here too.
import { z, ZodError } from "zod";

import type { Db } from "@/db/client";
import { KEY_SCOPES } from "@/db/schema";
import type { KeyScope } from "@/db/schema";
import { methodMissing } from "@/lib/agent-version";
import { ForbiddenError, NotFoundError } from "@/server/domain/actor";
import type { Actor } from "@/server/domain/actor";
import { keyActor } from "@/server/domain/api-keys";
import {
  backupStatus,
  createProposal,
  deployStack,
  listProposals,
  listStacks,
  logTail,
  planStack,
  proposalDetail,
  stackAction,
  stackFiles,
  stackHistory,
} from "@/server/domain/stacks";
import { panelVersion } from "@/server/env";
import { HubError } from "@/server/hub-client";
import type { Hub } from "@/server/hub-client";

type Run = (
  db: Db,
  hub: Hub,
  actor: Actor,
  input: Record<string, unknown>
) => Promise<unknown>;

/** No key takes a stack down: its containers and networks would go. */
const actionBody = z.object({ op: z.enum(["start", "stop", "restart"]) });

const STACK = "stacks/:agentId/:stack";

const ROUTES: [method: string, path: string, scope: KeyScope, run: Run][] = [
  [
    "GET",
    "stacks",
    "read",
    async (db, hub, actor) => ({ hosts: await listStacks(db, hub, actor) }),
  ],
  [
    "GET",
    `${STACK}/history`,
    "read",
    async (db, hub, actor, input) => ({
      deploys: await stackHistory(db, hub, actor, input),
    }),
  ],
  [
    "GET",
    `${STACK}/proposals`,
    "read",
    async (db, hub, actor, input) => ({
      proposals: await listProposals(db, hub, actor, input),
    }),
  ],
  ["GET", `${STACK}/backups`, "read", backupStatus],
  ["GET", `${STACK}/logs`, "read", logTail],
  [
    "GET",
    `${STACK}/files`,
    "propose",
    async (db, hub, actor, input) => ({
      files: await stackFiles(db, hub, actor, input),
    }),
  ],
  ["GET", `${STACK}/proposals/:id`, "propose", proposalDetail],
  ["POST", `${STACK}/plan`, "propose", planStack],
  ["POST", `${STACK}/proposals`, "propose", createProposal],
  ["POST", `${STACK}/deploy`, "deploy", deployStack],
  [
    "POST",
    `${STACK}/action`,
    "deploy",
    async (db, hub, actor, input) => {
      const { op } = actionBody.parse(input);
      try {
        await stackAction(db, hub, actor, { ...input, op });
      } catch (error) {
        // Docker's and Compose's words can quote the stack's secrets.
        if (error instanceof HubError && error.status === 502) {
          throw new HubError(
            "The action failed; the panel's audit log says why.",
            502
          );
        }
        throw error;
      }
      return {};
    },
  ],
];

/** The path's `:names`, or null if it is not this route. */
const matchPath = (pattern: string, path: string[]) => {
  const parts = pattern.split("/");
  if (parts.length !== path.length) {
    return null;
  }
  const params: Record<string, string> = {};
  for (const [i, part] of parts.entries()) {
    if (part.startsWith(":")) {
      params[part.slice(1)] = path[i];
    } else if (part !== path[i]) {
      return null;
    }
  }
  return params;
};

const reply = (status: number, body: unknown) =>
  Response.json(body, {
    headers: {
      "Cache-Control": "no-store",
      "X-Warpdock-Version": panelVersion(),
    },
    status,
  });

const failure = (error: unknown) => {
  if (error instanceof ForbiddenError) {
    return reply(403, { error: error.message });
  }
  if (error instanceof NotFoundError) {
    return reply(404, { error: error.message });
  }
  if (error instanceof ZodError) {
    return reply(400, {
      error: error.issues
        .map((i) => `${i.path.join(".") || "body"}: ${i.message}`)
        .join("; "),
    });
  }
  if (error instanceof SyntaxError) {
    return reply(400, { error: "The body is not JSON." });
  }
  if (error instanceof URIError) {
    return reply(400, { error: "The path is not valid URL encoding." });
  }
  if (error instanceof HubError) {
    return methodMissing(error)
      ? reply(501, {
          error: "This host's agent is older than API keys. Update it.",
        })
      : reply(error.status, { error: error.message });
  }
  throw error;
};

export const handleApi = async (db: Db, hub: Hub, request: Request) => {
  const token = /^Bearer (?<token>wdk_[\w-]+)$/u.exec(
    request.headers.get("authorization") ?? ""
  )?.groups?.token;
  const who = token ? await keyActor(db, token) : null;
  if (!who) {
    return reply(401, { error: "Send a valid API key as a Bearer token." });
  }
  const url = new URL(request.url);
  try {
    const path = url.pathname
      .replace(/^\/api\/v1\//u, "")
      .split("/")
      .map(decodeURIComponent);
    const route = ROUTES.find(
      ([method, pattern]) =>
        method === request.method && matchPath(pattern, path)
    );
    if (!route) {
      return reply(404, { error: "No such endpoint." });
    }
    const [method, pattern, scope, run] = route;
    if (KEY_SCOPES.indexOf(who.scope) < KEY_SCOPES.indexOf(scope)) {
      return reply(403, { error: `This needs a key with scope ${scope}.` });
    }
    const given =
      method === "POST"
        ? z.record(z.string(), z.unknown()).parse(await request.json())
        : Object.fromEntries(url.searchParams);
    // The path last: a body cannot point the call somewhere else.
    const input = { ...given, ...matchPath(pattern, path) };
    return reply(200, await run(db, hub, who.actor, input));
  } catch (error) {
    return failure(error);
  }
};
