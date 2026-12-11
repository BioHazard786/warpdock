import { eq } from "drizzle-orm";
import { describe, expect, it } from "vitest";

import { channels, events } from "@/db/schema";
import { openSecret } from "@/lib/secrets";
import { createTestDb } from "@/test/db";
import { makeActor } from "@/test/factories";

import { ForbiddenError, NotFoundError } from "./actor";
import { createAgent } from "./agents";
import {
  createChannel,
  deleteChannel,
  listChannels,
  listEvents,
  testChannel,
} from "./alerts";

const KEY = "internal-key-for-tests-internal-key";
const telegram = {
  config: { chatId: "42" },
  name: "ops",
  secret: { botToken: "123:abc" },
  type: "telegram",
};

describe("alerts", () => {
  it("seals channel secrets for the hub and never hands them back", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const id = await createChannel(db, owner, telegram, KEY);
    const [row] = await db.select().from(channels).where(eq(channels.id, id));
    await expect(openSecret(KEY, row?.secret ?? "")).resolves.toBe(
      JSON.stringify(telegram.secret)
    );
    const listed = await listChannels(db, owner);
    expect(listed).toHaveLength(1);
    expect(JSON.stringify(listed)).not.toContain("123:abc");
  });

  it("keeps channels to owners and admins, and to their workspace", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const editor = await makeActor(db, "editor", owner.orgId);
    const stranger = await makeActor(db);
    const id = await createChannel(db, owner, telegram, KEY);
    await expect(createChannel(db, editor, telegram, KEY)).rejects.toThrow(
      ForbiddenError
    );
    await expect(listChannels(db, editor)).rejects.toThrow(ForbiddenError);
    const sent: string[] = [];
    const send = async (c: string) => {
      sent.push(c);
    };
    await expect(testChannel(db, stranger, { id }, send)).rejects.toThrow(
      NotFoundError
    );
    await expect(deleteChannel(db, stranger, { id })).rejects.toThrow(
      NotFoundError
    );
    await testChannel(db, owner, { id }, send);
    expect(sent).toStrictEqual([id]);
    await deleteChannel(db, owner, { id });
    await expect(listChannels(db, owner)).resolves.toStrictEqual([]);
    await expect(
      createChannel(db, owner, { ...telegram, config: { chatId: "" } }, KEY)
    ).rejects.toThrow("Chat ID");
  });

  it("lists a workspace's events, newest first, to those who read logs", async () => {
    const db = createTestDb();
    const owner = await makeActor(db);
    const viewer = await makeActor(db, "viewer", owner.orgId);
    const client = await makeActor(db, "client", owner.orgId);
    const stranger = await makeActor(db);
    const { id: agentId } = await createAgent(db, owner, { name: "box" });
    const at = (ms: number) => new Date(1_700_000_000_000 + ms);
    await db.insert(events).values([
      {
        agentId,
        createdAt: at(1),
        id: "a/1",
        kind: "deploy.rolled-back",
        organizationId: owner.orgId,
        stack: "web",
        text: "old",
      },
      {
        agentId,
        createdAt: at(2),
        id: "a/2",
        kind: "host.offline",
        organizationId: owner.orgId,
        text: "new",
      },
      {
        createdAt: at(3),
        id: "b/1",
        kind: "host.offline",
        organizationId: stranger.orgId,
        text: "theirs",
      },
    ]);
    const rows = await listEvents(db, viewer);
    expect(rows.map((r) => [r.text, r.host])).toStrictEqual([
      ["new", "box"],
      ["old", "box"],
    ]);
    await expect(listEvents(db, client)).rejects.toThrow(ForbiddenError);
  });
});
