import { useSuspenseQuery } from "@tanstack/react-query";

import { can } from "./access";
import type { Permissions } from "./access";
import { sessionQuery } from "./queries";

/** Permission check for hiding controls; the server enforces the same rule on every call. */
export const useCan = () => {
  const { data } = useSuspenseQuery(sessionQuery);
  return (permissions: Permissions) =>
    Boolean(data?.actor && can(data.actor.role, permissions));
};
