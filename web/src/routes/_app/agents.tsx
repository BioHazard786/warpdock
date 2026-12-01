import { IconMoodEmpty, IconPlus, IconServer2 } from "@tabler/icons-react";
import {
  useMutation,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import type { FormEvent } from "react";

import { CopyField } from "@/components/copy-field";
import { HostCard } from "@/components/host-card";
import { SecretReveal } from "@/components/secret-reveal";
import {
  EmptyState,
  LabeledField,
  PageHeader,
  Section,
  SubmitButton,
} from "@/components/status";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Field, FieldGroup } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ItemGroup } from "@/components/ui/item";
import { toast } from "@/components/ui/toast";
import { agentsQuery } from "@/lib/queries";
import { useCan } from "@/lib/use-actor";
import { createAgentFn, deleteAgentFn } from "@/server/functions/agents";

// Stacks and data use the same paths inside and out, so Compose bind paths mean the same on the host.
// policy.yaml is mounted read-only: only root on the host can loosen it.
const runCommand = (token: string) => {
  const hub = `${window.location.origin.replace(/^http/u, "ws")}/agent/ws`;
  return [
    "docker run -d --name warpdock-agent --restart unless-stopped \\",
    "  -v /var/run/docker.sock:/var/run/docker.sock \\",
    "  -v /opt/stacks:/opt/stacks -v /var/lib/warpdock:/var/lib/warpdock \\",
    "  -v /etc/warpdock:/etc/warpdock:ro \\",
    `  -e WARPDOCK_HUB_URL=${hub} \\`,
    `  -e WARPDOCK_AGENT_TOKEN=${token} \\`,
    "  ghcr.io/biohazard786/warpdock-agent:latest",
  ].join("\n");
};

const NewAgent = () => {
  const queryClient = useQueryClient();
  const [token, setToken] = useState<string>();
  const create = useMutation({
    mutationFn: (data: { name: string }) => createAgentFn({ data }),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: async (res) => {
      setToken(res.token);
      await queryClient.invalidateQueries({ queryKey: ["agents"] });
    },
  });
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    create.mutate({ name: String(form.get("name")) });
    e.currentTarget.reset();
  };
  return (
    <Card className="mb-10">
      <CardHeader>
        <CardTitle>Add a host</CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit}>
          <FieldGroup>
            <div className="grid gap-4 sm:max-w-sm">
              <LabeledField htmlFor="a-name" label="Name">
                <InputGroup>
                  <InputGroupAddon>
                    <IconServer2 />
                  </InputGroupAddon>
                  <InputGroupInput
                    id="a-name"
                    name="name"
                    placeholder="prod-1"
                    required
                  />
                </InputGroup>
              </LabeledField>
            </div>
            <Field orientation="horizontal">
              <SubmitButton busy={create.isPending}>
                <IconPlus data-icon="inline-start" />
                Create host
              </SubmitButton>
            </Field>
          </FieldGroup>
        </form>
        {token ? (
          <SecretReveal
            description="The token is shown only once. The agent only dials out, so the host needs no open ports. What it may do is set by /etc/warpdock/policy.yaml on the host."
            title="Run this on the Docker host"
          >
            <CopyField title="docker run" value={runCommand(token)} />
          </SecretReveal>
        ) : null}
      </CardContent>
    </Card>
  );
};

const AgentsPage = () => {
  const { data } = useSuspenseQuery(agentsQuery);
  const allowed = useCan();
  const queryClient = useQueryClient();
  const remove = useMutation({
    mutationFn: (id: string) => deleteAgentFn({ data: { id } }),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agents"] }),
  });
  return (
    <>
      <PageHeader
        description="Docker hosts. Each runs an agent that dials in, and only the agent touches Docker."
        title="Hosts"
      />
      {allowed({ agent: ["create"] }) ? <NewAgent /> : null}
      {data.length === 0 ? (
        <EmptyState icon={IconMoodEmpty} title="No hosts yet">
          Add one to deploy stacks to it.
        </EmptyState>
      ) : (
        <Section
          aside={`${data.filter((a) => a.online).length} of ${data.length} online`}
          title="Hosts"
        >
          <ItemGroup className="grid gap-4 lg:grid-cols-2">
            {data.map((a) => (
              <HostCard
                host={a}
                key={a.id}
                onRemove={
                  allowed({ agent: ["delete"] })
                    ? () => remove.mutate(a.id)
                    : undefined
                }
              />
            ))}
          </ItemGroup>
        </Section>
      )}
    </>
  );
};

export const Route = createFileRoute("/_app/agents")({
  loader: ({ context }) => context.queryClient.ensureQueryData(agentsQuery),
  head: () => ({ meta: [{ title: "Hosts · Warpdock" }] }),
  component: AgentsPage,
});
