import { createServerFn } from "@tanstack/react-start";
import type { z } from "zod";

import { db } from "@/db/index";

import { createKey, listKeys, revokeKey } from "../domain/api-keys";
import type { keyInput } from "../domain/api-keys";
import { actorMiddleware } from "../middleware";

export const listKeysFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listKeys(db, context.actor));

export const createKeyFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator((input: z.input<typeof keyInput>) => input)
  .handler(({ context, data }) => createKey(db, context.actor, data));

export const revokeKeyFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator((input: { id: string }) => input)
  .handler(({ context, data }) => revokeKey(db, context.actor, data));
