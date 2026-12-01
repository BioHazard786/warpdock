import { useMutation, useQueryClient } from "@tanstack/react-query";

import { toast } from "@/components/ui/toast";

/** A change on a host: errors become a toast, and what the host runs is read again either way. */
export const useStackMutation = <T>(fn: (v: T) => Promise<unknown>) => {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSettled: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["stacks"] }),
        queryClient.invalidateQueries({ queryKey: ["deploy-status"] }),
      ]),
  });
};
