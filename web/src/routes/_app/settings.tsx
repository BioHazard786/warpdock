import { useQueryClient, useSuspenseQuery } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import type { FormEvent } from "react";

import { ApiKeys } from "@/components/api-keys";
import { CopyField } from "@/components/copy-field";
import { EntityAvatar } from "@/components/entity-avatar";
import { OtpField } from "@/components/otp-field";
import { PasswordInput } from "@/components/password-input";
import { Qr } from "@/components/qr";
import {
  FormError,
  LabeledField,
  PageHeader,
  Section,
  SubmitButton,
} from "@/components/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldGroup } from "@/components/ui/field";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { toast } from "@/components/ui/toast";
import { authClient } from "@/lib/auth-client";
import { sessionQuery } from "@/lib/queries";
import { useAction } from "@/lib/use-action";
import { oidcNameFn } from "@/server/functions/session";

const secretOf = (uri: string) => new URL(uri).searchParams.get("secret") ?? "";

/** Groups of four, as authenticator apps show a key. */
const grouped = (secret: string) => secret.replaceAll(/.{4}(?=.)/gu, "$& ");

const TwoFactor = ({ enabled }: { enabled: boolean }) => {
  const queryClient = useQueryClient();
  const [setup, setSetup] = useState<{
    backupCodes: string[];
    totpURI: string;
  }>();
  // Bumped after a wrong code so the field starts empty again.
  const [attempts, setAttempts] = useState(0);
  const { busy, error, run } = useAction();

  const start = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const password = String(new FormData(e.currentTarget).get("password"));
    return run(async () => {
      const res = enabled
        ? await authClient.twoFactor.disable({ password })
        : await authClient.twoFactor.enable({ password });
      if (res.error) {
        return res.error.message ?? "Failed";
      }
      if (enabled) {
        toast.add({
          title: "Two-factor authentication disabled",
          type: "success",
        });
        await queryClient.invalidateQueries({ queryKey: ["session"] });
        return;
      }
      setSetup(res.data as { backupCodes: string[]; totpURI: string });
    });
  };

  const confirm = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const code = String(new FormData(e.currentTarget).get("code"));
    const res = await authClient.twoFactor.verifyTotp({ code });
    if (res.error) {
      toast.add({ title: res.error.message ?? "Invalid code", type: "error" });
      setAttempts((n) => n + 1);
      return;
    }
    toast.add({ title: "Two-factor authentication is on", type: "success" });
    setSetup(undefined);
    await queryClient.invalidateQueries({ queryKey: ["session"] });
  };

  if (setup) {
    return (
      <form method="post" onSubmit={confirm}>
        <FieldGroup>
          <div className="bg-card overflow-hidden rounded-3xl border">
            <div className="flex flex-col gap-6 p-5 sm:flex-row sm:items-center sm:p-6">
              <Qr
                alt="QR code for your authenticator app"
                className="self-center sm:self-auto"
                value={setup.totpURI}
              />
              <div className="flex min-w-0 flex-1 flex-col gap-4">
                <div className="flex flex-col gap-1">
                  <p className="font-serif text-xl">
                    Scan with your authenticator app
                  </p>
                  <p className="text-muted-foreground text-sm">
                    Or enter the key by hand, or open the link on your phone.
                  </p>
                </div>
                <CopyField value={secretOf(setup.totpURI)}>
                  {grouped(secretOf(setup.totpURI))}
                </CopyField>
                <CopyField value={setup.totpURI} />
              </div>
            </div>
            <div className="flex flex-col gap-3 border-t p-5 sm:p-6">
              <p className="text-sm font-medium">
                Backup codes{" "}
                <span className="text-muted-foreground font-normal">
                  Each works once if you lose your phone.
                </span>
              </p>
              <CopyField value={setup.backupCodes.join("\n")}>
                <span className="grid grid-cols-2 gap-x-6 gap-y-1 sm:grid-cols-5">
                  {setup.backupCodes.map((code) => (
                    <span key={code}>{code}</span>
                  ))}
                </span>
              </CopyField>
            </div>
          </div>
          <LabeledField htmlFor="totp-code" label="Code from your app">
            <OtpField id="totp-code" key={attempts} name="code" />
          </LabeledField>
          <Field orientation="horizontal">
            <Button type="submit">Confirm and turn on</Button>
            <Button
              onClick={() => setSetup(undefined)}
              type="button"
              variant="ghost"
            >
              Cancel
            </Button>
          </Field>
        </FieldGroup>
      </form>
    );
  }
  return (
    <form className="max-w-sm" method="post" onSubmit={start}>
      <FieldGroup>
        <LabeledField htmlFor="tf-password" label="Confirm your password">
          <PasswordInput
            autoComplete="current-password"
            id="tf-password"
            name="password"
            required
          />
        </LabeledField>
        <FormError error={error} />
        <Field orientation="horizontal">
          <SubmitButton
            busy={busy}
            variant={enabled ? "destructive" : "default"}
          >
            {enabled ? "Turn off two-factor" : "Set up two-factor"}
          </SubmitButton>
        </Field>
      </FieldGroup>
    </form>
  );
};

const SettingsPage = () => {
  const { data: session } = useSuspenseQuery(sessionQuery);
  const providerName = Route.useLoaderData();
  if (!session) {
    return null;
  }
  return (
    <>
      <PageHeader title="Account settings" />
      <Section className="mb-10" title="Profile">
        <Item variant="outline">
          <ItemMedia>
            <EntityAvatar className="size-10" name={session.user.name} />
          </ItemMedia>
          <ItemContent>
            <ItemTitle>{session.user.name}</ItemTitle>
            <ItemDescription>{session.user.email}</ItemDescription>
          </ItemContent>
          {session.user.isAdmin ? (
            <ItemActions>
              <Badge variant="secondary">Instance admin</Badge>
            </ItemActions>
          ) : null}
        </Item>
      </Section>
      <Card className="mb-10">
        <CardHeader>
          <CardTitle>Two-factor authentication</CardTitle>
          <CardDescription>
            {session.user.twoFactorEnabled
              ? "On. You will be asked for a code at sign-in."
              : "Off."}
            {providerName
              ? ` Signing in with ${providerName} does not ask for this code; turn on two-factor there as well.`
              : null}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <TwoFactor enabled={session.user.twoFactorEnabled} />
        </CardContent>
      </Card>
      <ApiKeys />
    </>
  );
};

export const Route = createFileRoute("/_app/settings")({
  loader: () => oidcNameFn(),
  head: () => ({ meta: [{ title: "Settings · Warpdock" }] }),
  component: SettingsPage,
});
