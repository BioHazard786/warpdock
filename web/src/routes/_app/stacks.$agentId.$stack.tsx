import {
  IconBox,
  IconFileCode,
  IconFileText,
  IconMoodEmpty,
  IconPlayerPlay,
  IconPlayerStop,
  IconPlugConnectedX,
  IconRefresh,
  IconTerminal2,
} from "@tabler/icons-react";
import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import { Link, createFileRoute } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { z } from "zod";

import { ConfirmAction } from "@/components/confirm-action";
import { ContainerTable } from "@/components/container-table";
import { LogStream } from "@/components/log-stream";
import { SimpleSelect } from "@/components/simple-select";
import { StackEditor } from "@/components/stack-editor";
import {
  EmptyState,
  PageHeader,
  Stat,
  StatGrid,
  StatusDot,
} from "@/components/status";
import { Terminal } from "@/components/terminal";
import { Alert, AlertTitle } from "@/components/ui/alert";
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb";
import { Button, buttonVariants } from "@/components/ui/button";
import { ButtonGroup } from "@/components/ui/button-group";
import {
  CodeBlock,
  CodeBlockHeader,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { stackStatus } from "@/lib/format";
import type { Tone } from "@/lib/format";
import { deployStatusQuery, stacksQuery } from "@/lib/queries";
import { useCan } from "@/lib/use-actor";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { ContainerInfo, DeployStatus } from "@/server/domain/stacks";
import { stackActionFn } from "@/server/functions/stacks";

const TABS = ["containers", "files", "logs", "shell"] as const;
type Tab = (typeof TABS)[number];

const TAB_META = {
  containers: { icon: IconBox, label: "Containers" },
  files: { icon: IconFileCode, label: "Files" },
  logs: { icon: IconFileText, label: "Logs" },
  shell: { icon: IconTerminal2, label: "Shell" },
} as const;

const searchSchema = z.object({
  container: z.string().optional().catch(undefined),
  tab: z.enum(TABS).optional().catch(undefined),
});

const STATUS_LABEL: Record<Tone, string> = {
  degraded: "Restarting",
  down: "Unhealthy",
  maintenance: "Maintenance",
  paused: "Stopped",
  pending: "Starting",
  up: "Running",
};

const lastDeploy = (status: DeployStatus | undefined) => {
  if (status?.running) {
    return { hint: "in progress", label: "Deploying" };
  }
  if (status?.error) {
    return { hint: status.error, label: "Failed" };
  }
  if (status?.last) {
    return status.last.outcome === "deployed"
      ? { hint: "healthy when it finished", label: "Deployed" }
      : { hint: status.last.reason, label: "Rolled back" };
  }
  return { hint: "none since the agent started", label: "—" };
};

const StackStats = ({
  agentId,
  canDeploy,
  containers,
  hostName,
  stack,
}: {
  agentId: string;
  canDeploy: boolean;
  containers: ContainerInfo[];
  hostName: string;
  stack: string;
}) => {
  const { data } = useQuery({
    ...deployStatusQuery(agentId, stack),
    enabled: canDeploy,
  });
  const status = stackStatus(containers);
  const running = containers.filter((c) => c.state === "running").length;
  const checked = containers.filter((c) => c.health);
  const healthy = checked.filter((c) => c.health === "healthy").length;
  const deploy = lastDeploy(data);
  return (
    <StatGrid className="mb-8">
      <Stat hint={`on ${hostName}`} label="Status">
        <span className="flex items-center gap-2.5">
          <StatusDot status={status} />
          {containers.length ? STATUS_LABEL[status] : "Not deployed"}
        </span>
      </Stat>
      <Stat hint="running" label="Containers">
        {running}/{containers.length}
      </Stat>
      <Stat
        hint={checked.length ? "passing" : "none defined"}
        label="Health checks"
      >
        {checked.length ? `${healthy}/${checked.length}` : "—"}
      </Stat>
      {canDeploy ? (
        <Stat hint={deploy.hint} label="Last deploy">
          {deploy.label}
        </Stat>
      ) : (
        <Stat label="Access">Read-only</Stat>
      )}
    </StatGrid>
  );
};

const StackActions = ({
  agentId,
  containers,
  stack,
}: {
  agentId: string;
  containers: ContainerInfo[];
  stack: string;
}) => {
  const action = useStackMutation((op: "start" | "stop" | "restart" | "down") =>
    stackActionFn({ data: { agentId, op, stack } })
  );
  const busy = action.isPending;
  const isAnyRunning = containers.some((c) => c.state === "running");
  const isAllRunning = containers.every((c) => c.state === "running");
  return (
    <>
      <ButtonGroup>
        {isAllRunning ? null : (
          <Button
            disabled={busy}
            onClick={() => action.mutate("start")}
            variant="outline"
          >
            <IconPlayerPlay data-icon="inline-start" />
            Start
          </Button>
        )}
        {isAnyRunning ? (
          <Button
            disabled={busy}
            onClick={() => action.mutate("restart")}
            variant="outline"
          >
            {busy ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconRefresh data-icon="inline-start" />
            )}
            Restart
          </Button>
        ) : null}
        {isAnyRunning ? (
          <Button
            disabled={busy}
            onClick={() => action.mutate("stop")}
            variant="outline"
          >
            <IconPlayerStop data-icon="inline-start" />
            Stop
          </Button>
        ) : null}
      </ButtonGroup>
      <ConfirmAction
        confirmLabel="Take down"
        description="Removes the containers and networks. Volumes and files stay."
        disabled={busy}
        onConfirm={() => action.mutate("down")}
        title={`Take ${stack} down?`}
        variant="destructive"
      >
        Down
      </ConfirmAction>
    </>
  );
};

/** Picks which container a stream tab shows; nothing to pick when there is only one. */
const StreamTab = ({
  children,
  containers,
  onPick,
  picked,
}: {
  children: (container: string) => ReactNode;
  containers: ContainerInfo[];
  onPick: (container: string) => void;
  picked: string | undefined;
}) => {
  const current = containers.find((c) => c.name === picked) ?? containers[0];
  if (!current) {
    return (
      <EmptyState icon={IconMoodEmpty} title="No container is running">
        Start the stack first.
      </EmptyState>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {containers.length > 1 ? (
        <div className="max-w-72">
          <SimpleSelect
            id="stream-container"
            label="Container"
            onChange={onPick}
            options={containers.map((c) => ({ label: c.name, value: c.name }))}
            value={current.name}
          />
        </div>
      ) : null}
      {/* Keyed: another container starts an empty log or a new shell. */}
      <div key={current.name}>{children(current.name)}</div>
    </div>
  );
};

const StackBreadcrumb = ({ host, stack }: { host: string; stack: string }) => (
  <Breadcrumb className="mb-4">
    <BreadcrumbList>
      <BreadcrumbItem>
        <BreadcrumbLink render={<Link to="/" />}>Stacks</BreadcrumbLink>
      </BreadcrumbItem>
      <BreadcrumbSeparator />
      <BreadcrumbItem>{host}</BreadcrumbItem>
      <BreadcrumbSeparator />
      <BreadcrumbItem>
        <BreadcrumbPage>{stack}</BreadcrumbPage>
      </BreadcrumbItem>
    </BreadcrumbList>
  </Breadcrumb>
);

const StackTabs = ({
  agentId,
  canDeploy,
  canOperate,
  containers,
  managed,
  stack,
}: {
  agentId: string;
  canDeploy: boolean;
  canOperate: boolean;
  containers: ContainerInfo[];
  managed: boolean;
  stack: string;
}) => {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const allowed = useCan();
  const canLogs = allowed({ stack: ["logs"] });
  const canShell = managed && allowed({ stack: ["exec"] });
  const hasContainers = containers.length > 0;
  const shown: Record<Tab, boolean> = {
    containers: hasContainers,
    files: canDeploy,
    logs: hasContainers && canLogs,
    shell: hasContainers && canShell,
  };
  const tabs = TABS.filter((t) => shown[t]);
  const tab = tabs.find((t) => t === search.tab) ?? tabs[0];
  const open = (next: Tab, container?: string) =>
    navigate({
      replace: true,
      resetScroll: false,
      search: { container: container ?? search.container, tab: next },
    });

  if (!tab) {
    return <EmptyState title="Nothing runs here yet" />;
  }
  return (
    <Tabs onValueChange={(v) => open(v as Tab)} value={tab}>
      <TabsList variant="line">
        {tabs.map((t) => {
          const { icon: Icon, label } = TAB_META[t];
          return (
            <TabsTrigger key={t} value={t}>
              <Icon />
              {label}
            </TabsTrigger>
          );
        })}
      </TabsList>
      {shown.containers ? (
        <TabsContent className="pt-4" value="containers">
          <ContainerTable
            agentId={agentId}
            canLogs={canLogs}
            canOperate={canOperate}
            canShell={canShell}
            containers={containers}
            onOpen={open}
          />
        </TabsContent>
      ) : null}
      {shown.files ? (
        // Kept mounted: unsaved edits and the plan survive a look at the logs.
        <TabsContent className="pt-4" keepMounted value="files">
          <StackEditor agentId={agentId} stack={stack} />
        </TabsContent>
      ) : null}
      {shown.logs ? (
        <TabsContent className="pt-4" value="logs">
          <StreamTab
            containers={containers}
            onPick={(c) => open("logs", c)}
            picked={search.container}
          >
            {(c) => <LogStream agentId={agentId} container={c} />}
          </StreamTab>
        </TabsContent>
      ) : null}
      {shown.shell ? (
        <TabsContent className="pt-4" value="shell">
          <StreamTab
            containers={containers.filter((c) => c.state === "running")}
            onPick={(c) => open("shell", c)}
            picked={search.container}
          >
            {(c) => (
              <CodeBlock className="h-[60svh] min-h-80 gap-2" size="sm">
                <CodeBlockHeader>
                  <CodeBlockTitle className="font-mono">
                    <IconTerminal2 />
                    {c}
                  </CodeBlockTitle>
                </CodeBlockHeader>
                <Terminal agentId={agentId} container={c} />
              </CodeBlock>
            )}
          </StreamTab>
        </TabsContent>
      ) : null}
    </Tabs>
  );
};

const StackPage = () => {
  const { agentId, stack } = Route.useParams();
  const { data: hosts } = useSuspenseQuery(stacksQuery);
  const allowed = useCan();

  const host = hosts.find((h) => h.id === agentId);
  if (!host) {
    return (
      <EmptyState
        action={
          <Link className={buttonVariants({ variant: "outline" })} to="/">
            Back to stacks
          </Link>
        }
        title="Host not found"
      />
    );
  }
  const info = host.stacks.find((s) => s.name === stack);
  // Docker lists the newest first, which would reorder them on every deploy.
  const containers = (info?.containers ?? []).toSorted((a, b) =>
    a.name.localeCompare(b.name)
  );
  // A stack nobody deployed yet is managed: its directory will be created under the stacks root.
  const managed = info?.managed ?? true;
  const canDeploy = managed && allowed({ stack: ["deploy"] });
  const canOperate = managed && allowed({ stack: ["operate"] });

  return (
    <>
      <StackBreadcrumb host={host.name} stack={stack} />
      <PageHeader
        actions={
          // Without containers there is nothing to start: deploying creates them.
          canOperate && containers.length > 0 ? (
            <StackActions
              agentId={agentId}
              containers={containers}
              stack={stack}
            />
          ) : null
        }
        description={
          managed ? (
            <span className="font-mono text-xs break-all">
              {info?.workingDir ?? "Not deployed yet"}
            </span>
          ) : (
            "Started outside Warpdock, so it is read-only here."
          )
        }
        title={stack}
      />
      {host.error ? (
        <Alert>
          <IconPlugConnectedX />
          <AlertTitle>{host.error}</AlertTitle>
        </Alert>
      ) : (
        <>
          <StackStats
            agentId={agentId}
            canDeploy={canDeploy}
            containers={containers}
            hostName={host.name}
            stack={stack}
          />
          <StackTabs
            agentId={agentId}
            canDeploy={canDeploy}
            canOperate={canOperate}
            containers={containers}
            managed={managed}
            stack={stack}
          />
        </>
      )}
    </>
  );
};

export const Route = createFileRoute("/_app/stacks/$agentId/$stack")({
  validateSearch: searchSchema,
  loader: ({ context }) => context.queryClient.ensureQueryData(stacksQuery),
  head: ({ params }) => ({ meta: [{ title: `${params.stack} · Warpdock` }] }),
  // Another stack starts with fresh state: one stack's draft must never be deployed to the next.
  remountDeps: ({ params }) => params,
  component: StackPage,
});
