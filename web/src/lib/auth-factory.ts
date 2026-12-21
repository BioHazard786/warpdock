import { betterAuth } from "better-auth";
import { drizzleAdapter } from "better-auth/adapters/drizzle";
import {
  APIError,
  createAuthMiddleware,
  getSessionFromCtx,
} from "better-auth/api";
import {
  admin,
  genericOAuth,
  organization,
  twoFactor,
} from "better-auth/plugins";

import * as authSchema from "@/db/auth-schema";
import type { Db } from "@/db/client";
import { registerLocalAgent } from "@/server/domain/agents";
import { seesMembers } from "@/server/domain/membership";
import {
  authorizeProviderSignup,
  authorizeSignup,
  SignupDeniedError,
} from "@/server/domain/signup";

import { ac, roles } from "./access";
import {
  INVITATION_HEADER,
  OIDC_PROVIDER,
  SETUP_TOKEN_HEADER,
} from "./auth-headers";

export interface AuthConfig {
  baseURL: string;
  db: Db;
  extraPlugins?: Parameters<typeof betterAuth>[0]["plugins"];
  /** When set, the first workspace gets this machine's agent as a host. */
  localAgentToken?: string;
  /** When set, invited people can also sign in through this provider. */
  oidc?: {
    clientId: string;
    clientSecret: string;
    issuer: string;
    name: string;
  };
  secret: string;
  /** When set, the very first sign-up must send it as x-setup-token. */
  setupToken?: string;
}

const WEEK_SECONDS = 60 * 60 * 24 * 7;

// Better Auth's own endpoints that name members and invitees.
const MEMBER_LISTS = new Set([
  "/organization/get-full-organization",
  "/organization/list-members",
  "/organization/list-invitations",
]);

export const createAuth = (config: AuthConfig) =>
  betterAuth({
    // The ID token is only needed to sign in, but it is stored.
    account: { encryptOAuthTokens: true },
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
            // The two paths where the provider, not the person, names the email.
            const viaProvider =
              ctx?.path === "/callback/:id" || ctx?.path === "/sign-in/social";
            try {
              const role = viaProvider
                ? await authorizeProviderSignup(config.db, incoming)
                : await authorizeSignup(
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
                throw new APIError("FORBIDDEN", {
                  code: "SIGNUP_DENIED",
                  message: error.message,
                });
              }
              throw error;
            }
          },
        },
      },
    },
    emailAndPassword: { enabled: true, minPasswordLength: 10 },
    hooks: {
      before: createAuthMiddleware(async (ctx) => {
        if (!MEMBER_LISTS.has(ctx.path)) {
          return;
        }
        // Signed out: the endpoint itself refuses.
        const session = await getSessionFromCtx(ctx);
        if (!session) {
          return;
        }
        const { organizationId, organizationSlug } = ctx.query ?? {};
        const allowed = await seesMembers(config.db, session.user.id, {
          id:
            organizationId ||
            (organizationSlug
              ? null
              : (session.session as { activeOrganizationId?: string })
                  .activeOrganizationId),
          slug: organizationSlug,
        });
        if (!allowed) {
          throw new APIError("FORBIDDEN", {
            message: "You do not have permission to do that.",
          });
        }
      }),
    },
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
      // Not in trustedProviders: an existing account is joined only on a verified email.
      genericOAuth({
        config: config.oidc
          ? [
              {
                clientId: config.oidc.clientId,
                clientSecret: config.oidc.clientSecret,
                discoveryUrl: `${config.oidc.issuer}/.well-known/openid-configuration`,
                name: config.oidc.name,
                providerId: OIDC_PROVIDER,
                requireIdTokenVerification: true,
                scopes: ["openid", "email", "profile"],
              },
            ]
          : [],
      }),
      ...(config.extraPlugins ?? []),
    ],
    // A failed provider sign-in that carries no page of its own lands on /login.
    onAPIError: { errorURL: `${config.baseURL}/login` },
    rateLimit: { enabled: true, storage: "database" },
    secret: config.secret,
    session: { expiresIn: WEEK_SECONDS },
    trustedOrigins: [config.baseURL],
  });

export type Auth = ReturnType<typeof createAuth>;
