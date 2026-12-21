import { IconRocket, IconShieldX } from "@tabler/icons-react";
import { Fragment } from "react";
import type { ReactNode } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import {
  CodeBlock,
  CodeBlockContent,
  CodeBlockLine,
} from "@/components/ui/code-block";
import { Field, FieldLabel } from "@/components/ui/field";
import { Spinner } from "@/components/ui/spinner";
import { formatBytes } from "@/lib/format";
import type { Plan } from "@/server/domain/stacks";

const LINE = {
  added: "added",
  changed: "highlighted",
  removed: "removed",
} as const;

const lineVariant = (kind: string) =>
  kind in LINE ? LINE[kind as keyof typeof LINE] : "default";

const Violations = ({
  violations,
}: {
  violations: NonNullable<Plan["violations"]>;
}) => (
  <Alert variant="destructive">
    <IconShieldX />
    <AlertTitle>The host&apos;s policy refuses this</AlertTitle>
    <AlertDescription>
      <ul className="list-disc pl-4">
        {violations.map((v) => (
          <li key={`${v.service}/${v.rule}/${v.detail}`}>
            {v.service ? <b>{v.service}: </b> : null}
            {v.detail}
            {v.allow ? (
              <>
                . Allow it in policy.yaml with <code>{v.allow}</code>
              </>
            ) : null}
          </li>
        ))}
      </ul>
    </AlertDescription>
  </Alert>
);

const Changes = ({ changes }: { changes: Plan["changes"] }) => (
  <CodeBlock size="sm">
    <CodeBlockContent>
      {changes.map((c) => (
        <Fragment key={c.service}>
          <CodeBlockLine className="pl-5!" variant={lineVariant(c.kind)}>
            {c.service} <span className="text-muted-foreground">{c.kind}</span>
          </CodeBlockLine>
          {c.details?.map((d) => (
            <CodeBlockLine className="text-muted-foreground pl-9!" key={d}>
              {d}
            </CodeBlockLine>
          ))}
        </Fragment>
      ))}
    </CodeBlockContent>
  </CodeBlock>
);

const Fact = ({ children, label }: { children: ReactNode; label: string }) => (
  <>
    <dt className="text-muted-foreground">{label}</dt>
    <dd className="flex flex-wrap items-center gap-1.5">{children}</dd>
  </>
);

const badges = (names: string[]) =>
  names.map((n) => (
    <Badge key={n} variant="secondary">
      {n}
    </Badge>
  ));

const summary = (plan: Plan, backup: boolean) => {
  if (plan.restore && backup) {
    return plan.restore.data
      ? "Back to the files, images and data as they were at this backup. Nothing has changed yet."
      : "Back to the files and images from this backup; the data stays as it is. Nothing has changed yet.";
  }
  if (plan.restore) {
    return plan.restore.data
      ? "Back to the files, images and data from before that deploy. Nothing has changed yet."
      : "Back to the files and images from before that deploy; the data stays as it is. Nothing has changed yet.";
  }
  if (plan.drift) {
    return "What runs no longer matches these files. A deploy fixes that.";
  }
  return plan.changes.length === 0
    ? "No service changes."
    : "What a deploy would do. Nothing has changed yet.";
};

const Verdict = ({ plan }: { plan: Plan }) =>
  plan.violations?.length ? (
    <Badge variant="destructive">Blocked</Badge>
  ) : (
    <Badge variant="outline">Ready</Badge>
  );

/** Whether the deploy snapshots the data first: always for an undo with data, else the user's call. */
const SnapshotChoice = ({
  busy,
  onSkipSnapshot,
  plan,
  skipSnapshot,
}: {
  busy: boolean;
  onSkipSnapshot: (skip: boolean) => void;
  plan: Plan;
  skipSnapshot: boolean;
}) => {
  if (plan.restore?.data) {
    return (
      <span className="text-muted-foreground">
        What the data holds now is snapshotted first, so this can be undone too.
      </span>
    );
  }
  if (!plan.snapshot.mounts?.length) {
    return <span className="text-muted-foreground">No data to snapshot.</span>;
  }
  return (
    <Field className="w-fit" orientation="horizontal">
      <Checkbox
        checked={skipSnapshot}
        disabled={busy}
        id="skip-snapshot"
        onCheckedChange={onSkipSnapshot}
      />
      <FieldLabel htmlFor="skip-snapshot">
        Skip the data snapshot (a rollback then restores files and images only)
      </FieldLabel>
    </Field>
  );
};

/** What a deploy would do, and the button that does it. */
export const PlanCard = ({
  backup = false,
  busy,
  deploying,
  onDeploy,
  onSkipSnapshot,
  plan,
  skipSnapshot,
}: {
  /** The restore is of a backup, not the undo of a deploy. */
  backup?: boolean;
  busy: boolean;
  deploying: boolean;
  onDeploy: () => void;
  onSkipSnapshot: (skip: boolean) => void;
  plan: Plan;
  skipSnapshot: boolean;
}) => {
  const { mounts, skipped, stop, bytes, freeBytes } = plan.snapshot;
  const isBlocked = Boolean(plan.violations?.length);
  const hasFacts = [plan.recreate, plan.remove, mounts, skipped].some(
    (l) => l?.length
  );
  return (
    <Card>
      <CardHeader>
        <CardTitle>Plan</CardTitle>
        <CardDescription>{summary(plan, backup)}</CardDescription>
        <CardAction>
          <Verdict plan={plan} />
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4 empty:hidden">
        {plan.violations?.length ? (
          <Violations violations={plan.violations} />
        ) : null}
        {plan.changes.length ? <Changes changes={plan.changes} /> : null}
        {hasFacts ? (
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2">
            {plan.recreate?.length ? (
              <Fact label="New containers">{badges(plan.recreate)}</Fact>
            ) : null}
            {plan.remove?.length ? (
              <Fact label="Removes">{badges(plan.remove)}</Fact>
            ) : null}
            {mounts?.length ? (
              <Fact label="Snapshot">
                {mounts.length} {mounts.length === 1 ? "mount" : "mounts"},{" "}
                {formatBytes(bytes)}
                <span className="text-muted-foreground">
                  ({formatBytes(freeBytes)} free)
                </span>
              </Fact>
            ) : null}
            {skipped?.length ? (
              <Fact label="Not snapshotted">
                <ul className="flex flex-col gap-1">
                  {skipped.map((s) => (
                    <li key={s.path}>
                      <span className="font-mono break-all">{s.path}</span>
                      <span className="text-muted-foreground">
                        {" "}
                        stays as it is: {s.reason}
                      </span>
                    </li>
                  ))}
                </ul>
              </Fact>
            ) : null}
            {mounts?.length && stop?.length ? (
              <Fact label="Stops meanwhile">{badges(stop)}</Fact>
            ) : null}
          </dl>
        ) : null}
      </CardContent>
      {isBlocked ? null : (
        <CardFooter className="flex-wrap justify-between gap-3">
          <SnapshotChoice
            busy={busy}
            onSkipSnapshot={onSkipSnapshot}
            plan={plan}
            skipSnapshot={skipSnapshot}
          />
          <Button className="ml-auto" disabled={busy} onClick={onDeploy}>
            {deploying ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconRocket data-icon="inline-start" />
            )}
            {plan.restore ? (backup ? "Restore now" : "Undo") : "Deploy"}
          </Button>
        </CardFooter>
      )}
    </Card>
  );
};
