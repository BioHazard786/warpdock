import { createServerFn } from "@tanstack/react-start";
import type { z } from "zod";

import { db } from "@/db/index";

import {
  createHook,
  deleteHook,
  hookIdInput,
  hookInput,
  listHooks,
} from "../domain/hooks";
import { target } from "../domain/stacks";
import { appBaseUrl, internalKey } from "../env";
import { actorMiddleware } from "../middleware";

// Typed for callers only; the domain functions parse with zod.
const typed =
  <S extends z.ZodType>(_schema: S) =>
  (input: z.input<S>) =>
    input;

export const listHooksFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .validator(typed(target))
  .handler(({ context, data }) =>
    listHooks(db, context.actor, data, appBaseUrl())
  );

export const createHookFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(hookInput))
  .handler(({ context, data }) =>
    createHook(db, context.actor, data, internalKey(), appBaseUrl())
  );

export const deleteHookFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(hookIdInput))
  .handler(({ context, data }) => deleteHook(db, context.actor, data));
