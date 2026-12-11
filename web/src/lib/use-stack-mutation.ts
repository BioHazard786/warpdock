import { useMutation, useQueryClient } from "@tanstack/react-query";

import { toast } from "@/components/ui/toast";

/** The browser's own words for a request that never got an answer ("Failed to fetch", "NetworkError…"). */
const isLostConnection = (e: Error) =>
  e instanceof TypeError && /fetch|network|load failed/iu.test(e.message);

/** A change on a host: errors become a toast, and what the host runs is read again either way. */
export const useStackMutation = <T>(fn: (v: T) => Promise<unknown>) => {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onError: (e) =>
      toast.add(
        // The host may have done it anyway: the page shows what runs now, read again below.
        isLostConnection(e)
          ? {
              description:
                "It may still have gone through on the host. The page now shows what runs.",
              title: "Lost the connection before the host answered.",
              type: "error",
            }
          : { title: e.message, type: "error" }
      ),
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["stacks"] }),
        queryClient.invalidateQueries({ queryKey: ["deploy-status"] }),
      ]),
  });
};
