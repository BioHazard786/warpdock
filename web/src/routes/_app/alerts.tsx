import {
  IconBellOff,
  IconBellRinging,
  IconMail,
  IconPlus,
  IconSend,
  IconTrash,
  IconWebhook,
} from "@tabler/icons-react";
import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, createFileRoute, useHydrated } from "@tanstack/react-router";
import { cn } from "cn";
import { useState } from "react";
import type { ComponentType, FormEvent } from "react";

import {
  DiscordIcon,
  NtfyIcon,
  SlackIcon,
  TelegramIcon,
} from "@/components/brand-icons";
import { ConfirmAction } from "@/components/confirm-action";
import { EventTimeline } from "@/components/event-timeline";
import {
  EmptyState,
  FormError,
  LabeledField,
  PageHeader,
  Section,
  StatusBadge,
  SubmitButton,
} from "@/components/status";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { toast } from "@/components/ui/toast";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { When } from "@/components/when";
import { channelInput } from "@/lib/channel-schema";
import type { ChannelType } from "@/lib/channel-schema";
import { byDay } from "@/lib/days";
import type { Tone } from "@/lib/format";
import { channelsQuery, eventsQuery } from "@/lib/queries";
import { useAction } from "@/lib/use-action";
import { useCan } from "@/lib/use-actor";
import type { listEventsFn } from "@/server/functions/alerts";
import {
  createChannelFn,
  deleteChannelFn,
  testChannelFn,
} from "@/server/functions/alerts";

interface ChannelField {
  label: string;
  name: string;
  optional?: boolean;
  part: "config" | "secret";
  placeholder?: string;
  type?: "password" | "text" | "url";
}

const CHANNELS: Record<
  ChannelType,
  {
    fields: ChannelField[];
    icon: ComponentType<{ className?: string }>;
    label: string;
  }
> = {
  discord: {
    fields: [
      {
        label: "Webhook URL",
        name: "webhookUrl",
        part: "secret",
        type: "url",
      },
    ],
    icon: DiscordIcon,
    label: "Discord",
  },
  email: {
    fields: [
      {
        label: "To (comma separated; the hub needs SMTP settings)",
        name: "to",
        part: "config",
        placeholder: "ops@example.com",
      },
    ],
    icon: IconMail,
    label: "Email",
  },
  ntfy: {
    fields: [
      {
        label: "Server",
        name: "server",
        optional: true,
        part: "config",
        placeholder: "https://ntfy.sh",
        type: "url",
      },
      { label: "Topic", name: "topic", part: "config" },
      {
        label: "Access token",
        name: "token",
        optional: true,
        part: "secret",
        type: "password",
      },
    ],
    icon: NtfyIcon,
    label: "ntfy",
  },
  slack: {
    fields: [
      {
        label: "Webhook URL",
        name: "webhookUrl",
        part: "secret",
        type: "url",
      },
    ],
    icon: SlackIcon,
    label: "Slack",
  },
  telegram: {
    fields: [
      {
        label: "Bot token",
        name: "botToken",
        part: "secret",
        type: "password",
      },
      { label: "Chat ID", name: "chatId", part: "config" },
    ],
    icon: TelegramIcon,
    label: "Telegram",
  },
  webhook: {
    fields: [
      { label: "URL", name: "url", part: "secret", type: "url" },
      {
        label: "Signing secret",
        name: "signingSecret",
        optional: true,
        part: "secret",
        type: "password",
      },
    ],
    icon: IconWebhook,
    label: "Webhook",
  },
};

// Brand marks carry their own colour.
const TINTS: Partial<Record<ChannelType, string>> = {
  email: "text-chart-2",
  webhook: "text-chart-1",
};

const TYPES = Object.keys(CHANNELS) as ChannelType[];

/** The form's values in the shape the server parses; blank optional fields are left to their defaults. */
const channelOf = (type: ChannelType, form: FormData) => {
  const parts = { config: {}, secret: {} } as Record<
    ChannelField["part"],
    Record<string, string>
  >;
  for (const f of CHANNELS[type].fields) {
    const value = String(form.get(f.name) ?? "").trim();
    if (value) {
      parts[f.part][f.name] = value;
    }
  }
  return { ...parts, name: String(form.get("name")), type };
};

const ChannelIcon = ({ type }: { type: string }) => {
  const Icon = CHANNELS[type as ChannelType]?.icon ?? IconSend;
  return <Icon className={cn("size-4", TINTS[type as ChannelType])} />;
};

const ChannelDialog = ({ onClose }: { onClose: () => void }) => {
  const queryClient = useQueryClient();
  const [type, setType] = useState<ChannelType>("telegram");
  const { busy, error, run } = useAction();
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const el = e.currentTarget;
    run(async () => {
      const parsed = channelInput.safeParse(channelOf(type, new FormData(el)));
      if (!parsed.success) {
        return parsed.error.issues[0]?.message;
      }
      await createChannelFn({ data: parsed.data });
      await queryClient.invalidateQueries({ queryKey: ["channels"] });
      toast.add({ title: "Channel added.", type: "success" });
      onClose();
    });
  };
  return (
    <Dialog onOpenChange={(open) => !open && onClose()} open>
      <DialogContent className="max-h-[90svh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>New alert channel</DialogTitle>
          <DialogDescription>
            Rollbacks, updates, unhealthy containers and offline hosts are sent
            here. Secrets are encrypted at rest.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field>
              <FieldLabel>Type</FieldLabel>
              <ToggleGroup
                aria-label="Type"
                className="grid w-full grid-cols-2 sm:grid-cols-3"
                onValueChange={(v) => v[0] && setType(v[0] as ChannelType)}
                spacing={1}
                value={[type]}
                variant="outline"
              >
                {TYPES.map((t) => (
                  <ToggleGroupItem key={t} value={t}>
                    <ChannelIcon type={t} />
                    {CHANNELS[t].label}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            </Field>
            <LabeledField htmlFor="c-name" label="Name">
              <Input
                id="c-name"
                name="name"
                placeholder={`${CHANNELS[type].label} on-call`}
                required
              />
            </LabeledField>
            {CHANNELS[type].fields.map((f) => (
              <LabeledField
                htmlFor={`c-${f.name}`}
                key={`${type}-${f.name}`}
                label={f.optional ? `${f.label} (optional)` : f.label}
              >
                <Input
                  autoComplete="off"
                  className={f.type === "url" ? "font-mono" : undefined}
                  id={`c-${f.name}`}
                  name={f.name}
                  placeholder={f.placeholder}
                  required={!f.optional}
                  type={f.type ?? "text"}
                />
              </LabeledField>
            ))}
            <FormError error={error} />
            <DialogFooter>
              <Button onClick={onClose} type="button" variant="outline">
                Cancel
              </Button>
              <SubmitButton busy={busy}>Add channel</SubmitButton>
            </DialogFooter>
          </FieldGroup>
        </form>
      </DialogContent>
    </Dialog>
  );
};

const Channels = ({ onAdd }: { onAdd?: () => void }) => {
  const allowed = useCan();
  const queryClient = useQueryClient();
  const { data = [] } = useQuery(channelsQuery);
  const { busy, run } = useAction();
  const canEdit = allowed({ channel: ["delete"] });
  const act = (task: () => Promise<unknown>, done: string) =>
    run(async () => {
      try {
        await task();
        toast.add({ title: done, type: "success" });
      } catch (error) {
        toast.add({
          title: error instanceof Error ? error.message : String(error),
          type: "error",
        });
      }
      await queryClient.invalidateQueries({ queryKey: ["channels"] });
    });
  if (data.length === 0) {
    return (
      <EmptyState
        action={
          onAdd ? (
            <Button onClick={onAdd}>
              <IconPlus data-icon="inline-start" />
              New channel
            </Button>
          ) : null
        }
        icon={IconBellRinging}
        title="No channels yet"
      >
        Send alerts to Telegram, Discord, Slack, email, ntfy or a signed
        webhook.
      </EmptyState>
    );
  }
  return (
    <Section aside={`${data.length} total`} title="Channels">
      <ItemGroup className="gap-2">
        {data.map((c) => (
          <Item key={c.id} variant="outline">
            <ItemMedia variant="icon">
              <ChannelIcon type={c.type} />
            </ItemMedia>
            <ItemContent>
              <ItemTitle>{c.name}</ItemTitle>
              <ItemDescription>
                {CHANNELS[c.type as ChannelType]?.label ?? c.type}
              </ItemDescription>
            </ItemContent>
            <ItemActions>
              <Button
                disabled={busy}
                onClick={() =>
                  act(
                    () => testChannelFn({ data: { id: c.id } }),
                    "Test alert sent."
                  )
                }
                size="sm"
                variant="outline"
              >
                <IconSend data-icon="inline-start" />
                Test
              </Button>
              {canEdit ? (
                <ConfirmAction
                  confirmLabel="Remove"
                  description="Alerts stop going there."
                  disabled={busy}
                  onConfirm={() =>
                    act(
                      () => deleteChannelFn({ data: { id: c.id } }),
                      "Channel removed."
                    )
                  }
                  size="icon-sm"
                  title={`Remove ${c.name}?`}
                  variant="ghost"
                >
                  <IconTrash />
                  <span className="sr-only">Remove {c.name}</span>
                </ConfirmAction>
              ) : null}
            </ItemActions>
          </Item>
        ))}
      </ItemGroup>
    </Section>
  );
};

const GOOD = new Set(["update.deployed", "host.online"]);
// Not failures: something is waiting for someone.
const WAITING = new Set(["update.skipped", "proposal.created"]);
const tone = (kind: string): Tone => {
  if (GOOD.has(kind)) {
    return "up";
  }
  return WAITING.has(kind) ? "degraded" : "down";
};

type Event = Awaited<ReturnType<typeof listEventsFn>>[number];

/** What each kind of event is, in a word or two; an unknown kind shows as recorded. */
const KIND: Record<string, string> = {
  "backup.failed": "Backup failed",
  "backup.skipped": "Backup skipped",
  "backup.stale": "Backup overdue",
  "deploy.rolled-back": "Rolled back",
  "drill.failed": "Drill failed",
  "host.offline": "Offline",
  "git.failed": "Git failed",
  "hook.failed": "Hook failed",
  "host.online": "Back online",
  "proposal.created": "To approve",
  "update.deployed": "Updated",
  "update.failed": "Update failed",
  "update.rolled-back": "Update rolled back",
  "update.skipped": "Update skipped",
};

const CHIP =
  "text-muted-foreground rounded-md border px-1.5 py-0.5 font-mono text-xs";

/** The stack (opening its history) or the host an event is about. */
const Where = ({ event: e }: { event: Event }) =>
  e.agentId && e.stack ? (
    <Link
      className={cn(
        CHIP,
        "hover:bg-muted hover:text-foreground transition-colors"
      )}
      params={{ agentId: e.agentId, stack: e.stack }}
      search={{ tab: "history" }}
      to="/stacks/$agentId/$stack"
    >
      {e.host}/{e.stack}
    </Link>
  ) : (
    <span className={CHIP}>{e.host ?? "a removed host"}</span>
  );

const Events = () => {
  const { data } = useSuspenseQuery(eventsQuery);
  const hydrated = useHydrated();
  if (data.length === 0) {
    return (
      <EmptyState icon={IconBellOff} title="Nothing to report">
        Rollbacks, updates, unhealthy containers and offline hosts show up here.
      </EmptyState>
    );
  }
  const days = byDay(data, (e) => new Date(e.createdAt), hydrated);
  return (
    <div className="flex flex-col gap-10">
      {days.map((events) => (
        <Section
          aside={events.length === 1 ? "1 event" : `${events.length} events`}
          key={events[0]?.id}
          title={<When dateOnly value={new Date(events[0]?.createdAt ?? 0)} />}
        >
          <EventTimeline
            entries={events.map((e) => ({
              footer: (
                <>
                  <StatusBadge
                    label={KIND[e.kind] ?? e.kind}
                    status={tone(e.kind)}
                  />
                  <Where event={e} />
                </>
              ),
              id: e.id,
              label: <When timeOnly value={new Date(e.createdAt)} />,
              title: e.text,
              tone: tone(e.kind),
            }))}
          />
        </Section>
      ))}
    </div>
  );
};

const AlertsPage = () => {
  const allowed = useCan();
  const [adding, setAdding] = useState(false);
  const canAdd = allowed({ channel: ["create"] });
  return (
    <>
      <PageHeader
        actions={
          canAdd ? (
            <Button onClick={() => setAdding(true)}>
              <IconPlus data-icon="inline-start" />
              New channel
            </Button>
          ) : null
        }
        description="What happened on your hosts, and where to send it."
        title="Alerts"
      />
      <div className="flex flex-col gap-10">
        {allowed({ channel: ["read"] }) ? (
          <Channels onAdd={canAdd ? () => setAdding(true) : undefined} />
        ) : null}
        <Events />
      </div>
      {adding ? <ChannelDialog onClose={() => setAdding(false)} /> : null}
    </>
  );
};

export const Route = createFileRoute("/_app/alerts")({
  loader: ({ context }) => context.queryClient.ensureQueryData(eventsQuery),
  head: () => ({ meta: [{ title: "Alerts · Warpdock" }] }),
  component: AlertsPage,
});
