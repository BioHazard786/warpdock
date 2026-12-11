import { createServerFn } from "@tanstack/react-start";
import type { z } from "zod";

import { db } from "@/db/index";

import {
  actionInput,
  containerAction,
  containerInput,
  deployInput,
  deployStatus,
  planInput,
  streamInput,
  deployStack,
  listStacks,
  planStack,
  stackAction,
  stackFiles,
  stackHistory,
  stackUpdates,
  pullInput,
  pullUpdates,
  policyInput,
  setUpdatePolicy,
  streamTicket,
  target,
} from "../domain/stacks";
import { hub } from "../hub-client";
import { actorMiddleware } from "../middleware";

// Typed for callers only; the domain functions parse with zod.
const typed =
  <S extends z.ZodType>(_schema: S) =>
  (input: z.input<S>) =>
    input;

export const listStacksFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listStacks(db, hub, context.actor));

export const stackFilesFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) => stackFiles(db, hub, context.actor, data));

export const deployStatusFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) => deployStatus(db, hub, context.actor, data));

export const stackHistoryFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) => stackHistory(db, hub, context.actor, data));

export const stackUpdatesFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) => stackUpdates(db, hub, context.actor, data));

export const checkUpdatesFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) =>
    stackUpdates(db, hub, context.actor, data, true)
  );

export const pullUpdatesFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(pullInput))
  .handler(({ context, data }) => pullUpdates(db, hub, context.actor, data));

export const setUpdatePolicyFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(policyInput))
  .handler(({ context, data }) =>
    setUpdatePolicy(db, hub, context.actor, data)
  );

export const planStackFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(planInput))
  .handler(({ context, data }) => planStack(db, hub, context.actor, data));

export const deployStackFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(deployInput))
  .handler(({ context, data }) => deployStack(db, hub, context.actor, data));

export const stackActionFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(actionInput))
  .handler(({ context, data }) => stackAction(db, hub, context.actor, data));

export const containerActionFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(containerInput))
  .handler(({ context, data }) =>
    containerAction(db, hub, context.actor, data)
  );

export const streamTicketFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(streamInput))
  .handler(({ context, data }) => streamTicket(db, hub, context.actor, data));
