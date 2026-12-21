// Server-only configuration. Throws early with a clear message when something is missing.
const required = (name: string): string => {
  const value = process.env[name];
  if (!value) {
    throw new Error(`${name} is not set`);
  }
  return value;
};

export const internalKey = () => required("WARPDOCK_INTERNAL_KEY");
/** Optional: guards the first sign-up on /setup. */
/** The release this panel was built from ("dev" outside the images); the CLI compares it with its own. */
export const panelVersion = () => process.env.WARPDOCK_BUILD_VERSION || "dev";

export const setupToken = () => process.env.WARPDOCK_SETUP_TOKEN;
const AGENT_TOKEN = /^wda_[\w-]{43,}$/u;

/** Optional: the token of the agent that runs next to the panel. Weak ones are refused: it controls this server. */
export const localAgentToken = () => {
  const token = process.env.WARPDOCK_AGENT_TOKEN;
  if (token && !AGENT_TOKEN.test(token)) {
    throw new Error(
      "WARPDOCK_AGENT_TOKEN must be wda_ and at least 43 random characters (.env.example shows how to make one)"
    );
  }
  return token || undefined;
};
export const authSecret = () => required("WARPDOCK_AUTH_SECRET");
/** Optional: one OIDC provider for sign-in. An issuer needs its client ID and secret. */
export const oidc = () => {
  const issuer = process.env.WARPDOCK_OIDC_ISSUER;
  if (!issuer) {
    return;
  }
  return {
    clientId: required("WARPDOCK_OIDC_CLIENT_ID"),
    clientSecret: required("WARPDOCK_OIDC_CLIENT_SECRET"),
    issuer: issuer.replace(/\/$/u, ""),
    name: process.env.WARPDOCK_OIDC_NAME || "SSO",
  };
};
/** Where the hub's /internal API listens; never exposed by the reverse proxy. */
export const hubUrl = () =>
  (
    process.env.WARPDOCK_HUB_INTERNAL_URL ||
    `http://127.0.0.1:${process.env.WARPDOCK_HUB_PORT || 8080}`
  ).replace(/\/$/u, "");
/** Public origin of the dashboard; the hub checks stream Origins against the same value. */
export const appBaseUrl = () =>
  required("WARPDOCK_PUBLIC_URL").replace(/\/$/u, "");
