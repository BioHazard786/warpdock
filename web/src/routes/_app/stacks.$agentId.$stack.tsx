import {
  IconArchive,
  IconBox,
  IconDownload,
  IconFileCode,
  IconFileText,
  IconHistory,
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
import { ContainerStats } from "@/components/container-stats";
import { ContainerTable } from "@/components/container-table";
import { LogStream } from "@/components/log-stream";
import { SimpleSelect } from "@/components/simple-select";
import { StackBackups } from "@/components/stack-backups";
import { StackEditor } from "@/components/stack-editor";
import { StackGit } from "@/components/stack-git";
import { StackHistory } from "@/components/stack-history";
import { StackHooks } from "@/components/stack-hooks";
import { StackProposals } from "@/components/stack-proposals";
import { StackUpdates } from "@/components/stack-updates";
import {
  EmptyState,
  PageHeader,
  Stat,
  StatGrid,
  StatusDot,
} from "@/components/status";
import { Terminal } from "@/components/terminal";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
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
import { deployStatusQuery, sessionQuery, stacksQuery } from "@/lib/queries";
import { useCan } from "@/lib/use-actor";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { ContainerInfo, DeployStatus } from "@/server/domain/stacks";
import { stackActionFn } from "@/server/functions/stacks";

const TABS = [
  "containers",
  "files",
  "updates",
  "history",
  "backups",
  "logs",
  "shell",
] as const;
type Tab = (typeof TABS)[number];

const TAB_META = {
  backups: { icon: IconArchive, label: "Backups" },
  containers: { icon: IconBox, label: "Containers" },
  files: { icon: IconFileCode, label: "Files" },
  history: { icon: IconHistory, label: "History" },
  logs: { icon: IconFileText, label: "Logs" },
  shell: { icon: IconTerminal2, label: "Shell" },
  updates: { icon: IconDownload, label: "Updates" },
} as const;

// Container names cannot hold a *.
const ALL = "*";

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
    switch (status.last.outcome) {
      case "deployed": {
        return { hint: "healthy when it finished", label: "Deployed" };
      }
      case "interrupted": {
        return {
          hint: "stopped before changing anything",
          label: "Interrupted",
        };
      }
      default: {
        return { hint: status.last.reason, label: "Rolled back" };
      }
    }
  }
  return { hint: "none recorded on the host", label: "—" };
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
  const pending = busy ? action.variables : undefined;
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
            {pending === "start" ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconPlayerPlay data-icon="inline-start" />
            )}
            Start
          </Button>
        )}
        {isAnyRunning ? (
          <Button
            disabled={busy}
            onClick={() => action.mutate("restart")}
            variant="outline"
          >
            {pending === "restart" ? (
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
            {pending === "stop" ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconPlayerStop data-icon="inline-start" />
            )}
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
        {pending === "down" ? <Spinner data-icon="inline-start" /> : null}
        Down
      </ConfirmAction>
    </>
  );
};

/** Picks which container a stream tab shows; nothing to pick when there is only one. */
const StreamTab = ({
  all = false,
  children,
  containers,
  onPick,
  picked,
}: {
  /** Offer all containers at once, as ALL. */
  all?: boolean;
  /** Gets the container to show, and the picker for its header (none with one container). */
  children: (container: string, picker: ReactNode) => ReactNode;
  containers: ContainerInfo[];
  onPick: (container: string) => void;
  picked: string | undefined;
}) => {
  const merged = all && containers.length > 1;
  const current =
    merged && picked === ALL
      ? { name: ALL }
      : (containers.find((c) => c.name === picked) ?? containers[0]);
  if (!current) {
    return (
      <EmptyState icon={IconMoodEmpty} title="No container is running">
        Start the stack first.
      </EmptyState>
    );
  }
  const picker =
    containers.length > 1 ? (
      <SimpleSelect
        className="bg-background w-auto max-w-56 min-w-40 font-mono text-xs"
        icon={<IconBox className="text-muted-foreground size-3.5" />}
        id="stream-container"
        label="Container"
        onChange={onPick}
        options={[
          ...(merged ? [{ label: "All containers", value: ALL }] : []),
          ...containers.map((c) => ({ label: c.name, value: c.name })),
        ]}
        size="sm"
        value={current.name}
      />
    ) : null;
  // Keyed: another container starts an empty log or a new shell.
  return <div key={current.name}>{children(current.name, picker)}</div>;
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
  updates,
}: {
  agentId: string;
  canDeploy: boolean;
  canOperate: boolean;
  containers: ContainerInfo[];
  managed: boolean;
  stack: string;
  updates: number;
}) => {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const allowed = useCan();
  const canLogs = allowed({ stack: ["logs"] });
  const canShell = managed && allowed({ stack: ["exec"] });
  const hasContainers = containers.length > 0;
  // Tabs stay put when a stack stops or goes down, so nobody is moved off the one they read.
  const shown: Record<Tab, boolean> = {
    backups: managed,
    containers: true,
    files: canDeploy,
    history: managed && canLogs,
    logs: canLogs,
    shell: canShell,
    updates: managed,
  };
  const running = containers.filter((c) => c.state === "running");
  const tabs = TABS.filter((t) => shown[t]);
  // A stack with nothing running opens on its files, where it gets deployed.
  const fallback = !hasContainers && shown.files ? "files" : tabs[0];
  const tab = tabs.find((t) => t === search.tab) ?? fallback;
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
      {/* Seven labels do not fit a phone: icons only there, the label still read out. */}
      <TabsList className="max-w-full" variant="line">
        {tabs.map((t) => {
          const { icon: Icon, label } = TAB_META[t];
          return (
            <TabsTrigger
              className="max-sm:px-2.5"
              key={t}
              title={label}
              value={t}
            >
              <Icon />
              <span className="max-sm:sr-only">{label}</span>
              {t === "updates" && updates > 0 ? (
                <Badge variant="secondary">{updates}</Badge>
              ) : null}
            </TabsTrigger>
          );
        })}
      </TabsList>
      {shown.containers ? (
        <TabsContent className="pt-4" value="containers">
          {hasContainers ? (
            <ContainerTable
              agentId={agentId}
              stack={stack}
              canLogs={canLogs}
              canOperate={canOperate}
              canShell={canShell}
              containers={containers}
              onOpen={open}
            />
          ) : (
            <EmptyState
              action={
                canDeploy ? (
                  <Button onClick={() => open("files")} variant="outline">
                    <IconFileCode data-icon="inline-start" />
                    Open the files
                  </Button>
                ) : null
              }
              icon={IconMoodEmpty}
              title="Nothing runs here"
            >
              {canDeploy
                ? "Deploy the stack from its files to start it."
                : "The stack has no containers on this host."}
            </EmptyState>
          )}
          <div className="mt-6 flex flex-col gap-4">
            {running.map((c) => (
              <ContainerStats
                agentId={agentId}
                stack={stack}
                container={c.name}
                key={c.name}
              />
            ))}
          </div>
        </TabsContent>
      ) : null}
      {shown.updates ? (
        <TabsContent className="pt-4" value="updates">
          <div className="flex flex-col gap-4">
            <StackUpdates
              agentId={agentId}
              canDeploy={canDeploy}
              stack={stack}
            />
            {canDeploy ? <StackHooks agentId={agentId} stack={stack} /> : null}
          </div>
        </TabsContent>
      ) : null}
      {shown.files ? (
        // Kept mounted: unsaved edits and the plan survive a look at the logs.
        <TabsContent
          className="flex flex-col gap-4 pt-4"
          keepMounted
          value="files"
        >
          <StackGit agentId={agentId} stack={stack} />
          <StackEditor agentId={agentId} stack={stack} />
        </TabsContent>
      ) : null}
      {shown.history ? (
        <TabsContent className="pt-4" value="history">
          <StackHistory agentId={agentId} canDeploy={canDeploy} stack={stack} />
        </TabsContent>
      ) : null}
      {shown.backups ? (
        <TabsContent className="pt-4" value="backups">
          <StackBackups agentId={agentId} canDeploy={canDeploy} stack={stack} />
        </TabsContent>
      ) : null}
      {shown.logs ? (
        <TabsContent className="pt-4" value="logs">
          <StreamTab
            all
            containers={containers}
            onPick={(c) => open("logs", c)}
            picked={search.container}
          >
            {(c, picker) => (
              <LogStream
                agentId={agentId}
                stack={stack}
                containers={c === ALL ? containers.map((x) => x.name) : [c]}
                picker={picker}
                title={c === ALL ? "All containers" : c}
              />
            )}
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
            {(c, picker) => (
              <CodeBlock className="h-[60svh] min-h-80 gap-2" size="sm">
                <CodeBlockHeader>
                  {picker ?? (
                    <CodeBlockTitle className="font-mono">
                      <IconTerminal2 />
                      {c}
                    </CodeBlockTitle>
                  )}
                </CodeBlockHeader>
                <Terminal agentId={agentId} container={c} stack={stack} />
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
  const { data: session } = useSuspenseQuery(sessionQuery);
  const allowed = useCan();
  // Without this, a stack outside a member's grants looks like one not deployed yet.
  const grants = session?.actor?.grants;
  if (grants && !grants.includes(`${agentId}/${stack}`)) {
    return (
      <EmptyState
        action={
          <Link className={buttonVariants({ variant: "outline" })} to="/">
            Back to stacks
          </Link>
        }
        title="Stack not found"
      />
    );
  }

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
          {managed ? (
            <StackProposals
              agentId={agentId}
              canDeploy={canDeploy}
              stack={stack}
            />
          ) : null}
          <StackTabs
            agentId={agentId}
            canDeploy={canDeploy}
            canOperate={canOperate}
            containers={containers}
            managed={managed}
            stack={stack}
            updates={info?.updates ?? 0}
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
