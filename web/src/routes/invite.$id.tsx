import { IconMail } from "@tabler/icons-react";
import { Link, createFileRoute, useNavigate } from "@tanstack/react-router";
import type { FormEvent } from "react";
import { z } from "zod";

import { AuthCard } from "@/components/auth-card";
import { PasswordInput } from "@/components/password-input";
import { ProviderSignIn } from "@/components/provider-sign-in";
import { FormError, LabeledField, SubmitButton } from "@/components/status";
import { Button } from "@/components/ui/button";
import { FieldGroup } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { authClient } from "@/lib/auth-client";
import { INVITATION_HEADER } from "@/lib/auth-headers";
import { useAction } from "@/lib/use-action";
import { oidcNameFn } from "@/server/functions/session";

const InvitePage = () => {
  const { id } = Route.useParams();
  const { error: providerError } = Route.useSearch();
  const providerName = Route.useLoaderData();
  const navigate = useNavigate();
  const session = authClient.useSession();
  const { busy, error, run } = useAction();

  /** Returns an error message, or navigates into the workspace on success. */
  const accept = async () => {
    const res = await authClient.organization.acceptInvitation({
      invitationId: id,
    });
    if (res.error) {
      return res.error.message ?? "This invitation is no longer valid.";
    }
    await authClient.organization.setActive({
      organizationId: res.data.invitation.organizationId,
    });
    await navigate({ to: "/" });
  };

  const signUpAndAccept = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    return run(async () => {
      const res = await authClient.signUp.email(
        {
          email: String(form.get("email")),
          name: String(form.get("name")),
          password: String(form.get("password")),
        },
        { headers: { [INVITATION_HEADER]: id } }
      );
      if (res.error) {
        return res.error.message ?? "Could not create your account.";
      }
      return accept();
    });
  };

  if (session.data) {
    return (
      <AuthCard
        description={`Signed in as ${session.data.user.email}.`}
        title="Join workspace"
      >
        <FormError error={error} />
        <Button className="w-full" disabled={busy} onClick={() => run(accept)}>
          Accept invitation
        </Button>
      </AuthCard>
    );
  }

  return (
    <AuthCard
      description="Create your account to join. Use the email address the invitation was sent to."
      title="You're invited"
    >
      <form method="post" onSubmit={signUpAndAccept}>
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
          <FormError error={error} />
          <SubmitButton busy={busy}>Create account and join</SubmitButton>
          <p className="text-muted-foreground text-center text-sm">
            Already have an account?{" "}
            <Link
              className="underline"
              search={{ redirect: `/invite/${id}` }}
              to="/login"
            >
              Sign in
            </Link>
          </p>
        </FieldGroup>
      </form>
      {providerName ? (
        <ProviderSignIn
          errorCode={providerError}
          errorPage={`/invite/${id}`}
          name={providerName}
          returnTo={`/invite/${id}`}
        />
      ) : null}
    </AuthCard>
  );
};

export const Route = createFileRoute("/invite/$id")({
  validateSearch: z.object({ error: z.string().optional() }),
  loader: () => oidcNameFn(),
  head: () => ({ meta: [{ title: "Invitation · Warpdock" }] }),
  component: InvitePage,
});
