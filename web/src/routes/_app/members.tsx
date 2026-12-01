import { IconLink, IconMail, IconSend } from "@tabler/icons-react";
import {
  useMutation,
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import type { FormEvent } from "react";

import { ConfirmAction } from "@/components/confirm-action";
import { EntityAvatar } from "@/components/entity-avatar";
import { RadioCards } from "@/components/radio-cards";
import { SimpleSelect } from "@/components/simple-select";
import { PageHeader, Section, SubmitButton } from "@/components/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ButtonGroup } from "@/components/ui/button-group";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { Skeleton } from "@/components/ui/skeleton";
import { toast } from "@/components/ui/toast";
import { ORG_ROLES } from "@/lib/access";
import type { OrgRole } from "@/lib/access";
import { authClient } from "@/lib/auth-client";
import { sessionQuery } from "@/lib/queries";
import { useCan } from "@/lib/use-actor";

const ROLE_HELP: Record<OrgRole, string> = {
  admin: "Everything except deleting the workspace",
  client: "Sees which stacks run. No logs, hosts or audit log",
  editor: "Edit, deploy and operate stacks, read logs, open shells",
  owner: "Full control",
  viewer: "Read-only, including logs and the audit log",
};
const roleCards = ORG_ROLES.map((r) => ({
  description: ROLE_HELP[r],
  label: r,
  value: r,
}));
const roleOptions = ORG_ROLES.map((r) => ({ label: r, value: r }));

const unwrap = <T,>(res: {
  data: T | null;
  error: { message?: string } | null;
}): T => {
  if (res.error || res.data === null) {
    throw new Error(res.error?.message ?? "Request failed");
  }
  return res.data;
};

const copyInvite = async (invitationId: string) => {
  await navigator.clipboard.writeText(
    `${location.origin}/invite/${invitationId}`
  );
  toast.add({ title: "Invite link copied", type: "success" });
};

const MembersPage = () => {
  const { data: session } = useSuspenseQuery(sessionQuery);
  const orgId = session?.actor?.orgId ?? "";
  const allowed = useCan();
  const queryClient = useQueryClient();
  const [role, setRole] = useState<OrgRole>("client");
  const org = useQuery({
    queryFn: async () =>
      unwrap(
        await authClient.organization.getFullOrganization({
          query: { organizationId: orgId },
        })
      ),
    queryKey: ["org", orgId],
  });
  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: ["org", orgId] });
  const invite = useMutation({
    mutationFn: async (email: string) =>
      unwrap(
        await authClient.organization.inviteMember({
          email,
          organizationId: orgId,
          role,
        })
      ),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: async () => {
      toast.add({
        title: "Invitation created. Copy its link below and send it to them.",
        type: "success",
      });
      await refresh();
    },
  });
  const changeRole = useMutation({
    mutationFn: async (v: { memberId: string; role: OrgRole }) =>
      unwrap(
        await authClient.organization.updateMemberRole({
          ...v,
          organizationId: orgId,
        })
      ),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: refresh,
  });
  const remove = useMutation({
    mutationFn: async (memberIdOrEmail: string) =>
      unwrap(
        await authClient.organization.removeMember({
          memberIdOrEmail,
          organizationId: orgId,
        })
      ),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: refresh,
  });
  const cancel = useMutation({
    mutationFn: async (invitationId: string) =>
      unwrap(await authClient.organization.cancelInvitation({ invitationId })),
    onError: (e) => toast.add({ title: e.message, type: "error" }),
    onSuccess: refresh,
  });
  const canManage = allowed({ member: ["update"] });

  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const formEl = e.currentTarget;
    invite.mutate(String(new FormData(formEl).get("email")), {
      onSuccess: () => formEl.reset(),
    });
  };

  const pending =
    org.data?.invitations.filter((i) => i.status === "pending") ?? [];
  return (
    <>
      <PageHeader
        description="Invite teammates, or give a client a look at what runs for them."
        title="Members"
      />
      {allowed({ invitation: ["create"] }) ? (
        <Card className="mb-10">
          <CardHeader>
            <CardTitle>Invite someone</CardTitle>
            <CardDescription>
              Creates an invite link under pending invitations; send it to them
              yourself.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={submit}>
              <FieldGroup>
                <Field>
                  <FieldLabel htmlFor="inv-email">Email</FieldLabel>
                  <ButtonGroup className="w-full">
                    <InputGroup>
                      <InputGroupAddon>
                        <IconMail />
                      </InputGroupAddon>
                      <InputGroupInput
                        id="inv-email"
                        name="email"
                        placeholder="teammate@example.com"
                        required
                        type="email"
                      />
                    </InputGroup>
                    <SubmitButton busy={invite.isPending}>
                      <IconSend data-icon="inline-start" />
                      Create invite
                    </SubmitButton>
                  </ButtonGroup>
                </Field>
                <Field>
                  <FieldLabel>Role</FieldLabel>
                  <RadioCards
                    className="sm:grid-cols-2"
                    label="Role"
                    onChange={setRole}
                    options={roleCards}
                    value={role}
                  />
                </Field>
              </FieldGroup>
            </form>
          </CardContent>
        </Card>
      ) : null}
      <Section
        aside={`${org.data?.members.length ?? 0} total`}
        className="mb-10"
        title="Members"
      >
        {org.isPending ? (
          <Skeleton className="h-32 w-full" />
        ) : (
          <ItemGroup className="gap-2">
            {org.data?.members.map((m) => (
              <Item key={m.id} variant="outline">
                <ItemMedia>
                  <EntityAvatar className="size-9" name={m.user.name} />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle>
                    {m.user.name}
                    {m.userId === session?.user.id ? (
                      <Badge variant="secondary">you</Badge>
                    ) : null}
                  </ItemTitle>
                  <ItemDescription>{m.user.email}</ItemDescription>
                </ItemContent>
                <ItemActions>
                  {canManage && m.userId !== session?.user.id ? (
                    <>
                      <div className="w-32">
                        <SimpleSelect
                          id={`role-${m.id}`}
                          label={`Role of ${m.user.email}`}
                          onChange={(v) =>
                            changeRole.mutate({
                              memberId: m.id,
                              role: v as OrgRole,
                            })
                          }
                          options={roleOptions}
                          value={m.role}
                        />
                      </div>
                      <ConfirmAction
                        confirmLabel="Remove"
                        description={`${m.user.email} loses access to this workspace right away.`}
                        onConfirm={() => remove.mutate(m.id)}
                        size="sm"
                        title={`Remove ${m.user.name}?`}
                      >
                        Remove
                      </ConfirmAction>
                    </>
                  ) : (
                    <Badge variant="secondary">{m.role}</Badge>
                  )}
                </ItemActions>
              </Item>
            ))}
          </ItemGroup>
        )}
      </Section>
      {pending.length > 0 ? (
        <Section
          aside={`${pending.length} pending`}
          title="Pending invitations"
        >
          <ItemGroup className="gap-2">
            {pending.map((inv) => (
              <Item key={inv.id} variant="outline">
                <ItemMedia>
                  <EntityAvatar
                    className="size-9 opacity-60"
                    name={inv.email}
                  />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle>{inv.email}</ItemTitle>
                  <ItemDescription>
                    Invited as <span className="font-mono">{inv.role}</span>
                  </ItemDescription>
                </ItemContent>
                <ItemActions>
                  <Button
                    onClick={() => copyInvite(inv.id)}
                    size="sm"
                    variant="ghost"
                  >
                    <IconLink data-icon="inline-start" />
                    Copy link
                  </Button>
                  {allowed({ invitation: ["cancel"] }) ? (
                    <Button
                      onClick={() => cancel.mutate(inv.id)}
                      size="sm"
                      variant="outline"
                    >
                      Cancel
                    </Button>
                  ) : null}
                </ItemActions>
              </Item>
            ))}
          </ItemGroup>
        </Section>
      ) : null}
    </>
  );
};

export const Route = createFileRoute("/_app/members")({
  head: () => ({ meta: [{ title: "Members · Warpdock" }] }),
  component: MembersPage,
});
