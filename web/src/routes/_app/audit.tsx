import { IconMoodEmpty } from "@tabler/icons-react";
import { useSuspenseQuery } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { Fragment } from "react";

import { EntityAvatar } from "@/components/entity-avatar";
import { EmptyState, PageHeader, Section } from "@/components/status";
import {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "@/components/ui/trace";
import { When } from "@/components/when";
import { auditQuery } from "@/lib/queries";

const display = (value: unknown) => {
  if (Array.isArray(value)) {
    return value.map(String).join(", ") || "none";
  }
  return typeof value === "string" ? value : JSON.stringify(value);
};

const AuditDetails = ({ meta }: { meta: Record<string, unknown> | null }) =>
  meta ? (
    <dl className="grid w-fit grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-xs">
      {Object.entries(meta).map(([key, value]) => (
        <Fragment key={key}>
          <dt className="text-muted-foreground">{key}</dt>
          <dd className="font-medium break-words">{display(value)}</dd>
        </Fragment>
      ))}
    </dl>
  ) : (
    <p className="text-muted-foreground text-xs">No details recorded.</p>
  );

const AuditPage = () => {
  const { data } = useSuspenseQuery(auditQuery);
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
          <Trace>
            {data.map((r) => (
              <TraceCollapsible key={r.id}>
                <TraceCollapsibleTrigger>
                  <TraceLine>
                    <TraceIcon>
                      <EntityAvatar
                        className="size-4"
                        name={r.actor ?? "deleted user"}
                      />
                    </TraceIcon>
                    <TraceTitle>
                      <span className="text-foreground">
                        {r.actor ?? "deleted user"}
                      </span>{" "}
                      <span className="font-mono text-xs">
                        {r.action} {r.target}
                      </span>
                    </TraceTitle>
                    <TraceDescription>
                      <When value={r.createdAt} />
                    </TraceDescription>
                  </TraceLine>
                </TraceCollapsibleTrigger>
                <TraceCollapsibleContent>
                  <div className="py-1 pl-6">
                    <AuditDetails meta={r.meta} />
                  </div>
                </TraceCollapsibleContent>
              </TraceCollapsible>
            ))}
          </Trace>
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
