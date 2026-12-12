import {
  IconAlertTriangle,
  IconArrowBackUp,
  IconFileCode,
  IconListDetails,
  IconPlus,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";

import { DeployOutput } from "@/components/deploy-output";
import { IconAction } from "@/components/icon-action";
import { PlanCard } from "@/components/plan-card";
import { StatusDot } from "@/components/status";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockCopyButton,
  CodeBlockHeader,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { toast } from "@/components/ui/toast";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { isFilePath } from "@/lib/file-path";
import {
  deployStatusQuery,
  gitStateQuery,
  stackFilesQuery,
} from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { DeployResult, DeployStatus, Plan } from "@/server/domain/stacks";
import { deployStackFn, planStackFn } from "@/server/functions/stacks";

// In the order the agent looks for them.
const COMPOSE_FILES = [
  "compose.yaml",
  "compose.yml",
  "docker-compose.yaml",
  "docker-compose.yml",
];
const MIN_ROWS = 16;

const DeployAlert = ({ status }: { status: DeployStatus }) => {
  if (status.running) {
    return (
      <Alert>
        <Spinner />
        <AlertTitle>Deploying</AlertTitle>
        <AlertDescription>
          The host finishes, or rolls back, even if you leave this page.
        </AlertDescription>
      </Alert>
    );
  }
  const problem =
    status.error ??
    (status.last?.outcome === "rolled-back" ? status.last.reason : undefined);
  if (!problem) {
    return null;
  }
  return (
    <Alert variant="destructive">
      <IconAlertTriangle />
      <AlertTitle>
        {status.error
          ? "The last deploy failed"
          : "The last deploy was rolled back"}
      </AlertTitle>
      <AlertDescription>{problem}</AlertDescription>
    </Alert>
  );
};

/** The stack's files, the edited ones marked, and a field to add one. */
const FileRail = ({
  current,
  edited,
  names,
  onAdd,
  onPick,
}: {
  current: string;
  edited: Record<string, string>;
  names: string[];
  onAdd: (name: string) => void;
  onPick: (name: string) => void;
}) => {
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const input = e.currentTarget.elements.namedItem(
      "file"
    ) as HTMLInputElement;
    const name = input.value.trim();
    if (!isFilePath(name)) {
      input.setCustomValidity(
        "Use a relative path inside the stack, like conf/app.env"
      );
      input.reportValidity();
      return;
    }
    onAdd(name);
    e.currentTarget.reset();
  };
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <ToggleGroup
        aria-label="Files"
        className="w-full"
        onValueChange={([name]) => name && onPick(name)}
        orientation="vertical"
        size="sm"
        spacing={1}
        value={[current]}
      >
        {names.map((n) => (
          <ToggleGroupItem
            className="justify-start font-mono"
            key={n}
            value={n}
          >
            <IconFileCode />
            <span className="truncate">
              {n.includes("/") ? (
                <span className="text-muted-foreground">
                  {n.slice(0, n.lastIndexOf("/") + 1)}
                </span>
              ) : null}
              {n.slice(n.lastIndexOf("/") + 1)}
            </span>
            {n in edited ? (
              <span className="ml-auto flex items-center">
                <StatusDot status="degraded" />
                <span className="sr-only">edited</span>
              </span>
            ) : null}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
      <form onSubmit={submit}>
        <InputGroup>
          <InputGroupInput
            aria-label="New file name"
            className="font-mono"
            name="file"
            onInput={(e) => e.currentTarget.setCustomValidity("")}
            placeholder=".env or conf/app.env"
            required
          />
          <InputGroupAddon align="inline-end">
            <InputGroupButton
              aria-label="Add file"
              size="icon-xs"
              type="submit"
            >
              <IconPlus />
            </InputGroupButton>
          </InputGroupAddon>
        </InputGroup>
      </form>
    </div>
  );
};

/** A plain text editor with line numbers. Lines do not wrap, so each number stays with its line. */
const CodeEditor = ({
  disabled,
  isEdited,
  name,
  onChange,
  onRevert,
  value,
}: {
  disabled: boolean;
  isEdited: boolean;
  name: string;
  onChange: (value: string) => void;
  onRevert: () => void;
  value: string;
}) => {
  const lines = value.split("\n").length;
  return (
    <CodeBlock
      className="has-[textarea:focus-visible]:ring-ring/50 has-[textarea:focus-visible]:ring-3"
      size="sm"
    >
      <CodeBlockHeader className="pb-2">
        <CodeBlockTitle className="font-mono">
          <IconFileCode />
          {name}
        </CodeBlockTitle>
        <CodeBlockActions>
          {isEdited ? (
            <IconAction
              disabled={disabled}
              label="Discard changes"
              onClick={onRevert}
              size="icon-xs"
            >
              <IconArrowBackUp />
            </IconAction>
          ) : null}
          <CodeBlockCopyButton value={value} />
        </CodeBlockActions>
      </CodeBlockHeader>
      <div className="flex max-h-[60svh] scrollbar-thin gap-3 overflow-auto px-3 pb-3 font-mono text-xs leading-5">
        <pre
          aria-hidden
          className="text-muted-foreground min-w-6 shrink-0 text-end select-none"
        >
          {Array.from({ length: lines }, (_, i) => i + 1).join("\n")}
        </pre>
        <textarea
          aria-label={name}
          className="min-w-0 flex-1 resize-none scrollbar-thin bg-transparent outline-none disabled:cursor-not-allowed disabled:opacity-60"
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          rows={Math.max(lines, MIN_ROWS)}
          spellCheck={false}
          value={value}
          wrap="off"
        />
      </div>
    </CodeBlock>
  );
};

/** The output of the deploys started here, or of one already running (from elsewhere, or before a reload). */
const Watched = ({
  agentId,
  running,
  stack,
  watching,
}: {
  agentId: string;
  running: boolean;
  stack: string;
  watching: number;
}) =>
  watching > 0 || running ? (
    <DeployOutput agentId={agentId} key={watching} stack={stack} wait />
  ) : null;

const deployToast = (res: DeployResult, skipSnapshot: boolean) =>
  res.outcome === "deployed"
    ? { title: "Deployed.", type: "success" }
    : {
        description: res.reason,
        title: skipSnapshot
          ? "Rolled back: the previous version is back, its data was not touched."
          : "Rolled back: the previous version and its data are back.",
        type: "error",
      };

/** Edit files, then plan; deploy sends the plan's hash so the host refuses if anything changed since. */
/** The files Git owns in a Git stack: read-only here, a push changes them. */
const useTracked = (agentId: string, stack: string) => {
  const { data } = useQuery(gitStateQuery(agentId, stack));
  return new Set(data?.tracked);
};

const GitNote = ({ name, tracked }: { name: string; tracked: Set<string> }) =>
  tracked.has(name) ? (
    <p className="text-muted-foreground text-sm">
      {name} comes from Git: push to change it.
    </p>
  ) : null;

export const StackEditor = ({
  agentId,
  stack,
}: {
  agentId: string;
  stack: string;
}) => {
  const {
    data: saved,
    error,
    isPending,
  } = useQuery(stackFilesQuery(agentId, stack));
  const { data: status } = useQuery(deployStatusQuery(agentId, stack));
  const tracked = useTracked(agentId, stack);
  const queryClient = useQueryClient();
  // Only the files edited here: the rest may change on the host meanwhile and must not be reverted.
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [picked, setPicked] = useState<string>();
  const [plan, setPlan] = useState<Plan>();
  const [skipSnapshot, setSkipSnapshot] = useState(false);
  // Counts the deploys watched from here; each gets a fresh output view.
  const [watching, setWatching] = useState(0);
  const files = { ...saved, ...draft };
  const compose = COMPOSE_FILES.find((n) => n in files) ?? COMPOSE_FILES[0];
  const names = Object.keys({ [compose]: "", ...files }).toSorted();
  const current = picked && names.includes(picked) ? picked : compose;
  const isDirty = Object.keys(draft).length > 0;
  const changed = isDirty ? draft : undefined;

  const discard = (name: string) => {
    setDraft(
      Object.fromEntries(Object.entries(draft).filter(([n]) => n !== name))
    );
    setPlan(undefined);
  };
  const edit = (name: string, content: string) => {
    if (content === saved?.[name]) {
      discard(name);
      return;
    }
    setDraft({ ...draft, [name]: content });
    setPlan(undefined);
  };
  const makePlan = useStackMutation(async () => {
    setSkipSnapshot(false);
    setPlan(await planStackFn({ data: { agentId, files: changed, stack } }));
  });
  const deploy = useStackMutation(async (planHash: string) => {
    setWatching((n) => n + 1);
    const res = await deployStackFn({
      data: { agentId, files: changed, planHash, skipSnapshot, stack },
    });
    setPlan(undefined);
    if (res.outcome === "deployed") {
      // Kept after a rollback, to fix and try again.
      setDraft({});
    }
    // What runs is read before the toast, so the header never says "Not deployed" under "Deployed.".
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ["stacks"] }),
      queryClient.invalidateQueries({
        queryKey: ["stack-files", agentId, stack],
      }),
    ]);
    toast.add(deployToast(res, skipSnapshot));
  });

  // A deploy started elsewhere, or before a reload, has finished: show what it left.
  const running = status?.running ?? false;
  const wasRunning = useRef(false);
  useEffect(() => {
    if (wasRunning.current && !running) {
      queryClient.invalidateQueries({ queryKey: ["stacks"] });
      queryClient.invalidateQueries({
        queryKey: ["stack-files", agentId, stack],
      });
    }
    wasRunning.current = running;
  }, [running, queryClient, agentId, stack]);

  if (isPending) {
    return <Skeleton className="h-96 w-full rounded-xl" />;
  }
  if (!saved) {
    // Never an empty editor: deploying from it would overwrite the files it failed to read.
    return (
      <Alert variant="destructive">
        <IconAlertTriangle />
        <AlertTitle>The stack&apos;s files could not be read</AlertTitle>
        <AlertDescription>{error?.message}</AlertDescription>
      </Alert>
    );
  }
  const busy = makePlan.isPending || deploy.isPending || running;
  const count = Object.keys(draft).length;
  return (
    <div className="flex flex-col gap-4">
      {status ? <DeployAlert status={status} /> : null}
      <div className="grid gap-4 md:grid-cols-[11rem_minmax(0,1fr)]">
        <FileRail
          current={current}
          edited={draft}
          names={names}
          onAdd={(name) => {
            edit(name, files[name] ?? "");
            setPicked(name);
          }}
          onPick={setPicked}
        />
        <div className="flex min-w-0 flex-col gap-4">
          <GitNote name={current} tracked={tracked} />
          <CodeEditor
            disabled={busy || tracked.has(current)}
            isEdited={current in draft}
            name={current}
            onChange={(value) => edit(current, value)}
            onRevert={() => discard(current)}
            value={files[current] ?? ""}
          />
          <div className="flex flex-wrap items-center justify-between gap-3">
            <span className="text-muted-foreground text-sm">
              {isDirty
                ? `${count} unsaved ${count === 1 ? "file" : "files"}`
                : "Plan to see whether what runs matches these files."}
            </span>
            <Button
              disabled={busy}
              onClick={() => makePlan.mutate(undefined)}
              variant={plan ? "outline" : "default"}
            >
              {makePlan.isPending ? (
                <Spinner data-icon="inline-start" />
              ) : (
                <IconListDetails data-icon="inline-start" />
              )}
              Plan
            </Button>
          </div>
          <Watched
            agentId={agentId}
            running={running}
            stack={stack}
            watching={watching}
          />
          {plan ? (
            <PlanCard
              busy={busy}
              deploying={deploy.isPending}
              onDeploy={() => deploy.mutate(plan.hash)}
              onSkipSnapshot={setSkipSnapshot}
              plan={plan}
              skipSnapshot={skipSnapshot}
            />
          ) : null}
        </div>
      </div>
    </div>
  );
};
