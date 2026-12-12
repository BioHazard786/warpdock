import {
  IconAlertTriangle,
  IconBrandGit,
  IconPencil,
  IconRefresh,
  IconUnlink,
} from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import type { FormEvent } from "react";

import { ConfirmAction } from "@/components/confirm-action";
import { CopyField } from "@/components/copy-field";
import { RadioCards } from "@/components/radio-cards";
import { SimpleSelect } from "@/components/simple-select";
import { LabeledField, SubmitButton } from "@/components/status";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { toast } from "@/components/ui/toast";
import { When } from "@/components/when";
import { gitStateQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { GitState } from "@/server/domain/stacks";
import { checkGitFn, linkGitFn, unlinkGitFn } from "@/server/functions/stacks";

type Mode = GitState["mode"];

const MODES = [
  {
    description: "Each new commit waits for someone to review and deploy it.",
    label: "Propose",
    value: "propose",
  },
  {
    description:
      "Each new commit deploys by itself, with the usual snapshot and rollback.",
    label: "Deploy at once",
    value: "auto",
  },
] as const satisfies readonly {
  description?: string;
  label: string;
  value: Mode;
}[];

const INTERVALS = [
  { label: "Every minute", value: "1m" },
  { label: "Every 5 minutes", value: "5m" },
  { label: "Every 15 minutes", value: "15m" },
  { label: "Every hour", value: "1h" },
];

const LinkForm = ({
  agentId,
  initial,
  onDone,
  stack,
}: {
  agentId: string;
  initial?: GitState;
  onDone: () => void;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const [mode, setMode] = useState<Mode>(initial?.mode ?? "propose");
  const [interval, setInterval] = useState(initial?.interval || "5m");
  const save = useStackMutation(async (form: FormData) => {
    const state = await linkGitFn({
      data: {
        agentId,
        branch: String(form.get("branch")).trim(),
        interval,
        mode,
        path: String(form.get("path")).trim() || undefined,
        stack,
        url: String(form.get("url")).trim(),
      },
    });
    queryClient.setQueryData(gitStateQuery(agentId, stack).queryKey, state);
    toast.add({ title: "Saved on the host.", type: "success" });
    onDone();
  });
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    save.mutate(new FormData(e.currentTarget));
  };
  return (
    <form onSubmit={submit}>
      <FieldGroup>
        <LabeledField
          hint="SSH (git@github.com:acme/stacks.git) for private repositories, HTTPS for public ones"
          htmlFor="g-url"
          label="Repository"
        >
          <Input
            className="font-mono"
            defaultValue={initial?.url}
            id="g-url"
            name="url"
            placeholder="git@github.com:acme/stacks.git"
            required
          />
        </LabeledField>
        <div className="grid gap-4 sm:grid-cols-3">
          <LabeledField htmlFor="g-branch" label="Branch">
            <Input
              className="font-mono"
              defaultValue={initial?.branch ?? "main"}
              id="g-branch"
              name="branch"
              required
            />
          </LabeledField>
          <LabeledField
            hint="Where compose.yaml is; empty for the top"
            htmlFor="g-path"
            label="Folder"
          >
            <Input
              className="font-mono"
              defaultValue={initial?.path}
              id="g-path"
              name="path"
              placeholder={stack}
            />
          </LabeledField>
          <LabeledField htmlFor="g-interval" label="Check">
            <SimpleSelect
              id="g-interval"
              onChange={setInterval}
              options={INTERVALS}
              value={interval}
            />
          </LabeledField>
        </div>
        <RadioCards
          className="sm:grid-cols-2"
          label="New commits"
          onChange={setMode}
          options={MODES}
          value={mode}
        />
        <Field orientation="horizontal">
          <SubmitButton busy={save.isPending}>
            {initial ? "Save" : "Link"}
          </SubmitButton>
          {initial ? (
            <Button onClick={onDone} type="button" variant="ghost">
              Cancel
            </Button>
          ) : null}
        </Field>
      </FieldGroup>
    </form>
  );
};

const Linked = ({
  agentId,
  onEdit,
  stack,
  state,
}: {
  agentId: string;
  onEdit: () => void;
  stack: string;
  state: GitState;
}) => {
  const queryClient = useQueryClient();
  const refresh = (next?: GitState) => {
    queryClient.setQueryData(
      gitStateQuery(agentId, stack).queryKey,
      next ?? null
    );
    return Promise.all(
      ["proposals", "stack-files"].map((key) =>
        queryClient.invalidateQueries({ queryKey: [key, agentId, stack] })
      )
    );
  };
  const check = useStackMutation(async () => {
    const next = await checkGitFn({ data: { agentId, stack } });
    await refresh(next);
    if (!next.error) {
      toast.add({ title: "Checked.", type: "success" });
    }
  });
  const unlink = useStackMutation(async () => {
    await unlinkGitFn({ data: { agentId, stack } });
    await refresh();
    toast.add({ title: "Unlinked. The files stay.", type: "success" });
  });
  const isSSH = !state.url.startsWith("https://");
  const checked = !state.checked.startsWith("0001");
  return (
    <div className="flex flex-col gap-4">
      {state.error ? (
        <Alert variant="destructive">
          <IconAlertTriangle />
          <AlertTitle>The last check failed</AlertTitle>
          <AlertDescription>{state.error}</AlertDescription>
        </Alert>
      ) : null}
      {isSSH ? (
        <div className="flex flex-col gap-2">
          <p className="text-sm font-medium">Deploy key</p>
          <CopyField value={state.publicKey} />
          <p className="text-muted-foreground text-sm">
            Add it to the repository as a read-only deploy key. The private key
            never leaves the host.
          </p>
        </div>
      ) : null}
      <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
        <dt className="text-muted-foreground">Commits</dt>
        <dd>
          {state.mode === "auto"
            ? "deploy at once"
            : "wait for someone to approve"}
          , checked every {state.interval || "5m"}
        </dd>
        <dt className="text-muted-foreground">Deployed</dt>
        <dd className="font-mono text-xs leading-5">
          {state.deployed?.slice(0, 7) ?? "nothing yet"}
        </dd>
        {isSSH ? (
          <>
            <dt className="text-muted-foreground">Host key</dt>
            <dd className="font-mono text-xs leading-5 break-all">
              {state.hostKey ?? "recorded at the first check"}
            </dd>
          </>
        ) : null}
        <dt className="text-muted-foreground">Checked</dt>
        <dd>
          {checked ? <When value={new Date(state.checked)} /> : "not yet"}
        </dd>
      </dl>
      <div className="flex flex-wrap gap-2">
        <Button
          disabled={check.isPending || unlink.isPending}
          onClick={() => check.mutate(undefined)}
        >
          {check.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <IconRefresh data-icon="inline-start" />
          )}
          Check now
        </Button>
        <Button onClick={onEdit} variant="outline">
          <IconPencil data-icon="inline-start" />
          Edit
        </Button>
        <ConfirmAction
          confirmLabel="Unlink"
          description="The files stay as they are and the stack becomes a plain one. The host deletes its deploy key."
          disabled={check.isPending || unlink.isPending}
          onConfirm={() => unlink.mutate(undefined)}
          title={`Unlink ${stack} from Git?`}
          variant="ghost"
        >
          <IconUnlink data-icon="inline-start" />
          Unlink
        </ConfirmAction>
      </div>
    </div>
  );
};

/** Where a Git stack's files come from, and the host's deploy key for it. */
export const StackGit = ({
  agentId,
  stack,
}: {
  agentId: string;
  stack: string;
}) => {
  const { data, isPending } = useQuery(gitStateQuery(agentId, stack));
  const [editing, setEditing] = useState(false);
  if (isPending) {
    return null;
  }
  if (!data && !editing) {
    return (
      <Button
        className="w-fit"
        onClick={() => setEditing(true)}
        variant="outline"
      >
        <IconBrandGit data-icon="inline-start" />
        Deploy from Git
      </Button>
    );
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <IconBrandGit className="size-4" />
          Git
        </CardTitle>
        {data ? (
          <CardDescription className="font-mono text-xs break-all">
            {data.url} · {data.branch}
            {data.path ? ` · ${data.path}` : ""}
          </CardDescription>
        ) : (
          <CardDescription>
            The host fetches the branch and proposes each new commit.
          </CardDescription>
        )}
        {data || !editing ? null : (
          <CardAction>
            <Button onClick={() => setEditing(false)} size="sm" variant="ghost">
              Cancel
            </Button>
          </CardAction>
        )}
      </CardHeader>
      <CardContent>
        {editing || !data ? (
          <LinkForm
            agentId={agentId}
            initial={data ?? undefined}
            onDone={() => setEditing(false)}
            stack={stack}
          />
        ) : (
          <Linked
            agentId={agentId}
            onEdit={() => setEditing(true)}
            stack={stack}
            state={data}
          />
        )}
      </CardContent>
    </Card>
  );
};
