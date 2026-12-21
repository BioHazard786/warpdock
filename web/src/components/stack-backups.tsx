import {
  IconAlertTriangle,
  IconArchive,
  IconCircleCheck,
  IconCircleX,
  IconCloudDownload,
  IconTestPipe,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { UndoPanel } from "@/components/stack-history";
import {
  EmptyState,
  Section,
  Stat,
  StatGrid,
  StatusBadge,
} from "@/components/status";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { When } from "@/components/when";
import { methodMissing } from "@/lib/agent-version";
import { formatBytes } from "@/lib/format";
import { backupStatusQuery, copiesQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { BackupCopy, BackupStatus } from "@/server/domain/stacks";
import {
  fetchCopyFn,
  runBackupFn,
  runDrillFn,
} from "@/server/functions/stacks";

const HEALTH = {
  failing: { label: "Failing", status: "down" },
  fresh: { label: "Up to date", status: "up" },
  off: { label: "Off", status: "paused" },
  stale: { label: "Overdue", status: "degraded" },
};

const RUNNING = {
  backup: "Taking a backup. Services with data stop while it is copied.",
  drill: "Booting the newest copy beside the stack to see that it starts.",
  fetch: "Downloading the copy to this host.",
};

const at = (value: string | undefined, none: string) =>
  value ? <When value={new Date(value)} /> : none;

const lockOf = (s: BackupStatus) => {
  if (s.lockDays) {
    return { hint: "nobody can delete a copy before then", label: `${s.lockDays} days` };
  }
  if (s.destination) {
    return { hint: "copies can be deleted", label: "None" };
  }
  return { hint: "snapshots stay on this host", label: "No copies" };
};

const Problems = ({ status: s }: { status: BackupStatus }) => (
  <>
    {[
      ["The last backup failed", s.error],
      ["The last upload failed", s.copyError],
      ["The copy could not be downloaded", s.fetchError],
    ].map(([title, message]) =>
      message ? (
        <Alert key={title} variant="destructive">
          <IconAlertTriangle />
          <AlertTitle>{title}</AlertTitle>
          <AlertDescription>{message}</AlertDescription>
        </Alert>
      ) : null
    )}
  </>
);

const Drill = ({ drill }: { drill: NonNullable<BackupStatus["drill"]> }) => (
  <Alert variant={drill.ok ? "default" : "destructive"}>
    {drill.ok ? <IconCircleCheck className="text-up-ink" /> : <IconCircleX />}
    <AlertTitle>
      {drill.ok ? "The last drill booted" : "The last drill did not boot"}{" "}
      <When value={new Date(drill.at)} />
    </AlertTitle>
    {drill.reason ? <AlertDescription>{drill.reason}</AlertDescription> : null}
  </Alert>
);

const Copies = ({
  agentId,
  fetched,
  newest,
  onFetch,
  busy,
  stack,
}: {
  agentId: string;
  busy: boolean;
  newest: string | undefined;
  fetched: BackupCopy | undefined;
  onFetch: (key: string) => void;
  stack: string;
}) => {
  const { data, error, isPending } = useQuery(
    copiesQuery(agentId, stack, newest)
  );
  const [restoring, setRestoring] = useState(false);
  if (isPending) {
    return <Skeleton className="h-24 w-full rounded-xl" />;
  }
  if (!data) {
    return (
      <p className="text-muted-foreground text-sm">
        The copies could not be listed: {error?.message}
      </p>
    );
  }
  if (data.length === 0) {
    return <p className="text-muted-foreground text-sm">No copies yet.</p>;
  }
  return (
    <ul className="divide-y overflow-hidden rounded-xl border">
      {data.map((c) => (
        <li className="flex flex-col gap-3 px-4 py-3" key={c.key}>
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 flex-col gap-1">
              <p className="flex flex-wrap items-center gap-2 text-sm font-medium">
                <When value={new Date(c.taken)} />
                <Badge variant="outline">
                  {c.trigger === "backup" ? "backup" : "before a deploy"}
                </Badge>
              </p>
              <p className="text-muted-foreground truncate font-mono text-xs">
                {c.host} · {formatBytes(c.bytes)}
              </p>
            </div>
            {fetched?.key === c.key ? (
              <Button
                aria-expanded={restoring}
                onClick={() => setRestoring(!restoring)}
                size="sm"
                variant="outline"
              >
                <IconArchive data-icon="inline-start" />
                Restore
              </Button>
            ) : (
              <Button
                disabled={busy}
                onClick={() => onFetch(c.key)}
                size="sm"
                variant="outline"
              >
                <IconCloudDownload data-icon="inline-start" />
                Download to host
              </Button>
            )}
          </div>
          {restoring && fetched?.key === c.key ? (
            <UndoPanel
              agentId={agentId}
              entry={{
                data: true,
                id: fetched.id,
                started: fetched.taken,
                trigger: fetched.trigger,
              }}
              onDone={() => setRestoring(false)}
              stack={stack}
            />
          ) : null}
        </li>
      ))}
    </ul>
  );
};

/** How the stack is backed up. All of it is set on the host; here one can add copies and use them. */
export const StackBackups = ({
  agentId,
  canDeploy,
  stack,
}: {
  agentId: string;
  canDeploy: boolean;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const { data, error, isPending } = useQuery(
    backupStatusQuery(agentId, stack)
  );
  const start = useStackMutation(async (call: () => Promise<BackupStatus>) => {
    queryClient.setQueryData(["backups", agentId, stack], await call());
  });
  if (isPending) {
    return <Skeleton className="h-48 w-full rounded-xl" />;
  }
  if (!data) {
    return methodMissing(error) ? (
      <EmptyState icon={IconArchive} title="This host's agent is too old">
        Update the agent on this host to use backups.
      </EmptyState>
    ) : (
      <Alert variant="destructive">
        <IconAlertTriangle />
        <AlertTitle>The backups could not be read</AlertTitle>
        <AlertDescription>{error?.message}</AlertDescription>
      </Alert>
    );
  }
  if (!data.configured) {
    return (
      <EmptyState icon={IconArchive} title="Backups are off">
        Add <code>/etc/warpdock/backup.yaml</code> on this host and restart its
        agent. They are set up there, so nobody can switch them off from the
        panel.
      </EmptyState>
    );
  }
  const health = HEALTH[data.health];
  const lock = lockOf(data);
  const busy = start.isPending || Boolean(data.running);
  return (
    <div className="flex flex-col gap-6">
      <StatGrid>
        <Stat
          hint={data.every ? `every ${data.every.replace(/h0m0s$/u, "h")}, ${data.window} UTC` : "skipped in backup.yaml"}
          label="Schedule"
        >
          <StatusBadge label={health.label} status={health.status} />
        </Stat>
        <Stat
          hint={data.outageSeconds ? `services stopped for ${Math.ceil(data.outageSeconds)} s` : undefined}
          label="Last backup"
        >
          <span className="font-sans text-sm">{at(data.lastBackup, "Never")}</span>
        </Stat>
        <Stat
          hint={data.pending ? `${data.pending} waiting to upload` : data.destination}
          label="Last copy"
        >
          <span className="font-sans text-sm">{at(data.lastCopy, "None")}</span>
        </Stat>
        <Stat hint={lock.hint} label="Lock">
          <span className="font-sans text-sm">{lock.label}</span>
        </Stat>
      </StatGrid>
      <p className="text-muted-foreground text-sm">
        Configured on the host in{" "}
        <code className="font-mono text-xs">/etc/warpdock/backup.yaml</code>.
        {data.destination
          ? " Copies are encrypted with the password in that file: keep it somewhere else too, or a lost host means lost copies."
          : ""}
      </p>
      <Problems status={data} />
      {data.running ? (
        <Alert>
          <Spinner />
          <AlertTitle>{RUNNING[data.running]}</AlertTitle>
        </Alert>
      ) : null}
      {data.drill ? <Drill drill={data.drill} /> : null}
      {canDeploy ? (
        <div className="flex flex-wrap gap-3">
          <Button
            disabled={busy}
            onClick={() =>
              start.mutate(() => runBackupFn({ data: { agentId, stack } }))
            }
          >
            <IconArchive data-icon="inline-start" />
            Back up now
          </Button>
          <Button
            disabled={busy}
            onClick={() =>
              start.mutate(() => runDrillFn({ data: { agentId, stack } }))
            }
            variant="outline"
          >
            <IconTestPipe data-icon="inline-start" />
            Run a drill
          </Button>
        </div>
      ) : null}
      {canDeploy && data.destination ? (
        <Section title="Copies">
          <Copies
            agentId={agentId}
            busy={busy}
            fetched={data.fetched}
            newest={data.lastCopy}
            onFetch={(key) =>
              start.mutate(() => fetchCopyFn({ data: { agentId, key, stack } }))
            }
            stack={stack}
          />
        </Section>
      ) : null}
    </div>
  );
};
