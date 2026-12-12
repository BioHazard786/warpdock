import {
  IconFileText,
  IconPlayerPlay,
  IconPlayerStop,
  IconRefresh,
  IconTerminal2,
} from "@tabler/icons-react";

import { IconAction } from "@/components/icon-action";
import { StatusBadge } from "@/components/status";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { containerStatus } from "@/lib/format";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { ContainerInfo } from "@/server/domain/stacks";
import { containerActionFn } from "@/server/functions/stacks";

interface Rights {
  canLogs: boolean;
  canOperate: boolean;
  canShell: boolean;
}

/** Where a container answers: the sites proxy labels route to it, and the ports it publishes. */
const Reach = ({ ports, urls }: { ports?: string[]; urls?: string[] }) => (
  <div className="flex flex-wrap gap-x-3 text-xs">
    {urls?.map((u) =>
      /^https?:\/\//u.test(u) ? (
        <a
          className="underline underline-offset-4"
          href={u}
          key={u}
          rel="noreferrer noopener"
          target="_blank"
        >
          {u}
        </a>
      ) : null
    )}
    {ports?.map((p) => (
      <span className="text-muted-foreground font-mono" key={p}>
        {p}
      </span>
    ))}
  </div>
);

const ContainerRow = ({
  agentId,
  stack,
  c,
  canLogs,
  canOperate,
  canShell,
  onOpen,
}: Rights & {
  agentId: string;
  stack: string;
  c: ContainerInfo;
  onOpen: (tab: "logs" | "shell") => void;
}) => {
  const act = useStackMutation((op: "start" | "stop" | "restart") =>
    containerActionFn({ data: { agentId, container: c.name, op, stack } })
  );
  const isRunning = c.state === "running";
  return (
    <TableRow>
      <TableCell className="pl-4">
        <div className="font-medium">{c.service ?? c.name}</div>
        <div className="text-muted-foreground font-mono text-xs">{c.name}</div>
        <Reach ports={c.ports} urls={c.urls} />
      </TableCell>
      <TableCell className="text-muted-foreground hidden max-w-72 truncate font-mono text-xs sm:table-cell">
        {c.image}
      </TableCell>
      <TableCell>
        <StatusBadge
          label={c.health ? `${c.state}, ${c.health}` : c.state}
          status={containerStatus(c.state, c.health)}
        />
      </TableCell>
      <TableCell className="pr-3">
        <div className="flex justify-end gap-1">
          {canLogs ? (
            <IconAction label="Logs" onClick={() => onOpen("logs")}>
              <IconFileText />
            </IconAction>
          ) : null}
          {canShell && isRunning ? (
            <IconAction label="Shell" onClick={() => onOpen("shell")}>
              <IconTerminal2 />
            </IconAction>
          ) : null}
          {canOperate ? (
            <IconAction
              disabled={act.isPending}
              label={isRunning ? "Restart" : "Start"}
              onClick={() => act.mutate(isRunning ? "restart" : "start")}
            >
              {isRunning ? <IconRefresh /> : <IconPlayerPlay />}
            </IconAction>
          ) : null}
          {canOperate && isRunning ? (
            <IconAction
              disabled={act.isPending}
              label="Stop"
              onClick={() => act.mutate("stop")}
            >
              <IconPlayerStop />
            </IconAction>
          ) : null}
        </div>
      </TableCell>
    </TableRow>
  );
};

export const ContainerTable = ({
  agentId,
  stack,
  containers,
  onOpen,
  ...rights
}: Rights & {
  agentId: string;
  stack: string;
  containers: ContainerInfo[];
  onOpen: (tab: "logs" | "shell", container: string) => void;
}) => (
  <div className="overflow-hidden rounded-lg border">
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead className="pl-4">Service</TableHead>
          <TableHead className="hidden sm:table-cell">Image</TableHead>
          <TableHead>Status</TableHead>
          <TableHead>
            <span className="sr-only">Actions</span>
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {containers.map((c) => (
          <ContainerRow
            agentId={agentId}
            stack={stack}
            c={c}
            key={c.id}
            onOpen={(tab) => onOpen(tab, c.name)}
            {...rights}
          />
        ))}
      </TableBody>
    </Table>
  </div>
);
