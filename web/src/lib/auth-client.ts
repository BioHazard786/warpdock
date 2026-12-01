import {
  adminClient,
  organizationClient,
  twoFactorClient,
} from "better-auth/client/plugins";
import { createAuthClient } from "better-auth/react";

import { ac, roles } from "./access";

export const authClient = createAuthClient({
  plugins: [
    adminClient(),
    organizationClient({ ac, roles }),
    twoFactorClient({
      onTwoFactorRedirect: () => {
        window.location.href = "/login?step=2fa";
      },
    }),
  ],
});
