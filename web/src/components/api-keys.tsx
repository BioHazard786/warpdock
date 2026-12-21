import { IconKey, IconPlus, IconTrash } from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import type { FormEvent } from "react";

import { ConfirmAction } from "@/components/confirm-action";
import { CopyField } from "@/components/copy-field";
import { RadioCards } from "@/components/radio-cards";
import { SecretReveal } from "@/components/secret-reveal";
import { SimpleSelect } from "@/components/simple-select";
import { LabeledField, SubmitButton } from "@/components/status";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { When } from "@/components/when";
import type { KeyScope } from "@/db/schema";
import { keysQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import { createKeyFn, revokeKeyFn } from "@/server/functions/api-keys";
import type { listKeysFn } from "@/server/functions/api-keys";

const SCOPES = [
  {
    description: "Stacks, history, proposals and logs.",
    label: "Read",
    value: "read",
  },
  {
    description: "Also read files, plan, and propose changes for approval.",
    label: "Propose",
    value: "propose",
  },
  {
    description: "Also deploy, start, stop and restart.",
    label: "Deploy",
    value: "deploy",
  },
] as const satisfies readonly {
  description?: string;
  label: string;
  value: KeyScope;
}[];

const LIFETIMES = [
  { label: "30 days", value: "30" },
  { label: "90 days", value: "90" },
  { label: "A year", value: "365" },
  { label: "Never", value: "never" },
];

const DAYS: Record<string, 30 | 90 | 365 | null> = {
  "30": 30,
  "90": 90,
  "365": 365,
  never: null,
};

type Key = Awaited<ReturnType<typeof listKeysFn>>[number];

const KeyRow = ({ apiKey }: { apiKey: Key }) => {
  const queryClient = useQueryClient();
  const revoke = useStackMutation(async () => {
    await revokeKeyFn({ data: { id: apiKey.id } });
    await queryClient.invalidateQueries({ queryKey: keysQuery.queryKey });
  });
  return (
    <li className="flex flex-wrap items-center justify-between gap-2 border-t pt-3 first:border-t-0 first:pt-0">
      <div className="flex min-w-0 flex-col gap-0.5 text-sm">
        <span className="font-medium">
          {apiKey.name}
          <span className="text-muted-foreground font-normal">
            {" "}
            · {apiKey.scope}
            {apiKey.mine ? "" : ` · ${apiKey.owner}`}
          </span>
        </span>
        <span className="text-muted-foreground">
          Last used{" "}
          {apiKey.lastUsedAt ? <When value={apiKey.lastUsedAt} /> : "never"}
          {apiKey.expiresAt ? (
            <>
              {apiKey.expired ? " · expired " : " · expires "}
              <When dateOnly value={apiKey.expiresAt} />
            </>
          ) : null}
        </span>
      </div>
      <ConfirmAction
        confirmLabel="Revoke"
        description="Whatever uses this key stops working at once."
        disabled={revoke.isPending}
        onConfirm={() => revoke.mutate(undefined)}
        size="sm"
        title={`Revoke ${apiKey.name}?`}
        variant="ghost"
      >
        <IconTrash data-icon="inline-start" />
        Revoke
      </ConfirmAction>
    </li>
  );
};

/** Your API keys (owners and admins: everyone's), and a new one. */
export const ApiKeys = () => {
  const queryClient = useQueryClient();
  const keys = useQuery(keysQuery);
  const [scope, setScope] = useState<KeyScope>("read");
  const [days, setDays] = useState("90");
  const [token, setToken] = useState<string>();
  const create = useStackMutation(async (form: HTMLFormElement) => {
    const name = String(new FormData(form).get("name"));
    const made = await createKeyFn({
      data: { days: DAYS[days], name, scope },
    });
    setToken(made.token);
    form.reset();
    await queryClient.invalidateQueries({ queryKey: keysQuery.queryKey });
  });
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    create.mutate(e.currentTarget);
  };
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <IconKey className="size-4" />
          API keys
        </CardTitle>
        <CardDescription>
          For scripts and CI. A key can do what you can do in this workspace,
          narrowed to its scope. It never opens a shell or changes hosts or
          members, and the values in env files stay hidden from it.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-6">
        {keys.data?.length ? (
          <ul className="flex flex-col gap-3">
            {keys.data.map((k) => (
              <KeyRow apiKey={k} key={k.id} />
            ))}
          </ul>
        ) : null}
        <form onSubmit={submit}>
          <FieldGroup>
            <div className="grid gap-4 sm:grid-cols-[2fr_1fr]">
              <LabeledField htmlFor="key-name" label="Name">
                <Input
                  id="key-name"
                  maxLength={50}
                  name="name"
                  placeholder="CI"
                  required
                />
              </LabeledField>
              <LabeledField htmlFor="key-days" label="Expires after">
                <SimpleSelect
                  id="key-days"
                  onChange={setDays}
                  options={LIFETIMES}
                  value={days}
                />
              </LabeledField>
            </div>
            <RadioCards
              className="sm:grid-cols-3"
              label="Scope"
              onChange={setScope}
              options={SCOPES}
              value={scope}
            />
            <Field orientation="horizontal">
              <SubmitButton busy={create.isPending} variant="outline">
                <IconPlus data-icon="inline-start" />
                New key
              </SubmitButton>
            </Field>
          </FieldGroup>
        </form>
        {token ? (
          <SecretReveal
            description="Copy it now: it is not shown again."
            title="Key created"
          >
            <CopyField title="Key" value={token} />
            <CopyField
              prompt
              title="Try it"
              value={`curl -fsS -H "Authorization: Bearer ${token}" ${window.location.origin}/api/v1/stacks`}
            />
          </SecretReveal>
        ) : null}
      </CardContent>
    </Card>
  );
};
