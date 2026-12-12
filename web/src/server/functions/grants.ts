import { createServerFn } from "@tanstack/react-start";
import type { z } from "zod";

import { db } from "@/db/index";

import { listLimits, setLimit } from "../domain/grants";
import type { limitInput } from "../domain/grants";
import { actorMiddleware } from "../middleware";

export const listLimitsFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listLimits(db, context.actor));

export const setLimitFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator((input: z.input<typeof limitInput>) => input)
  .handler(({ context, data }) => setLimit(db, context.actor, data));
