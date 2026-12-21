import { IconMail } from "@tabler/icons-react";
import { createFileRoute, redirect, useNavigate } from "@tanstack/react-router";
import type { FormEvent } from "react";

import { AuthCard } from "@/components/auth-card";
import { PasswordInput } from "@/components/password-input";
import { FormError, LabeledField, SubmitButton } from "@/components/status";
import { FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { authClient } from "@/lib/auth-client";
import { SETUP_TOKEN_HEADER } from "@/lib/auth-headers";
import { slugify } from "@/lib/format";
import { useAction } from "@/lib/use-action";
import { needsSetupFn } from "@/server/functions/session";

const SetupPage = () => {
  const navigate = useNavigate();
  const { busy, error, run } = useAction();

  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    return run(async () => {
      const signUp = await authClient.signUp.email(
        {
          email: String(form.get("email")),
          name: String(form.get("name")),
          password: String(form.get("password")),
        },
        { headers: { [SETUP_TOKEN_HEADER]: String(form.get("token") ?? "") } }
      );
      if (signUp.error) {
        return signUp.error.message ?? "Could not create the account.";
      }
      const workspace = String(form.get("workspace"));
      const org = await authClient.organization.create({
        name: workspace,
        slug: slugify(workspace),
      });
      if (org.data) {
        await authClient.organization.setActive({
          organizationId: org.data.id,
        });
      }
      await navigate({ to: "/" });
    });
  };

  return (
    <AuthCard
      description="Create the admin account for this Warpdock instance."
      title="Welcome"
    >
      <form method="post" onSubmit={submit}>
        <FieldGroup>
          <LabeledField htmlFor="name" label="Your name">
            <Input autoComplete="name" id="name" name="name" required />
          </LabeledField>
          <LabeledField htmlFor="email" label="Email">
            <InputGroup>
              <InputGroupAddon>
                <IconMail />
              </InputGroupAddon>
              <InputGroupInput
                autoComplete="email"
                id="email"
                name="email"
                required
                type="email"
              />
            </InputGroup>
          </LabeledField>
          <LabeledField
            hint="At least 10 characters"
            htmlFor="password"
            label="Password"
          >
            <PasswordInput
              autoComplete="new-password"
              id="password"
              minLength={10}
              name="password"
              required
            />
          </LabeledField>
          <LabeledField
            hint="Your agency, or the first client"
            htmlFor="workspace"
            label="First workspace"
          >
            <Input
              defaultValue="My workspace"
              id="workspace"
              name="workspace"
              required
            />
          </LabeledField>
          <LabeledField
            hint="The WARPDOCK_SETUP_TOKEN from your environment, if you set one"
            htmlFor="token"
            label="Setup token"
          >
            <PasswordInput autoComplete="off" id="token" name="token" />
          </LabeledField>
          <FormError error={error} />
          <SubmitButton busy={busy}>Create admin account</SubmitButton>
        </FieldGroup>
      </form>
    </AuthCard>
  );
};

export const Route = createFileRoute("/setup")({
  beforeLoad: async () => {
    if (!(await needsSetupFn())) {
      throw redirect({ to: "/login" });
    }
  },
  head: () => ({ meta: [{ title: "Set up · Warpdock" }] }),
  component: SetupPage,
});
