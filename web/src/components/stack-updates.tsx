import {
  IconAlertTriangle,
  IconArrowRight,
  IconDownload,
  IconListDetails,
  IconRefresh,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import type { FormEvent } from "react";

import { DeployOutput } from "@/components/deploy-output";
import { PlanCard } from "@/components/plan-card";
import { SimpleSelect } from "@/components/simple-select";
import { LabeledField, SubmitButton } from "@/components/status";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { When } from "@/components/when";
import { stackUpdatesQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { Plan, UpdatePolicy, Updates } from "@/server/domain/stacks";
import {
  checkUpdatesFn,
  deployStackFn,
  planStackFn,
  pullUpdatesFn,
  setUpdatePolicyFn,
} from "@/server/functions/stacks";

const short = (digest: string) => digest.replace("sha256:", "").slice(0, 12);

const AGES = [
  { label: "As soon as they are seen", value: "0h" },
  { label: "After 1 day", value: "24h" },
  { label: "After 3 days", value: "72h" },
  { label: "After 1 week", value: "168h" },
];

const AutoUpdate = ({
  agentId,
  saved,
  stack,
}: {
  agentId: string;
  saved: UpdatePolicy;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  // The caller keys this form by the saved policy, so the copy never goes stale.
  // oxlint-disable-next-line react-doctor/no-derived-useState
  const [policy, setPolicy] = useState(saved);
  const save = useStackMutation(async () => {
    await setUpdatePolicyFn({ data: { agentId, policy, stack } });
    await queryClient.invalidateQueries({
      queryKey: ["stack-updates", agentId, stack],
    });
    toast.add({ title: "Saved on the host.", type: "success" });
  });
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    save.mutate(undefined);
  };
  const ages = AGES.some((a) => a.value === policy.minAge)
    ? AGES
    : [...AGES, { label: policy.minAge, value: policy.minAge }];
  return (
    <Card>
      <CardHeader>
        <CardTitle>Auto-update</CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field orientation="horizontal">
              <Switch
                checked={policy.auto}
                id="u-auto"
                onCheckedChange={(auto) => setPolicy({ ...policy, auto })}
              />
              <FieldLabel htmlFor="u-auto">
                Install new images by itself, once a day, with the usual
                snapshot and rollback
              </FieldLabel>
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
              <LabeledField
                hint="UTC. Services with data stop while it is copied."
                htmlFor="u-window"
                label="Window"
              >
                <Input
                  className="font-mono"
                  id="u-window"
                  onChange={(e) =>
                    setPolicy({ ...policy, window: e.target.value })
                  }
                  pattern="\d{2}:\d{2}-\d{2}:\d{2}"
                  placeholder="03:00-05:00"
                  required
                  value={policy.window}
                />
              </LabeledField>
              <LabeledField
                hint="Counted from when this host first saw the image"
                htmlFor="u-age"
                label="Which images"
              >
                <SimpleSelect
                  id="u-age"
                  onChange={(minAge) => setPolicy({ ...policy, minAge })}
                  options={ages}
                  value={policy.minAge}
                />
              </LabeledField>
            </div>
            <Field orientation="horizontal">
              <SubmitButton busy={save.isPending}>Save</SubmitButton>
            </Field>
          </FieldGroup>
        </form>
      </CardContent>
    </Card>
  );
};

const Found = ({ state }: { state: Updates }) =>
  state.updates.length === 0 ? (
    <p className="text-muted-foreground text-sm">
      No newer images found under the tags this stack uses.
    </p>
  ) : (
    <ul className="divide-y overflow-hidden rounded-xl border">
      {state.updates.map((u) => (
        <li
          className="flex flex-col gap-3 px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
          key={u.service}
        >
          <div className="flex min-w-0 flex-col gap-1">
            <p className="flex items-center gap-2 text-sm font-medium">
              {u.service}
              {u.held ? <Badge variant="destructive">held</Badge> : null}
            </p>
            <p className="text-muted-foreground truncate font-mono text-xs">
              {u.image}
            </p>
            <p className="text-muted-foreground text-xs">
              {u.held
                ? "It was rolled back or undone, so auto-update leaves it out. "
                : null}
              First seen <When value={new Date(u.since)} />
            </p>
          </div>
          <p className="flex shrink-0 items-center gap-2 font-mono text-xs">
            <span className="text-muted-foreground decoration-muted-foreground/60 line-through">
              {short(u.current) || "unknown"}
            </span>
            <IconArrowRight
              aria-label="becomes"
              className="text-muted-foreground size-3.5"
            />
            <span className="bg-up/10 text-up-ink rounded-md px-1.5 py-0.5">
              {short(u.latest)}
            </span>
          </p>
        </li>
      ))}
    </ul>
  );

/** Pulls the new images (nothing restarts), then plans and deploys like any change. */
const Apply = ({
  agentId,
  services,
  stack,
}: {
  agentId: string;
  services: string[];
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const [plan, setPlan] = useState<Plan>();
  const [skipSnapshot, setSkipSnapshot] = useState(false);
  const [watching, setWatching] = useState(0);
  const refresh = () =>
    Promise.all(
      ["stack-updates", "stack-history"].map((key) =>
        queryClient.invalidateQueries({ queryKey: [key, agentId, stack] })
      )
    );
  const prepare = useStackMutation(async (pull: boolean) => {
    if (pull) {
      await pullUpdatesFn({ data: { agentId, services, stack } });
      await refresh();
    }
    setSkipSnapshot(false);
    setPlan(await planStackFn({ data: { agentId, stack } }));
  });
  const deploy = useStackMutation(async (planHash: string) => {
    setWatching((n) => n + 1);
    const res = await deployStackFn({
      data: { agentId, planHash, skipSnapshot, stack },
    });
    setPlan(undefined);
    await refresh();
    toast.add(
      res.outcome === "deployed"
        ? { title: "Updated.", type: "success" }
        : { description: res.reason, title: "Rolled back.", type: "error" }
    );
  });
  const busy = prepare.isPending || deploy.isPending;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap gap-3">
        {services.length > 0 ? (
          <Button disabled={busy} onClick={() => prepare.mutate(true)}>
            {prepare.isPending ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconDownload data-icon="inline-start" />
            )}
            Pull and plan the update
          </Button>
        ) : null}
        <Button
          disabled={busy}
          onClick={() => prepare.mutate(false)}
          variant="outline"
        >
          <IconListDetails data-icon="inline-start" />
          Plan what is already pulled
        </Button>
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

/** Newer images under the stack's tags, and how the host installs them. */
export const StackUpdates = ({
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
    stackUpdatesQuery(agentId, stack)
  );
  const check = useStackMutation(async () => {
    const found = await checkUpdatesFn({ data: { agentId, stack } });
    queryClient.setQueryData(["stack-updates", agentId, stack], found);
  });
  if (isPending) {
    return <Skeleton className="h-48 w-full rounded-xl" />;
  }
  if (!data) {
    return (
      <Alert variant="destructive">
        <IconAlertTriangle />
        <AlertTitle>The update state could not be read</AlertTitle>
        <AlertDescription>{error?.message}</AlertDescription>
      </Alert>
    );
  }
  const checked = !data.checked.startsWith("0001");
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-muted-foreground text-sm">
          {checked ? (
            <>
              Checked <When value={new Date(data.checked)} />
            </>
          ) : (
            "Not checked yet; the host checks about once a day."
          )}
        </span>
        {canDeploy ? (
          <Button
            disabled={check.isPending}
            onClick={() => check.mutate(undefined)}
            variant="outline"
          >
            {check.isPending ? (
              <Spinner data-icon="inline-start" />
            ) : (
              <IconRefresh data-icon="inline-start" />
            )}
            Check now
          </Button>
        ) : null}
      </div>
      {data.error ? (
        <Alert variant="destructive">
          <IconAlertTriangle />
          <AlertTitle>The last check failed</AlertTitle>
          <AlertDescription>{data.error}</AlertDescription>
        </Alert>
      ) : null}
      {checked || data.updates.length ? <Found state={data} /> : null}
      {canDeploy ? (
        <>
          <Apply
            agentId={agentId}
            services={data.updates.map((u) => u.service)}
            stack={stack}
          />
          {/* Keyed: a policy saved elsewhere replaces what the form holds. */}
          <AutoUpdate
            agentId={agentId}
            key={JSON.stringify(data.policy)}
            saved={data.policy}
            stack={stack}
          />
          {data.last ? (
            <p className="text-muted-foreground text-sm">
              Last auto-update <When value={new Date(data.last.at)} />:{" "}
              {data.last.outcome}
              {data.last.detail ? ` (${data.last.detail})` : ""}
            </p>
          ) : null}
        </>
      ) : null}
    </div>
  );
};
