import { createHash } from "node:crypto";

import { describe, expect, it } from "vitest";

import { agents } from "@/db/schema";
import { createTestDb } from "@/test/db";

import { createAuth } from "./auth-factory";
import { INVITATION_HEADER, SETUP_TOKEN_HEADER } from "./auth-headers";

const setup = (setupToken?: string, localAgentToken?: string) => {
  const db = createTestDb();
  const auth = createAuth({
    baseURL: "http://localhost:3000",
    db,
    localAgentToken,
    secret: "test-secret-at-least-32-characters-long",
    setupToken,
  });
  const signUp = async (
    email: string,
    headers: Record<string, string> = {}
  ) => {
    const { headers: res, response } = await auth.api.signUpEmail({
      body: { email, name: email, password: "correct-horse-battery" },
      headers: new Headers(headers),
      returnHeaders: true,
    });
    const cookie = (res.get("set-cookie") ?? "").split(";")[0];
    return { session: new Headers({ cookie }), user: response.user };
  };
  return { auth, db, signUp };
};

describe("the agent next to the panel", () => {
  it("becomes a host of the first workspace only, and stays removed", async () => {
    const token = `wda_${"a".repeat(43)}`;
    const { auth, db, signUp } = setup(undefined, token);
    const { session } = await signUp("owner@x.com");
    const create = (slug: string) =>
      auth.api.createOrganization({
        body: { name: slug, slug },
        headers: session,
      });
    const first = await create("acme");
    const rows = await db.select().from(agents);
    expect(rows.map((r) => [r.name, r.organizationId, r.tokenHash])).toEqual([
      [
        "This server",
        first?.id,
        createHash("sha256").update(token).digest("hex"),
      ],
    ]);
    await db.delete(agents);
    await create("client");
    await expect(db.select().from(agents)).resolves.toEqual([]);
  });

  it("is not registered without a token", async () => {
    const { auth, db, signUp } = setup();
    const { session } = await signUp("owner@x.com");
    await auth.api.createOrganization({
      body: { name: "Acme", slug: "acme" },
      headers: session,
    });
    await expect(db.select().from(agents)).resolves.toEqual([]);
  });
});

describe("sign-up gating through Better Auth", () => {
  it("lets the first user claim the instance with the setup token and makes them admin", async () => {
    const { signUp } = setup("tok");
    await expect(signUp("first@x.com")).rejects.toThrow();
    const res = await signUp("first@x.com", { [SETUP_TOKEN_HEADER]: "tok" });
    expect((res.user as { role?: string }).role).toBe("admin");
  });

  it("blocks later uninvited sign-ups", async () => {
    const { signUp } = setup();
    await signUp("first@x.com");
    await expect(signUp("second@x.com")).rejects.toThrow(/invitation/i);
  });

  it("admits an invited user", async () => {
    const { auth, signUp } = setup();
    const owner = await signUp("owner@x.com");
    const headers = owner.session;
    const org = await auth.api.createOrganization({
      body: { name: "Acme", slug: "acme" },
      headers,
    });
    const inv = await auth.api.createInvitation({
      body: { email: "client@x.com", organizationId: org?.id, role: "client" },
      headers,
    });
    const res = await signUp("client@x.com", { [INVITATION_HEADER]: inv.id });
    expect((res.user as { role?: string }).role).toBe("user");
  });

  it("shows a client nobody else in the workspace", async () => {
    const { auth, signUp } = setup();
    const owner = await signUp("owner@x.com");
    const org = await auth.api.createOrganization({
      body: { name: "Acme", slug: "acme" },
      headers: owner.session,
    });
    const organizationId = org?.id ?? "";
    const join = async (email: string, role: "client" | "editor") => {
      const inv = await auth.api.createInvitation({
        body: { email, organizationId, role },
        headers: owner.session,
      });
      const { session } = await signUp(email, { [INVITATION_HEADER]: inv.id });
      await auth.api.acceptInvitation({
        body: { invitationId: inv.id },
        headers: session,
      });
      return session;
    };
    const client = await join("client@x.com", "client");
    const editor = await join("editor@x.com", "editor");

    for (const query of [
      {},
      { organizationId },
      { organizationSlug: "acme" },
      // The slug wins over the ID on some endpoints; neither may get around the check.
      { organizationId: "nowhere", organizationSlug: "acme" },
    ]) {
      await expect(
        auth.api.getFullOrganization({ headers: client, query })
      ).rejects.toThrow(/permission/u);
      await expect(
        auth.api.listMembers({ headers: client, query })
      ).rejects.toThrow(/permission/u);
    }
    await expect(
      auth.api.listInvitations({ headers: client, query: { organizationId } })
    ).rejects.toThrow(/permission/u);
    await expect(
      auth.api.getFullOrganization({
        headers: editor,
        query: { organizationId },
      })
    ).resolves.toMatchObject({ name: "Acme" });
  });

  it("only lets the instance admin create organizations", async () => {
    const { auth, signUp } = setup();
    const owner = await signUp("owner@x.com");
    const ownerHeaders = owner.session;
    const org = await auth.api.createOrganization({
      body: { name: "Acme", slug: "acme" },
      headers: ownerHeaders,
    });
    const inv = await auth.api.createInvitation({
      body: { email: "ed@x.com", organizationId: org?.id, role: "editor" },
      headers: ownerHeaders,
    });
    const ed = await signUp("ed@x.com", { [INVITATION_HEADER]: inv.id });
    await expect(
      auth.api.createOrganization({
        body: { name: "Mine", slug: "mine" },
        headers: ed.session,
      })
    ).rejects.toThrow();
  });
});
