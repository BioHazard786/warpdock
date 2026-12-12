import { IconPlus, IconTrash, IconWebhook } from "@tabler/icons-react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { ConfirmAction } from "@/components/confirm-action";
import { CopyField } from "@/components/copy-field";
import { RadioCards } from "@/components/radio-cards";
import { SecretReveal } from "@/components/secret-reveal";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";
import { When } from "@/components/when";
import { gitStateQuery, hooksQuery } from "@/lib/queries";
import { useStackMutation } from "@/lib/use-stack-mutation";
import type { Hook } from "@/server/domain/hooks";
import { createHookFn, deleteHookFn } from "@/server/functions/hooks";

type Mode = Hook["mode"];

const MODES = [
  {
    description: "The new images wait for someone to review and deploy them.",
    label: "Propose",
    value: "propose",
  },
  {
    description:
      "The new images deploy at once, with the usual snapshot and rollback.",
    label: "Deploy at once",
    value: "auto",
  },
] as const satisfies readonly {
  description?: string;
  label: string;
  value: Mode;
}[];

interface Made {
  secret: string;
  url: string;
}

const HookRow = ({
  agentId,
  hook,
  isGit,
  stack,
}: {
  agentId: string;
  hook: Hook;
  /** A Git stack's own mode decides, not the hook's. */
  isGit: boolean;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const action =
    hook.mode === "auto" ? "Deploys at once · last" : "Proposes · last";
  const remove = useStackMutation(async () => {
    await deleteHookFn({ data: { agentId, id: hook.id, stack } });
    await queryClient.invalidateQueries({
      queryKey: hooksQuery(agentId, stack).queryKey,
    });
  });
  return (
    <li className="flex flex-col gap-2 border-t pt-4 first:border-t-0 first:pt-0">
      <CopyField value={hook.url} />
      <div className="text-muted-foreground flex flex-wrap items-center justify-between gap-2 text-sm">
        <span>
          {isGit ? "Last" : action} used{" "}
          {hook.lastUsedAt ? <When value={hook.lastUsedAt} /> : "never"}
        </span>
        <ConfirmAction
          confirmLabel="Delete"
          description="Calls to this URL stop working at once."
          disabled={remove.isPending}
          onConfirm={() => remove.mutate(undefined)}
          size="sm"
          title="Delete this deploy hook?"
          variant="ghost"
        >
          <IconTrash data-icon="inline-start" />
          Delete
        </ConfirmAction>
      </div>
    </li>
  );
};

/** URLs a CI or Git host calls after a push, so the stack checks for new images or commits. */
export const StackHooks = ({
  agentId,
  stack,
}: {
  agentId: string;
  stack: string;
}) => {
  const queryClient = useQueryClient();
  const hooks = useQuery(hooksQuery(agentId, stack));
  const git = useQuery(gitStateQuery(agentId, stack));
  const [mode, setMode] = useState<Mode>("propose");
  const [made, setMade] = useState<Made | null>(null);
  const create = useStackMutation(async () => {
    setMade(await createHookFn({ data: { agentId, mode, stack } }));
    await queryClient.invalidateQueries({
      queryKey: hooksQuery(agentId, stack).queryKey,
    });
  });
  // Which text and options apply depends on whether the stack is a Git one.
  if (git.isPending) {
    return null;
  }
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <IconWebhook className="size-4" />
          Deploy hooks
        </CardTitle>
        <CardDescription>
          {git.data
            ? "A call makes the host check the Git branch now, instead of at its next interval."
            : "A call makes the host pull the stack's newer images, held ones included."}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {hooks.data?.length ? (
          <ul className="flex flex-col gap-4">
            {hooks.data.map((h) => (
              <HookRow
                agentId={agentId}
                hook={h}
                isGit={Boolean(git.data)}
                key={h.id}
                stack={stack}
              />
            ))}
          </ul>
        ) : null}
        {git.data ? null : (
          <RadioCards
            className="sm:grid-cols-2"
            label="New images"
            onChange={setMode}
            options={MODES}
            value={mode}
          />
        )}
        <Button
          className="w-fit"
          disabled={create.isPending}
          onClick={() => create.mutate(undefined)}
          variant="outline"
        >
          {create.isPending ? (
            <Spinner data-icon="inline-start" />
          ) : (
            <IconPlus data-icon="inline-start" />
          )}
          New hook
        </Button>
        {made ? (
          <SecretReveal
            description="Copy the secret now: it is not shown again. In GitHub, Gitea or Forgejo add a webhook with it as the secret; GitLab sends it as its token; anything else sends it as a bearer token."
            title="Hook created"
          >
            <CopyField title="URL" value={made.url} />
            <CopyField title="Secret" value={made.secret} />
            <CopyField
              prompt
              title="Or from a CI step"
              value={`curl -fsS -X POST -H "Authorization: Bearer ${made.secret}" ${made.url}`}
            />
          </SecretReveal>
        ) : null}
      </CardContent>
    </Card>
  );
};
