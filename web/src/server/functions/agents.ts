import { createServerFn } from "@tanstack/react-start";
import { z } from "zod";

import { db } from "@/db/index";

import {
  createAgent,
  deleteAgent,
  hostStats,
  listAgents,
} from "../domain/agents";
import { hub } from "../hub-client";
import { actorMiddleware } from "../middleware";

export const listAgentsFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listAgents(db, context.actor));

export const hostStatsFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(z.object({ id: z.string().min(1) }))
  .handler(({ context, data }) => hostStats(db, hub, context.actor, data.id));

export const createAgentFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator((input: { name: string }) => input)
  .handler(({ context, data }) => createAgent(db, context.actor, data));

export const deleteAgentFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(z.object({ id: z.string().min(1) }))
  .handler(({ context, data }) => deleteAgent(db, context.actor, data.id));
