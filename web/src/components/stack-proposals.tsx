import {
  IconGitCommit,
  IconKey,
  IconListDetails,
  IconRefreshDot,
  IconX,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { ConfirmAction } from "@/components/confirm-action";
import { DeployOutput } from "@/components/deploy-output";
import { PlanCard } from "@/components/plan-card";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  CodeBlock,
  CodeBlockContent,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { toast } from "@/components/ui/toast";
import { relativeTime } from "@/lib/format";
import { lineDiff } from "@/lib/line-diff";
import type { DiffLine } from "@/lib/line-diff";
import { proposalQuery, proposalsQuery, stackFilesQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { Plan, Proposal, ProposalDetail } from "@/server/domain/stacks";
import {
  deployStackFn,
  planStackFn,
  rejectProposalFn,
} from "@/server/functions/stacks";

// Unchanged lines kept around each change; longer unchanged runs fold into one line.
const CONTEXT = 3;

/** A line with an identity: its number in the old file, or in the new one for an added line. */
type Shown = (DiffLine | { kind: "fold"; text: string }) & { id: string };

const numbered = (diff: DiffLine[]): Shown[] => {
  let before = 0;
  let after = 0;
  return diff.map((l) => {
    before += l.kind === "add" ? 0 : 1;
    after += l.kind === "del" ? 0 : 1;
    return { ...l, id: l.kind === "add" ? `+${after}` : `${before}` };
  });
};

const fold = (diff: Shown[]): Shown[] => {
  const out: Shown[] = [];
  let run: Shown[] = [];
  // Keep CONTEXT unchanged lines after the previous change and before the next one.
  const flush = (atEnd: boolean) => {
    const head = out.length === 0 ? 0 : CONTEXT;
    const tail = atEnd ? 0 : CONTEXT;
    if (run.length <= head + tail + 1) {
      out.push(...run);
    } else {
      out.push(
        ...run.slice(0, head),
        {
          id: `fold${run[head].id}`,
          kind: "fold",
          text: `⋯ ${run.length - head - tail} unchanged lines`,
        },
        ...run.slice(run.length - tail)
      );
    }
    run = [];
  };
  for (const l of diff) {
    if (l.kind === "same") {
      run.push(l);
    } else {
      flush(false);
      out.push(l);
    }
  }
  flush(true);
  return out;
};

const VARIANT = {
  add: "added",
  del: "removed",
  fold: "highlighted",
  same: "default",
} as const;

const FileDiff = ({
  after,
  before,
  name,
}: {
  after: string;
  before: string;
  name: string;
}) => (
  <CodeBlock className="max-h-96" size="sm">
    <CodeBlockHeader className="pb-2">
      <CodeBlockTitle className="font-mono">{name}</CodeBlockTitle>
    </CodeBlockHeader>
    <CodeBlockContent>
      {fold(numbered(lineDiff(before, after))).map((l) => (
        <CodeBlockLine key={l.id} variant={VARIANT[l.kind]}>
          {l.kind === "fold" ? (
            <span className="text-muted-foreground">{l.text}</span>
          ) : (
            l.text
          )}
        </CodeBlockLine>
      ))}
    </CodeBlockContent>
  </CodeBlock>
);

const title = (p: Proposal) => {
  if (p.source === "api") {
    return "A change from an API key is waiting for approval";
  }
  if (p.source === "hook") {
    return "A deploy hook pulled new images, waiting for approval";
  }
  // Clients are not told which commit.
  return `${p.commit ? `Commit ${p.commit.slice(0, 7)}` : "A change"} is waiting for approval`;
};

const ICONS = { api: IconKey, git: IconGitCommit, hook: IconRefreshDot };

/** Each file the proposal changes, as a diff against what the stack has now. */
const ProposalFiles = ({
  current,
  detail,
}: {
  current: Record<string, string>;
  detail: ProposalDetail;
}) => {
  const { files } = detail;
  const changed = Object.keys(files)
    .filter((n) => files[n] !== current[n])
    .toSorted();
  return (
    <>
      {changed.map((n) => (
        <FileDiff after={files[n]} before={current[n] ?? ""} key={n} name={n} />
      ))}
      {detail.deletes?.map((n) => (
        <FileDiff after="" before={current[n] ?? ""} key={n} name={n} />
      ))}
      {detail.binary?.length ? (
        <p className="text-muted-foreground text-sm">
          Also writes {detail.binary.join(", ")} (not text, not shown).
        </p>
      ) : null}
      {changed.length === 0 && !detail.deletes?.length ? (
        <p className="text-muted-foreground text-sm">
          No file changes: deploying it runs the images the host pulled.
        </p>
      ) : null}
    </>
  );
};

/** What would change, the plan, and Deploy or Reject. */
const Review = ({
  agentId,
  onDone,
  proposal,
  stack,
}: {
  agentId: string;
  onDone: () => void;
  proposal: Proposal;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const detail = useQuery(proposalQuery(agentId, stack, proposal.id));
  const current = useQuery(stackFilesQuery(agentId, stack));
  const [plan, setPlan] = useState<Plan>();
  const [skipSnapshot, setSkipSnapshot] = useState(false);
  const [watching, setWatching] = useState(0);
  const refresh = () =>
    Promise.all(
      ["stack-files", "stack-history", "proposals", "git"].map((key) =>
        queryClient.invalidateQueries({ queryKey: [key, agentId, stack] })
      )
    ).then(() => queryClient.invalidateQueries({ queryKey: ["stacks"] }));
  const makePlan = useStackMutation(async () => {
    setSkipSnapshot(false);
    setPlan(
      await planStackFn({ data: { agentId, proposal: proposal.id, stack } })
    );
  });
  const deploy = useStackMutation(async (planHash: string) => {
    setWatching((n) => n + 1);
    const res = await deployStackFn({
      data: { agentId, planHash, proposal: proposal.id, skipSnapshot, stack },
    });
    await refresh();
    if (res.outcome !== "deployed") {
      setPlan(undefined);
      toast.add({
        description: res.reason,
        title: "The deploy failed and was rolled back: nothing changed.",
        type: "error",
      });
      return;
    }
    toast.add({ title: "Deployed.", type: "success" });
    onDone();
  });
  const reject = useStackMutation(async () => {
    await rejectProposalFn({ data: { agentId, id: proposal.id, stack } });
    await refresh();
    toast.add({ title: "Rejected. Nothing changed.", type: "success" });
    onDone();
  });
  const busy = makePlan.isPending || deploy.isPending || reject.isPending;

  if (detail.isPending || current.isPending) {
    return <Skeleton className="h-40" />;
  }
  if (detail.error || current.error) {
    return (
      <Alert variant="destructive">
        <AlertTitle>
          {(detail.error ?? current.error)?.message ?? "Could not load it"}
        </AlertTitle>
      </Alert>
    );
  }
  return (
    <div className="flex flex-col gap-4 rounded-xl border border-dashed p-4">
      <ProposalFiles current={current.data} detail={detail.data} />
      <div className="flex flex-wrap gap-2">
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
          Plan it
        </Button>
        <ConfirmAction
          confirmLabel="Reject"
          description="The host forgets it. A newer commit or hook makes a new one."
          disabled={busy}
          onConfirm={() => reject.mutate(undefined)}
          title="Reject this proposal?"
          variant="outline"
        >
          {reject.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <IconX data-icon="inline-start" />
          )}
          Reject
        </ConfirmAction>
      </div>
      {watching > 0 ? (
        <DeployOutput agentId={agentId} key={watching} stack={stack} wait />
      ) : null}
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
  );
};

/** Proposals waiting on the host: a pushed commit or a hook's new images, for a human to approve. */
export const StackProposals = ({
  agentId,
  canDeploy,
  stack,
}: {
  agentId: string;
  canDeploy: boolean;
  stack: string;
}) => {
  const { data } = useQuery(proposalsQuery(agentId, stack));
  const [open, setOpen] = useState<string>();
  if (!data?.length) {
    return null;
  }
  return (
    <div className="mb-4 flex flex-col gap-3">
      {data.map((p) => {
        const Icon = ICONS[p.source];
        return (
          <div className="flex flex-col gap-3" key={p.id}>
            <Alert>
              <Icon />
              <AlertTitle>{title(p)}</AlertTitle>
              <AlertDescription className="flex flex-col items-start gap-0.5">
                {p.message ? (
                  <span className="font-medium">{p.message}</span>
                ) : null}
                <span>
                  {p.author ? `${p.author}, ` : ""}
                  {relativeTime(new Date(p.created))}
                </span>
                {p.outcome === "rolled-back" ? (
                  <span>Its last deploy was rolled back: {p.reason}</span>
                ) : null}
                {canDeploy ? (
                  <Button
                    aria-expanded={open === p.id}
                    className="mt-1 w-fit"
                    onClick={() => setOpen(open === p.id ? undefined : p.id)}
                    size="sm"
                    variant="outline"
                  >
                    {open === p.id ? "Close" : "Review"}
                  </Button>
                ) : null}
              </AlertDescription>
            </Alert>
            {open === p.id ? (
              <Review
                agentId={agentId}
                onDone={() => setOpen(undefined)}
                proposal={p}
                stack={stack}
              />
            ) : null}
          </div>
        );
      })}
    </div>
  );
};
