import {
  IconAlertTriangle,
  IconArrowBackUp,
  IconHistory,
  IconListDetails,
  IconTerminal,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { cn } from "cn";
import { useState } from "react";

import { DeployOutput } from "@/components/deploy-output";
import { EntityAvatar } from "@/components/entity-avatar";
import { PlanCard } from "@/components/plan-card";
import { EmptyState, OutcomeLabel } from "@/components/status";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { toast } from "@/components/ui/toast";
import { relativeTime } from "@/lib/format";
import { stackHistoryQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { HistoryEntry, Plan } from "@/server/domain/stacks";
import { deployStackFn, planStackFn } from "@/server/functions/stacks";

/** What happened, in the words of the one who did it; an auto-update has nobody behind it. */
const VERB: Record<string, string> = {
  api: "deployed a proposed change to",
  backup: "backed up",
  deploy: "deployed",
  git: "deployed a commit to",
  hook: "deployed, from a hook,",
  restore: "undid a deploy of",
  update: "updated",
};

/** Deploys nobody asked for in person. */
const WHO: Record<string, string> = {
  backup: "The schedule",
  git: "Git",
  hook: "A deploy hook",
  update: "Auto-update",
};

/** The diff sign and colour of a service change, as in the plan. */
const CHANGE: Record<string, { className: string; sign: string }> = {
  added: { className: "text-up-ink", sign: "+" },
  changed: { className: "text-degraded-ink", sign: "~" },
  removed: { className: "text-down-ink", sign: "−" },
};

const Changes = ({ changes }: { changes: HistoryEntry["changes"] }) =>
  changes.length ? (
    <ul aria-label="Service changes" className="contents">
      {changes.map((c) => {
        const mark = CHANGE[c.kind] ?? { className: "", sign: "·" };
        return (
          <li
            className="bg-muted flex items-center gap-1.5 rounded-md px-1.5 py-0.5 font-mono text-xs"
            key={c.service}
            title={c.details?.join("\n") || `${c.service} ${c.kind}`}
          >
            <span aria-hidden className={cn("font-semibold", mark.className)}>
              {mark.sign}
            </span>
            {c.service}
            <span className="sr-only">{c.kind}</span>
          </li>
        );
      })}
    </ul>
  ) : null;

/** Plans and runs the undo of one deploy, or the restore of a backup. */
export const UndoPanel = ({
  agentId,
  entry,
  onDone,
  stack,
}: {
  agentId: string;
  entry: Pick<HistoryEntry, "data" | "id" | "started" | "trigger">;
  onDone: () => void;
  stack: string;
}) => {
  const backup = entry.trigger === "backup";
  const queryClient = useQueryClient();
  const [withData, setWithData] = useState(false);
  const [plan, setPlan] = useState<Plan>();
  const [skipSnapshot, setSkipSnapshot] = useState(false);
  const [watching, setWatching] = useState(0);
  const restore = { data: withData, id: entry.id };
  const makePlan = useStackMutation(async () => {
    setSkipSnapshot(false);
    setPlan(await planStackFn({ data: { agentId, restore, stack } }));
  });
  const undo = useStackMutation(async (planHash: string) => {
    setWatching((n) => n + 1);
    const res = await deployStackFn({
      data: { agentId, planHash, restore, skipSnapshot, stack },
    });
    await Promise.all(
      ["stack-files", "stack-history"].map((key) =>
        queryClient.invalidateQueries({ queryKey: [key, agentId, stack] })
      )
    );
    if (res.outcome !== "deployed") {
      setPlan(undefined);
      toast.add({
        description: res.reason,
        title: `The ${backup ? "restore" : "undo"} failed and was rolled back: nothing changed.`,
        type: "error",
      });
      return;
    }
    toast.add({
      title: withData
        ? `${backup ? "Restored" : "Undone"}, data included.`
        : `${backup ? "Restored" : "Undone"}. The data stays as it was.`,
      type: "success",
    });
    onDone();
  });
  const busy = makePlan.isPending || undo.isPending;
  return (
    <div className="flex flex-col gap-4 rounded-xl border border-dashed p-4">
      <p className="text-muted-foreground text-sm">
        {backup
          ? "Puts back the files as they were at this backup, and the images the stack ran then."
          : "Puts back the files from before this deploy, and the images the stack ran then."}
      </p>
      <Field orientation="horizontal">
        <Checkbox
          checked={withData}
          disabled={busy || !entry.data}
          id={`undo-data-${entry.id}`}
          onCheckedChange={(v) => {
            setWithData(v);
            setPlan(undefined);
          }}
        />
        <div className="flex flex-col gap-1">
          <FieldLabel htmlFor={`undo-data-${entry.id}`}>
            Also put back the data from {relativeTime(new Date(entry.started))}
          </FieldLabel>
          <FieldDescription>
            {entry.data
              ? "Everything written since leaves the live volumes and directories. It is kept in the new snapshot, so this can be undone too."
              : "The host no longer keeps the data from then."}
          </FieldDescription>
        </div>
      </Field>
      <Button
        className="w-fit"
        disabled={busy}
        onClick={() => makePlan.mutate(undefined)}
        variant={plan ? "outline" : "default"}
      >
        {makePlan.isPending ? (
          <Spinner data-icon="inline-start" />
        ) : (
          <IconListDetails data-icon="inline-start" />
        )}
        {backup ? "Plan the restore" : "Plan the undo"}
      </Button>
      {watching > 0 ? (
        <DeployOutput agentId={agentId} key={watching} stack={stack} wait />
      ) : null}
      {plan ? (
        <PlanCard
          backup={backup}
          busy={busy}
          deploying={undo.isPending}
          onDeploy={() => undo.mutate(plan.hash)}
          onSkipSnapshot={setSkipSnapshot}
          plan={plan}
          skipSnapshot={skipSnapshot}
        />
      ) : null}
    </div>
  );
};

/** One deploy on the rail: who did what, how it ended, and what it changed. */
const Entry = ({
  agentId,
  canDeploy,
  entry: e,
  onRead,
  onUndo,
  onUndone,
  reading,
  stack,
  undoing,
}: {
  agentId: string;
  canDeploy: boolean;
  entry: HistoryEntry;
  onRead: () => void;
  onUndo: () => void;
  onUndone: () => void;
  reading: boolean;
  stack: string;
  undoing: boolean;
}) => {
  const who = e.by || (WHO[e.trigger] ?? "Someone");
  return (
    // The rail runs from this avatar down to the next; the last entry has none below it.
    <li className="before:bg-border relative flex gap-4 pb-7 before:absolute before:top-10 before:bottom-2 before:left-4 before:w-px last:pb-0 last:before:hidden">
      <EntityAvatar
        className="size-8 shrink-0"
        kind={e.by ? "user" : "host"}
        name={who}
      />
      <div className="flex min-w-0 flex-1 flex-col gap-2 pt-1">
        <div className="flex items-start justify-between gap-4">
          <p className="min-w-0 text-sm leading-6">
            <span className="font-medium">{who}</span>{" "}
            <span className="text-muted-foreground">
              {VERB[e.trigger] ?? "deployed"}
            </span>{" "}
            <code className="bg-muted rounded-md px-1.5 py-0.5 font-mono text-xs">
              {stack}
            </code>
          </p>
          <span className="shrink-0 pt-1">
            <OutcomeLabel outcome={e.outcome} />
          </span>
        </div>
        {e.commit ? (
          <p className="text-sm">
            <code className="text-muted-foreground mr-2 font-mono text-xs">
              {e.commit.slice(0, 7)}
            </code>
            {e.message}
          </p>
        ) : null}
        <div className="text-muted-foreground flex flex-wrap items-center gap-1.5 text-xs">
          <Changes changes={e.changes} />
          {e.files.map((f) => (
            <span className="rounded-md border px-1.5 py-0.5 font-mono" key={f}>
              {f}
            </span>
          ))}
          <time className="ml-0.5" dateTime={e.finished} title={e.finished}>
            {relativeTime(new Date(e.finished))}
          </time>
        </div>
        {e.outcome === "rolled-back" && e.reason ? (
          <p className="text-muted-foreground text-sm">{e.reason}</p>
        ) : null}
        <div className="-ml-2 flex gap-1">
          {e.outcome === "backed-up" ? null : (
            <Button
              aria-expanded={reading}
              onClick={onRead}
              size="xs"
              variant="ghost"
            >
              <IconTerminal data-icon="inline-start" />
              Output
            </Button>
          )}
          {canDeploy && ["backed-up", "deployed"].includes(e.outcome) ? (
            <Button
              aria-expanded={undoing}
              onClick={onUndo}
              size="xs"
              variant="ghost"
            >
              <IconArrowBackUp data-icon="inline-start" />
              {e.outcome === "backed-up" ? "Restore" : "Undo"}
            </Button>
          ) : null}
        </div>
        {reading ? (
          <DeployOutput agentId={agentId} id={e.id} stack={stack} />
        ) : null}
        {undoing ? (
          <UndoPanel
            agentId={agentId}
            entry={e}
            onDone={onUndone}
            stack={stack}
          />
        ) : null}
      </div>
    </li>
  );
};

/** What the host recorded of a stack's deploys, newest first. Those who may deploy can undo one. */
export const StackHistory = ({
  agentId,
  canDeploy,
  stack,
}: {
  agentId: string;
  canDeploy: boolean;
  stack: string;
}) => {
  const { data, error, isPending } = useQuery(
    stackHistoryQuery(agentId, stack)
  );
  const [undoing, setUndoing] = useState<string>();
  const [reading, setReading] = useState<string>();
  if (isPending) {
    return <Skeleton className="h-48 w-full rounded-xl" />;
  }
  if (!data) {
    return (
      <Alert variant="destructive">
        <IconAlertTriangle />
        <AlertTitle>The history could not be read</AlertTitle>
        <AlertDescription>{error?.message}</AlertDescription>
      </Alert>
    );
  }
  if (data.length === 0) {
    return (
      <EmptyState icon={IconHistory} title="No deploys yet">
        Each deploy is listed here with what it changed, and can be undone.
      </EmptyState>
    );
  }
  return (
    <ol aria-label="Deploys, newest first" className="flex flex-col">
      {data.map((e) => (
        <Entry
          agentId={agentId}
          canDeploy={canDeploy}
          entry={e}
          key={e.id}
          onRead={() => setReading(reading === e.id ? undefined : e.id)}
          onUndo={() => setUndoing(undoing === e.id ? undefined : e.id)}
          reading={reading === e.id}
          stack={stack}
          undoing={undoing === e.id}
          onUndone={() => setUndoing(undefined)}
        />
      ))}
    </ol>
  );
};
