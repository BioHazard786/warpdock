import { queryOptions } from "@tanstack/react-query";

import { listAuditFn } from "@/server/functions/admin";
import { hostStatsFn, listAgentsFn } from "@/server/functions/agents";
import { listChannelsFn, listEventsFn } from "@/server/functions/alerts";
import { listKeysFn } from "@/server/functions/api-keys";
import { listLimitsFn } from "@/server/functions/grants";
import { listHooksFn } from "@/server/functions/hooks";
import { getSessionFn } from "@/server/functions/session";
import {
  backupStatusFn,
  deployStatusFn,
  gitStateFn,
  listCopiesFn,
  listProposalsFn,
  listStacksFn,
  proposalDetailFn,
  stackFilesFn,
  stackHistoryFn,
  stackUpdatesFn,
} from "@/server/functions/stacks";

export const sessionQuery = queryOptions({
  queryFn: () => getSessionFn(),
  queryKey: ["session"],
});

export const agentsQuery = queryOptions({
  queryFn: () => listAgentsFn(),
  queryKey: ["agents"],
  // A host that was just added shows up as online without a reload.
  refetchInterval: 10_000,
});

export const hostStatsQuery = (id: string) =>
  queryOptions({
    queryFn: () => hostStatsFn({ data: { id } }),
    queryKey: ["host-stats", id],
    refetchInterval: 10_000,
    retry: false,
  });

export const stacksQuery = queryOptions({
  queryFn: () => listStacksFn(),
  queryKey: ["stacks"],
  // Container states change underneath us; there is no push channel yet.
  refetchInterval: 15_000,
});

export const stackFilesQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => stackFilesFn({ data: { agentId, stack } }),
    queryKey: ["stack-files", agentId, stack],
  });

export const deployStatusQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => deployStatusFn({ data: { agentId, stack } }),
    queryKey: ["deploy-status", agentId, stack],
    refetchInterval: (query) => (query.state.data?.running ? 3000 : false),
  });

export const stackHistoryQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => stackHistoryFn({ data: { agentId, stack } }),
    queryKey: ["stack-history", agentId, stack],
  });

export const gitStateQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => gitStateFn({ data: { agentId, stack } }),
    queryKey: ["git", agentId, stack],
    // The host fetches and auto-deploys on its own schedule.
    refetchInterval: 30_000,
  });

export const hooksQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => listHooksFn({ data: { agentId, stack } }),
    queryKey: ["hooks", agentId, stack],
  });

export const proposalsQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => listProposalsFn({ data: { agentId, stack } }),
    queryKey: ["proposals", agentId, stack],
    // A push lands on the host on its own schedule.
    refetchInterval: 30_000,
  });

export const proposalQuery = (agentId: string, stack: string, id: string) =>
  queryOptions({
    queryFn: () => proposalDetailFn({ data: { agentId, id, stack } }),
    queryKey: ["proposal", agentId, stack, id],
  });

export const stackUpdatesQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => stackUpdatesFn({ data: { agentId, stack } }),
    queryKey: ["stack-updates", agentId, stack],
  });

export const backupStatusQuery = (agentId: string, stack: string) =>
  queryOptions({
    queryFn: () => backupStatusFn({ data: { agentId, stack } }),
    queryKey: ["backups", agentId, stack],
    // Backups, fetches and drills run on the host after the call has answered.
    refetchInterval: (query) => (query.state.data?.running ? 3000 : 30_000),
    retry: false,
  });

/** `newest`: when the last copy was made, so a new one reloads the list. */
export const copiesQuery = (agentId: string, stack: string, newest = "") =>
  queryOptions({
    queryFn: () => listCopiesFn({ data: { agentId, stack } }),
    queryKey: ["backup-copies", agentId, stack, newest],
    retry: false,
  });

export const eventsQuery = queryOptions({
  queryFn: () => listEventsFn(),
  queryKey: ["events"],
  refetchInterval: 30_000,
});

export const channelsQuery = queryOptions({
  queryFn: () => listChannelsFn(),
  queryKey: ["channels"],
});

export const keysQuery = queryOptions({
  queryFn: () => listKeysFn(),
  queryKey: ["api-keys"],
});

export const auditQuery = queryOptions({
  queryFn: () => listAuditFn(),
  queryKey: ["audit"],
});

export const limitsQuery = (orgId: string) =>
  queryOptions({
    queryFn: () => listLimitsFn(),
    queryKey: ["limits", orgId],
  });
