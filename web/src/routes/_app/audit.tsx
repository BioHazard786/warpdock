import { IconChevronRight, IconMoodEmpty } from "@tabler/icons-react";
import { useSuspenseQuery } from "@tanstack/react-query";
import { createFileRoute, useHydrated } from "@tanstack/react-router";
import { cn } from "cn";
import { Fragment } from "react";
import type { ReactNode } from "react";

import { EntityAvatar } from "@/components/entity-avatar";
import {
  EmptyState,
  OutcomeLabel,
  PageHeader,
  Section,
} from "@/components/status";
import { Collapsible, CollapsibleTrigger } from "@/components/ui/collapsible";
import { TraceCollapsibleContent } from "@/components/ui/trace";
import { When } from "@/components/when";
import { byDay } from "@/lib/days";
import { auditQuery } from "@/lib/queries";
import type { listAuditFn } from "@/server/functions/admin";

type Entry = Awaited<ReturnType<typeof listAuditFn>>[number];

const display = (value: unknown) => {
  if (Array.isArray(value)) {
    return value.map(String).join(", ") || "none";
  }
  return typeof value === "string" ? value : JSON.stringify(value);
};

const AuditDetails = ({ meta }: { meta: Record<string, unknown> }) => (
  <dl className="grid w-fit grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-xs">
    {Object.entries(meta).map(([key, value]) => (
      <Fragment key={key}>
        <dt className="text-muted-foreground">{key}</dt>
        <dd className="font-mono break-all">{display(value)}</dd>
      </Fragment>
    ))}
  </dl>
);

/** What the entry is about, by name: a host is recorded by its ID, with its name alongside. */
const targetOf = (r: Entry) =>
  r.action.startsWith("agent.") && typeof r.meta?.name === "string"
    ? r.meta.name
    : r.target;

/** How a change ended, when the entry says: a call that threw, or a deploy's outcome. */
const outcomeOf = (r: Entry) => {
  if (r.meta?.error) {
    return "failed";
  }
  return typeof r.meta?.outcome === "string" ? r.meta.outcome : undefined;
};

const ROW =
  "flex w-full items-center gap-3 px-4 py-3 text-left transition-colors";

const RowBody = ({
  entry: r,
  expandable,
}: {
  entry: Entry;
  expandable: boolean;
}) => {
  const actor = r.actor ?? "Deleted user";
  const outcome = outcomeOf(r);
  return (
    <>
      <EntityAvatar className="size-6" name={actor} />
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 leading-6">
        <span className="text-sm font-medium">{actor}</span>
        <code className="bg-muted rounded-md px-1.5 py-0.5 font-mono text-xs">
          {r.action}
        </code>
        <span className="text-muted-foreground min-w-0 truncate text-sm">
          {targetOf(r)}
        </span>
      </span>
      <span className="flex shrink-0 items-center gap-3 text-xs leading-6">
        {outcome ? <OutcomeLabel outcome={outcome} /> : null}
        <span className="text-muted-foreground font-mono tabular-nums">
          <When timeOnly value={r.createdAt} />
        </span>
        <IconChevronRight
          aria-hidden
          className={cn(
            "text-muted-foreground size-3.5 transition-transform group-aria-expanded/row:rotate-90",
            !expandable && "invisible"
          )}
        />
      </span>
    </>
  );
};

/** One change; its recorded details open below it. */
const Row = ({ entry }: { entry: Entry }) => {
  const meta = entry.meta && Object.keys(entry.meta).length ? entry.meta : null;
  return (
    <li className="border-b">
      {meta ? (
        <Collapsible>
          <CollapsibleTrigger
            className={cn(
              ROW,
              "group/row hover:bg-muted/40 focus-visible:ring-ring/50 outline-none focus-visible:ring-3 focus-visible:ring-inset"
            )}
          >
            <RowBody entry={entry} expandable />
          </CollapsibleTrigger>
          <TraceCollapsibleContent className="mt-0 mb-3 ml-13 border-l-0 pr-4 pl-0">
            <AuditDetails meta={meta} />
          </TraceCollapsibleContent>
        </Collapsible>
      ) : (
        <div className={ROW}>
          <RowBody entry={entry} expandable={false} />
        </div>
      )}
    </li>
  );
};

const Day = ({ children, first }: { children: ReactNode; first: Entry }) => (
  <section>
    <h2 className="bg-muted/40 text-muted-foreground border-b px-4 py-2 text-xs">
      <When dateOnly value={first.createdAt} />
    </h2>
    <ol>{children}</ol>
  </section>
);

const AuditPage = () => {
  const { data } = useSuspenseQuery(auditQuery);
  const hydrated = useHydrated();
  const days = byDay(data, (r) => new Date(r.createdAt), hydrated);
  return (
    <>
      <PageHeader
        description="The last 200 changes in this workspace."
        title="Audit log"
      />
      {data.length === 0 ? (
        <EmptyState icon={IconMoodEmpty} title="Nothing recorded yet" />
      ) : (
        <Section aside={`${data.length} total`} title="Activity">
          {/* Hollow: rows sit on the page, one hairline apart; the last one has the frame below it. */}
          <div className="overflow-hidden rounded-xl border [&>section:last-child_li:last-child]:border-b-0">
            {days.map((entries) => (
              <Day first={entries[0] as Entry} key={entries[0]?.id}>
                {entries.map((r) => (
                  <Row entry={r} key={r.id} />
                ))}
              </Day>
            ))}
          </div>
        </Section>
      )}
    </>
  );
};

export const Route = createFileRoute("/_app/audit")({
  loader: ({ context }) => context.queryClient.ensureQueryData(auditQuery),
  head: () => ({ meta: [{ title: "Audit log · Warpdock" }] }),
  component: AuditPage,
});
