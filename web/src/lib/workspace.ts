import type { QueryClient } from "@tanstack/react-query";

/**
 * Shows the newly active workspace. Not queryClient.clear(): that leaves mounted components
 * subscribed to queries no longer in the cache, so the screen kept the old workspace.
 */
export const reloadWorkspace = async (
  queryClient: QueryClient,
  goHome: () => Promise<unknown>
) => {
  // First, so a page about an old workspace's record is gone before it refetches.
  await goHome();
  queryClient.removeQueries({ type: "inactive" });
  await queryClient.invalidateQueries();
};
