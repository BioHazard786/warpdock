// Client-safe validation for alert channels. Config is stored in the clear; secret is sealed
// before storage, and only the hub opens it (protocol/PROTOCOL.md §6).
import { z } from "zod";

const httpsUrl = z.url({ error: "Enter a valid URL", protocol: /^https?$/u });
const emailList = z
  .string()
  .trim()
  .refine(
    (s) => s.split(",").every((e) => z.email().safeParse(e.trim()).success),
    "Enter one or more emails separated by commas"
  );

const base = z.object({
  name: z.string().trim().min(1, "Name is required").max(100),
});

export const channelInput = z.discriminatedUnion("type", [
  base.extend({
    config: z.object({}).default({}),
    secret: z.object({
      signingSecret: z.string().max(200).default(""),
      url: httpsUrl,
    }),
    type: z.literal("webhook"),
  }),
  base.extend({
    config: z.object({
      chatId: z.string().trim().min(1, "Chat ID is required").max(64),
    }),
    secret: z.object({
      botToken: z.string().trim().min(1, "Bot token is required").max(200),
    }),
    type: z.literal("telegram"),
  }),
  base.extend({
    config: z.object({}).default({}),
    secret: z.object({ webhookUrl: httpsUrl }),
    type: z.literal("discord"),
  }),
  base.extend({
    config: z.object({}).default({}),
    secret: z.object({ webhookUrl: httpsUrl }),
    type: z.literal("slack"),
  }),
  base.extend({
    config: z.object({
      server: httpsUrl.default("https://ntfy.sh"),
      topic: z
        .string()
        .trim()
        .min(1, "Topic is required")
        .max(64)
        .regex(/^[\w-]+$/u, "Letters, digits, dashes and underscores only"),
    }),
    secret: z.object({ token: z.string().trim().max(200).default("") }),
    type: z.literal("ntfy"),
  }),
  base.extend({
    config: z.object({ to: emailList }),
    secret: z.object({}).default({}),
    type: z.literal("email"),
  }),
]);

export type ChannelInput = z.input<typeof channelInput>;
export type ChannelType = ChannelInput["type"];
