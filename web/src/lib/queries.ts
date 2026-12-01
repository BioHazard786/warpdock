import { queryOptions } from "@tanstack/react-query";

import { listAuditFn } from "@/server/functions/admin";
import { hostStatsFn, listAgentsFn } from "@/server/functions/agents";
import { getSessionFn } from "@/server/functions/session";
import {
  deployStatusFn,
  listStacksFn,
  stackFilesFn,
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

export const auditQuery = queryOptions({
  queryFn: () => listAuditFn(),
  queryKey: ["audit"],
});
