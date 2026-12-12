import { betterAuth } from "better-auth";
import { drizzleAdapter } from "better-auth/adapters/drizzle";
import { APIError } from "better-auth/api";
import { admin, organization, twoFactor } from "better-auth/plugins";

import * as authSchema from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { registerLocalAgent } from "@/server/domain/agents";
import { authorizeSignup, SignupDeniedError } from "@/server/domain/signup";

import { ac, roles } from "./access";
import { INVITATION_HEADER, SETUP_TOKEN_HEADER } from "./auth-headers";

export interface AuthConfig {
  baseURL: string;
  db: Db;
  extraPlugins?: Parameters<typeof betterAuth>[0]["plugins"];
  /** When set, the first workspace gets this machine's agent as a host. */
  localAgentToken?: string;
  secret: string;
  /** When set, the very first sign-up must send it as x-setup-token. */
  setupToken?: string;
}

const WEEK_SECONDS = 60 * 60 * 24 * 7;

export const createAuth = (config: AuthConfig) =>
  betterAuth({
    appName: "Warpdock",
    baseURL: config.baseURL,
    database: drizzleAdapter(config.db, {
      provider: "sqlite",
      schema: authSchema,
    }),
    databaseHooks: {
      user: {
        create: {
          // shortcut: two simultaneous first sign-ups could both become admin; add a post-create recheck if instances are ever exposed before setup.
          before: async (incoming, ctx) => {
            const headers = ctx?.headers ?? ctx?.request?.headers;
            try {
              const role = await authorizeSignup(
                config.db,
                {
                  email: incoming.email,
                  invitationId: headers?.get(INVITATION_HEADER),
                  setupToken: headers?.get(SETUP_TOKEN_HEADER),
                },
                { setupToken: config.setupToken }
              );
              return { data: { ...incoming, emailVerified: true, role } };
            } catch (error) {
              if (error instanceof SignupDeniedError) {
                throw new APIError("FORBIDDEN", { message: error.message });
              }
              throw error;
            }
          },
        },
      },
    },
    emailAndPassword: { enabled: true, minPasswordLength: 10 },
    plugins: [
      admin(),
      organization({
        ac,
        // Only the instance admin opens new client workspaces.
        allowUserToCreateOrganization: (u) =>
          (u as { role?: string | null }).role === "admin",
        creatorRole: "owner",
        organizationHooks: {
          afterCreateOrganization: async ({ organization: org, user }) => {
            if (config.localAgentToken) {
              await registerLocalAgent(
                config.db,
                { grants: null, orgId: org.id, role: "owner", userId: user.id },
                config.localAgentToken
              );
            }
          },
        },
        roles,
        // shortcut: no mailer yet; the members page shows the invite link to copy. Add SMTP when asked.
        sendInvitationEmail: async () => {},
      }),
      twoFactor({ issuer: "Warpdock" }),
      ...(config.extraPlugins ?? []),
    ],
    rateLimit: { enabled: true, storage: "database" },
    secret: config.secret,
    session: { expiresIn: WEEK_SECONDS },
    trustedOrigins: [config.baseURL],
  });

export type Auth = ReturnType<typeof createAuth>;
