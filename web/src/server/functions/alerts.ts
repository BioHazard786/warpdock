import { createServerFn } from "@tanstack/react-start";
import type { z } from "zod";

import { db } from "@/db/index";
import { channelInput } from "@/lib/channel-schema";

import {
  channelId,
  createChannel,
  deleteChannel,
  listChannels,
  listEvents,
  testChannel,
} from "../domain/alerts";
import { internalKey } from "../env";
import { testChannelOnHub } from "../hub-client";
import { actorMiddleware } from "../middleware";

// Typed for callers only; the domain functions parse with zod.
const typed =
  <S extends z.ZodType>(_schema: S) =>
  (input: z.input<S>) =>
    input;

export const listEventsFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listEvents(db, context.actor));

export const listChannelsFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listChannels(db, context.actor));

export const createChannelFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(channelInput))
  .handler(({ context, data }) =>
    createChannel(db, context.actor, data, internalKey())
  );

export const deleteChannelFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(channelId))
  .handler(({ context, data }) => deleteChannel(db, context.actor, data));

export const testChannelFn = createServerFn({ method: "POST" })
  .middleware([actorMiddleware])
  .validator(typed(channelId))
  .handler(({ context, data }) =>
    testChannel(db, context.actor, data, testChannelOnHub)
  );
