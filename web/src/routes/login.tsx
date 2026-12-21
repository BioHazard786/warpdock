import { IconMail } from "@tabler/icons-react";
import { createFileRoute, redirect, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import type { FormEvent } from "react";
import { z } from "zod";

import { AuthCard } from "@/components/auth-card";
import { OtpField } from "@/components/otp-field";
import { PasswordInput } from "@/components/password-input";
import { ProviderSignIn } from "@/components/provider-sign-in";
import { FormError, LabeledField, SubmitButton } from "@/components/status";
import { FieldGroup } from "@/components/ui/field";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { authClient } from "@/lib/auth-client";
import { useAction } from "@/lib/use-action";
import { needsSetupFn, oidcNameFn } from "@/server/functions/session";

/** Only same-site paths, so ?redirect= cannot bounce users to another origin. */
const safeRedirect = (url: unknown) =>
  typeof url === "string" && url.startsWith("/") && !url.startsWith("//")
    ? url
    : "/";

const LoginPage = () => {
  const { error: providerError, redirect: to, step } = Route.useSearch();
  const providerName = Route.useLoaderData();
  const navigate = useNavigate();
  const { busy, error, run } = useAction();
  const [needsCode, setNeedsCode] = useState(step === "2fa");

  const signIn = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    return run(async () => {
      const res = await authClient.signIn.email({
        email: String(form.get("email")),
        password: String(form.get("password")),
      });
      if (res.error) {
        return res.error.message ?? "Sign-in failed.";
      }
      if ("twoFactorRedirect" in (res.data ?? {})) {
        setNeedsCode(true);
        return;
      }
      await navigate({ href: to });
    });
  };

  const verify = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const code = String(new FormData(e.currentTarget).get("code"));
    return run(async () => {
      const res = await authClient.twoFactor.verifyTotp({ code });
      if (res.error) {
        return res.error.message ?? "Invalid code.";
      }
      await navigate({ href: to });
    });
  };

  if (needsCode) {
    return (
      <AuthCard
        description="Enter the 6-digit code from your authenticator app."
        title="Two-factor authentication"
      >
        <form method="post" onSubmit={verify}>
          <FieldGroup>
            <LabeledField htmlFor="code" label="Code">
              <OtpField
                autoFocus
                id="code"
                invalid={Boolean(error)}
                key={error}
                name="code"
              />
            </LabeledField>
            <FormError error={error} />
            <SubmitButton busy={busy}>Verify</SubmitButton>
          </FieldGroup>
        </form>
      </AuthCard>
    );
  }

  return (
    <AuthCard title="Sign in">
      <form method="post" onSubmit={signIn}>
        <FieldGroup>
          <LabeledField htmlFor="email" label="Email">
            <InputGroup>
              <InputGroupAddon>
                <IconMail />
              </InputGroupAddon>
              <InputGroupInput
                autoComplete="email"
                autoFocus
                id="email"
                name="email"
                placeholder="you@example.com"
                required
                type="email"
              />
            </InputGroup>
          </LabeledField>
          <LabeledField htmlFor="password" label="Password">
            <PasswordInput
              autoComplete="current-password"
              id="password"
              name="password"
              required
            />
          </LabeledField>
          <FormError error={error} />
          <SubmitButton busy={busy}>Sign in</SubmitButton>
        </FieldGroup>
      </form>
      {providerName ? (
        <ProviderSignIn
          errorCode={providerError}
          errorPage={`/login?redirect=${encodeURIComponent(to)}`}
          name={providerName}
          returnTo={to}
        />
      ) : null}
    </AuthCard>
  );
};

export const Route = createFileRoute("/login")({
  validateSearch: z.object({
    error: z.string().optional(),
    redirect: z.string().optional().transform(safeRedirect),
    step: z.enum(["2fa"]).optional(),
  }),
  beforeLoad: async () => {
    if (await needsSetupFn()) {
      throw redirect({ to: "/setup" });
    }
  },
  loader: () => oidcNameFn(),
  head: () => ({ meta: [{ title: "Sign in · Warpdock" }] }),
  component: LoginPage,
});
