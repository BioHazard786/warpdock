import { generateKeyPairSync, sign } from "node:crypto";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";

import { eq } from "drizzle-orm";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import { account, invitation, user } from "@/db/auth-schema";
import { createTestDb } from "@/test/db";

import { createAuth } from "./auth-factory";
import { INVITATION_HEADER, OIDC_PROVIDER } from "./auth-headers";

const BASE = "http://localhost:3000";
const { privateKey, publicKey } = generateKeyPairSync("rsa", {
  modulusLength: 2048,
});

const encode = (value: object) =>
  Buffer.from(JSON.stringify(value)).toString("base64url");

const jwt = (claims: object) => {
  const body = `${encode({ alg: "RS256", kid: "k1" })}.${encode(claims)}`;
  return `${body}.${sign("sha256", Buffer.from(body), privateKey).toString("base64url")}`;
};

// What the fake provider says about whoever signs in next.
let claims: Record<string, unknown> = {};
let issuer = "";

const provider = createServer((req, res) => {
  const reply = (body: object) => {
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  };
  if (req.url === "/.well-known/openid-configuration") {
    reply({
      authorization_endpoint: `${issuer}/auth`,
      id_token_signing_alg_values_supported: ["RS256"],
      issuer,
      jwks_uri: `${issuer}/keys`,
      token_endpoint: `${issuer}/token`,
    });
  } else if (req.url === "/keys") {
    reply({
      keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k1" }],
    });
  } else {
    const now = Math.floor(Date.now() / 1000);
    reply({
      access_token: "at",
      id_token: jwt({
        aud: "warpdock",
        exp: now + 300,
        iat: now,
        iss: issuer,
        ...claims,
      }),
      token_type: "Bearer",
    });
  }
});

beforeAll(async () => {
  await new Promise<void>((resolve) => {
    provider.listen(0, "127.0.0.1", resolve);
  });
  issuer = `http://127.0.0.1:${(provider.address() as AddressInfo).port}`;
});

afterAll(() => {
  provider.close();
});

const setup = async () => {
  const db = createTestDb();
  const auth = createAuth({
    baseURL: BASE,
    db,
    oidc: { clientId: "warpdock", clientSecret: "s", issuer, name: "Test" },
    secret: "test-secret-at-least-32-characters-long",
  });
  const signUp = async (
    email: string,
    headers: Record<string, string> = {}
  ) => {
    const res = await auth.api.signUpEmail({
      body: { email, name: email, password: "correct-horse-battery" },
      headers: new Headers(headers),
      returnHeaders: true,
    });
    const cookie = (res.headers.get("set-cookie") ?? "").split(";")[0];
    return new Headers({ cookie });
  };
  const owner = await signUp("owner@x.com");
  const org = await auth.api.createOrganization({
    body: { name: "Acme", slug: "acme" },
    headers: owner,
  });
  const invite = (email: string) =>
    auth.api.createInvitation({
      body: { email, organizationId: org?.id, role: "editor" },
      headers: owner,
    });

  /** Signs in through the fake provider; returns where the browser ends up and its session cookie. */
  const viaProvider = async (profile: {
    email: string;
    email_verified: boolean;
  }) => {
    const start = await auth.api.signInSocial({
      body: {
        callbackURL: "/",
        errorCallbackURL: "/login",
        provider: OIDC_PROVIDER,
      },
      returnHeaders: true,
    });
    const to = new URL(start.response.url ?? "");
    claims = {
      ...profile,
      name: "Pat",
      nonce: to.searchParams.get("nonce"),
      sub: profile.email,
    };
    const callback = new URL(to.searchParams.get("redirect_uri") ?? "");
    callback.searchParams.set("code", "c");
    callback.searchParams.set("state", to.searchParams.get("state") ?? "");
    const res = await auth.handler(
      new Request(callback, {
        headers: {
          cookie: start.headers
            .getSetCookie()
            .map((c) => c.split(";")[0])
            .join("; "),
        },
      })
    );
    const session = res.headers
      .getSetCookie()
      .find((c) => c.includes("session_token="));
    return {
      location: res.headers.get("location") ?? "",
      redirectURI: to.searchParams.get("redirect_uri"),
      session,
    };
  };
  const userNamed = async (email: string) => {
    const [row] = await db.select().from(user).where(eq(user.email, email));
    return row;
  };
  return { auth, db, invite, signUp, userNamed, viaProvider };
};

describe("sign-in through an OIDC provider", () => {
  it("makes an account for an invited, verified address", async () => {
    const { invite, userNamed, viaProvider } = await setup();
    await invite("pat@x.com");
    const res = await viaProvider({
      email: "Pat@X.com",
      email_verified: true,
    });
    expect(res.redirectURI).toBe(`${BASE}/api/auth/callback/oidc`);
    expect(res.location).toBe("/");
    expect(res.session).toBeDefined();
    await expect(userNamed("pat@x.com")).resolves.toMatchObject({
      emailVerified: true,
      role: "user",
    });
  });

  it.each([
    ["no invitation", { email_verified: true, invited: false }],
    ["an unverified address", { email_verified: false, invited: true }],
  ])("makes none with %s", async (_, { email_verified, invited }) => {
    const { invite, userNamed, viaProvider } = await setup();
    if (invited) {
      await invite("pat@x.com");
    }
    const res = await viaProvider({ email: "pat@x.com", email_verified });
    expect(res.location).toMatch(/^\/login\?error=SIGNUP_DENIED/u);
    expect(res.session).toBeUndefined();
    await expect(userNamed("pat@x.com")).resolves.toBeUndefined();
  });

  it("makes none with an expired invitation", async () => {
    const { db, invite, userNamed, viaProvider } = await setup();
    await invite("pat@x.com");
    await db.update(invitation).set({ expiresAt: new Date(0) });
    const res = await viaProvider({
      email: "pat@x.com",
      email_verified: true,
    });
    expect(res.session).toBeUndefined();
    await expect(userNamed("pat@x.com")).resolves.toBeUndefined();
  });

  it("joins an existing account only when the address is verified", async () => {
    const { db, invite, signUp, userNamed, viaProvider } = await setup();
    const inv = await invite("pat@x.com");
    await signUp("pat@x.com", { [INVITATION_HEADER]: inv.id });
    const before = await userNamed("pat@x.com");
    const accounts = () =>
      db.select().from(account).where(eq(account.userId, before.id));

    const refused = await viaProvider({
      email: "pat@x.com",
      email_verified: false,
    });
    expect(refused.location).toMatch(/^\/login\?error=account_not_linked/u);
    expect(refused.session).toBeUndefined();
    await expect(accounts()).resolves.toHaveLength(1);

    const joined = await viaProvider({
      email: "pat@x.com",
      email_verified: true,
    });
    expect(joined.session).toBeDefined();
    await expect(accounts()).resolves.toHaveLength(2);
    await expect(userNamed("pat@x.com")).resolves.toEqual(before);
  });

  it("is off unless configured", async () => {
    const auth = createAuth({
      baseURL: BASE,
      db: createTestDb(),
      secret: "test-secret-at-least-32-characters-long",
    });
    await expect(
      auth.api.signInSocial({ body: { provider: OIDC_PROVIDER } })
    ).rejects.toThrow();
  });
});
