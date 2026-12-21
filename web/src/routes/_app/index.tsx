import {
  IconArchive,
  IconDownload,
  IconGitPullRequest,
  IconLock,
  IconMoodEmpty,
  IconMoodSad,
  IconPlus,
  IconServer2,
} from "@tabler/icons-react";
import { useSuspenseQuery } from "@tanstack/react-query";
import { Link, createFileRoute, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import type { FormEvent } from "react";

import { SimpleSelect } from "@/components/simple-select";
import {
  EmptyState,
  LabeledField,
  PageHeader,
  Section,
  StatusDot,
} from "@/components/status";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { stackStatus } from "@/lib/format";
import { sessionQuery, stacksQuery } from "@/lib/queries";
import { useCan } from "@/lib/use-actor";
import { grantKey } from "@/server/domain/actor";
import type { StackInfo } from "@/server/domain/stacks";

const STACK_NAME = "[a-z0-9][a-z0-9_\\-]*";

/** Picks a host and a name, then opens the editor; nothing exists on the host until the first deploy. */
const NewStack = ({ hosts }: { hosts: { id: string; name: string }[] }) => {
  const navigate = useNavigate();
  const [agentId, setAgentId] = useState(hosts[0]?.id ?? "");
  const [error, setError] = useState<string>();
  const { data: session } = useSuspenseQuery(sessionQuery);
  const grants = session?.actor?.grants;
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const stack = String(new FormData(e.currentTarget).get("stack"));
    // A limited member's new stack must be one they were given; say which, not "not found".
    if (grants && !grants.includes(grantKey(agentId, stack))) {
      const theirs = grants
        .filter((g) => g.startsWith(`${agentId}/`))
        .map((g) => g.slice(agentId.length + 1));
      setError(
        `On this host you can only create the stacks you were given: ${theirs.join(", ")}.`
      );
      return;
    }
    navigate({ params: { agentId, stack }, to: "/stacks/$agentId/$stack" });
  };
  return (
    <Card className="mb-10">
      <CardHeader>
        <CardTitle>New stack</CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit}>
          <FieldGroup>
            <div className="grid gap-4 sm:grid-cols-2">
              <LabeledField htmlFor="s-host" label="Host">
                <SimpleSelect
                  id="s-host"
                  onChange={(v) => {
                    setAgentId(v);
                    setError(undefined);
                  }}
                  options={hosts.map((h) => ({ label: h.name, value: h.id }))}
                  value={agentId}
                />
              </LabeledField>
              <LabeledField
                error={error}
                hint="Lowercase letters, digits, - and _"
                htmlFor="s-name"
                label="Name"
              >
                <Input
                  aria-invalid={error ? true : undefined}
                  className="font-mono"
                  id="s-name"
                  name="stack"
                  onChange={() => setError(undefined)}
                  pattern={STACK_NAME}
                  placeholder="wordpress"
                  required
                />
              </LabeledField>
            </div>
            <Field orientation="horizontal">
              <Button disabled={!agentId} type="submit">
                <IconPlus data-icon="inline-start" />
                Write compose file
              </Button>
            </Field>
          </FieldGroup>
        </form>
      </CardContent>
    </Card>
  );
};

const running = (s: StackInfo) =>
  s.containers.filter((c) => c.state === "running").length;

const StacksPage = () => {
  const { data: hosts } = useSuspenseQuery(stacksQuery);
  const allowed = useCan();
  const online = hosts.filter((h) => !h.error);

  if (hosts.length === 0) {
    return (
      <>
        <PageHeader title="Stacks" />
        <EmptyState
          action={
            allowed({ agent: ["create"] }) ? (
              <Link className={buttonVariants()} to="/agents">
                <IconServer2 data-icon="inline-start" />
                Add a host
              </Link>
            ) : null
          }
          icon={IconMoodEmpty}
          title="No hosts yet"
        >
          Stacks run on hosts. Each host runs a small agent that dials in.
        </EmptyState>
      </>
    );
  }

  return (
    <>
      <PageHeader
        description="Compose stacks on every host. Deploys snapshot their data first and roll back when health checks fail."
        title="Stacks"
      />
      {allowed({ stack: ["deploy"] }) && online.length > 0 ? (
        <NewStack hosts={online} />
      ) : null}
      <div className="flex flex-col gap-10">
        {hosts.map((h) => (
          <Section
            aside={h.error ? null : `${h.stacks.length} stacks`}
            key={h.id}
            title={h.name}
          >
            {h.error ? (
              <Alert>
                <IconMoodSad />
                <AlertTitle>{h.error}</AlertTitle>
              </Alert>
            ) : null}
            {!h.error && h.stacks.length === 0 ? (
              <p className="text-muted-foreground text-sm">
                Nothing runs here yet.
              </p>
            ) : null}
            <ItemGroup className="gap-2">
              {h.stacks.map((s) => (
                <Item
                  key={s.name}
                  render={
                    <Link
                      params={{ agentId: h.id, stack: s.name }}
                      to="/stacks/$agentId/$stack"
                    />
                  }
                  variant="outline"
                >
                  <ItemContent>
                    <ItemTitle>
                      <StatusDot status={stackStatus(s.containers)} />
                      {s.name}
                      {s.updates ? (
                        <Badge variant="outline">
                          <IconDownload data-icon="inline-start" />
                          {s.updates === 1
                            ? "1 update"
                            : `${s.updates} updates`}
                        </Badge>
                      ) : null}
                      {s.backup === "failing" || s.backup === "stale" ? (
                        <Badge variant="outline">
                          <IconArchive
                            data-icon="inline-start"
                            className="text-down-ink"
                          />
                          {s.backup === "failing"
                            ? "backup failing"
                            : "backup overdue"}
                        </Badge>
                      ) : null}
                      {s.backup === "fresh" ? (
                        <span title="Backed up">
                          <IconArchive
                            aria-hidden
                            className="text-up-ink size-4"
                          />
                          <span className="sr-only">backed up</span>
                        </span>
                      ) : null}
                      {s.proposals ? (
                        <Badge>
                          <IconGitPullRequest data-icon="inline-start" />
                          {s.proposals === 1
                            ? "1 to approve"
                            : `${s.proposals} to approve`}
                        </Badge>
                      ) : null}
                      {s.managed ? null : (
                        <Badge variant="secondary">
                          <IconLock data-icon="inline-start" />
                          external
                        </Badge>
                      )}
                    </ItemTitle>
                    <ItemDescription className="font-mono">
                      {s.containers
                        .map((c) => c.service ?? c.name)
                        .join(" · ") || "no containers"}
                    </ItemDescription>
                  </ItemContent>
                  <ItemActions className="text-muted-foreground font-mono text-xs tabular-nums">
                    {running(s)}/{s.containers.length} running
                  </ItemActions>
                </Item>
              ))}
            </ItemGroup>
          </Section>
        ))}
      </div>
    </>
  );
};

export const Route = createFileRoute("/_app/")({
  loader: ({ context }) => context.queryClient.ensureQueryData(stacksQuery),
  head: () => ({ meta: [{ title: "Stacks · Warpdock" }] }),
  component: StacksPage,
});
