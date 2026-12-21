import { IconTrash } from "@tabler/icons-react";
import { useQuery, useSuspenseQuery } from "@tanstack/react-query";

import { ConfirmAction } from "@/components/confirm-action";
import { EntityAvatar } from "@/components/entity-avatar";
import { StatusBadge } from "@/components/status";
import { Badge } from "@/components/ui/badge";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemFooter,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { Skeleton } from "@/components/ui/skeleton";
import { UsageRings } from "@/components/usage-rings";
import { When } from "@/components/when";
import { compatNotice, methodMissing } from "@/lib/agent-version";
import { formatBytes, formatDuration } from "@/lib/format";
import { hostStatsQuery, sessionQuery } from "@/lib/queries";
import type { Usage } from "@/lib/usage";
import { share, usageLevel } from "@/lib/usage";
import type { HostStats } from "@/server/domain/agents";

interface Host {
  id: string;
  lastSeenAt: Date | null;
  name: string;
  online: boolean;
}

const usageOf = (s: HostStats): Usage[] => [
  {
    color: "var(--chart-1)",
    detail: `${s.cpus} ${s.cpus === 1 ? "core" : "cores"}, load ${s.load[0].toFixed(2)}`,
    label: "CPU",
    percent: s.cpuPercent,
  },
  {
    color: "var(--chart-2)",
    detail: `${formatBytes(s.memUsed)} / ${formatBytes(s.memTotal)}`,
    label: "Memory",
    percent: share(s.memUsed, s.memTotal),
  },
  {
    color: "var(--chart-3)",
    detail: `${formatBytes(s.diskUsed)} / ${formatBytes(s.diskTotal)}`,
    label: "Disk",
    percent: share(s.diskUsed, s.diskTotal),
  },
];

/** Online or offline, unless something is filling up: then that, the worst of it. */
const verdict = (host: Host, stats: HostStats | undefined) => {
  if (!host.online) {
    return { label: "Offline", status: "paused" };
  }
  const worst = stats
    ? usageOf(stats).toSorted((a, b) => b.percent - a.percent)[0]
    : undefined;
  const level = usageLevel(worst?.percent ?? 0);
  return level.tone === "up"
    ? { label: "Online", status: "up" }
    : { label: `${worst?.label} ${level.label}`, status: level.tone };
};

const notice = (host: Host, limited: boolean, error: Error | null) => {
  if (!host.online) {
    return host.lastSeenAt
      ? "Its agent is not connected. Containers on it keep running."
      : "Waiting for its agent to connect for the first time.";
  }
  if (limited) {
    return "Resources are shown to members who see the whole workspace.";
  }
  return methodMissing(error)
    ? "Update this host's agent to see its resources."
    : error?.message;
};

const Resources = ({ stats }: { stats: HostStats }) => {
  const usage = usageOf(stats);
  return (
    <>
      <UsageRings usage={usage} />
      <dl className="flex min-w-0 flex-1 flex-col divide-y">
        {usage.map((u) => (
          <div
            className="flex flex-wrap items-baseline justify-between gap-x-2 py-2"
            key={u.label}
          >
            <dt className="flex items-center gap-2">
              <span
                aria-hidden
                className="size-2 rounded-full"
                style={{ backgroundColor: u.color }}
              />
              {u.label}
            </dt>
            <dd className="font-medium tabular-nums">
              {Math.round(u.percent)}%
            </dd>
            <dd className="text-muted-foreground w-full truncate text-xs tabular-nums">
              {u.detail}
            </dd>
          </div>
        ))}
      </dl>
    </>
  );
};

/** Says so when the agent's version is not the panel's (never refuses it). */
const VersionNotice = ({ stats }: { stats: HostStats }) => {
  const text = compatNotice(stats.compat, stats.version);
  return text ? (
    <ItemFooter className="text-muted-foreground justify-center py-0 text-center text-xs">
      {text}
    </ItemFooter>
  ) : null;
};

/** One Docker host: who it is and how busy it is. */
export const HostCard = ({
  host,
  onRemove,
}: {
  host: Host;
  /** Left out for those who may not remove hosts. */
  onRemove?: () => void;
}) => {
  const { data: session } = useSuspenseQuery(sessionQuery);
  const limited = Boolean(session?.actor?.grants);
  const query = useQuery({
    ...hostStatsQuery(host.id),
    enabled: host.online && !limited,
  });
  // An offline host's last figures would pass for current ones.
  const stats = host.online ? query.data : undefined;
  const message = stats ? undefined : notice(host, limited, query.error);
  return (
    <Item className="content-start" role="listitem" variant="outline">
      <ItemMedia variant="image">
        <EntityAvatar className="size-full" kind="host" name={host.id} />
      </ItemMedia>
      <ItemContent className="min-w-0">
        <ItemTitle className="block max-w-full truncate">{host.name}</ItemTitle>
        <ItemDescription className="line-clamp-1 font-mono text-xs">
          {stats ? `${stats.name} · ${stats.os}` : null}
          {!stats && host.lastSeenAt ? (
            <>
              last seen <When value={host.lastSeenAt} />
            </>
          ) : null}
          {stats || host.lastSeenAt ? null : "never connected"}
        </ItemDescription>
      </ItemContent>
      <ItemActions className="gap-1">
        {stats?.readOnly ? <Badge variant="outline">read-only</Badge> : null}
        <StatusBadge {...verdict(host, stats)} />
        {onRemove ? (
          <ConfirmAction
            confirmLabel="Remove"
            description="Its token stops working at once. Containers on the host keep running."
            onConfirm={onRemove}
            size="icon-sm"
            title={`Remove ${host.name}?`}
            variant="ghost"
          >
            <IconTrash />
            <span className="sr-only">Remove {host.name}</span>
          </ConfirmAction>
        ) : null}
      </ItemActions>
      <ItemFooter className="min-h-48 justify-center gap-5 py-2">
        {stats ? <Resources stats={stats} /> : null}
        {message ? (
          <p className="text-muted-foreground text-center">{message}</p>
        ) : null}
        {stats || message ? null : (
          <Skeleton className="size-44 rounded-full" />
        )}
      </ItemFooter>
      <ItemFooter className="text-muted-foreground min-h-4 text-xs">
        {stats ? (
          <>
            <span className="font-mono">
              up {formatDuration(stats.uptime * 1000)}
            </span>
            <span className="truncate font-mono">
              Docker {stats.docker} · agent {stats.version}
            </span>
          </>
        ) : null}
      </ItemFooter>
      {stats ? <VersionNotice stats={stats} /> : null}
    </Item>
  );
};
