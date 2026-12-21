import { tanstackStartCookies } from "better-auth/tanstack-start";

import { db } from "@/db/index";
import {
  appBaseUrl,
  authSecret,
  localAgentToken,
  oidc,
  setupToken,
} from "@/server/env";

import { createAuth } from "./auth-factory";

export const auth = createAuth({
  baseURL: appBaseUrl(),
  db,
  // tanstackStartCookies must stay last in the plugin list.
  extraPlugins: [tanstackStartCookies()],
  localAgentToken: localAgentToken(),
  oidc: oidc(),
  secret: authSecret(),
  setupToken: setupToken(),
});
