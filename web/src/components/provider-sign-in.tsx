import { FormError } from "@/components/status";
import { Button } from "@/components/ui/button";
import { authClient } from "@/lib/auth-client";
import { OIDC_PROVIDER } from "@/lib/auth-headers";
import { useAction } from "@/lib/use-action";

/** Only our own words: the URL's error text is anyone's to write. */
const failure = (code: string, name: string) => {
  if (code === "SIGNUP_DENIED") {
    return `There is no open invitation for the email ${name} gave us, or ${name} has not verified it. Ask for an invitation.`;
  }
  if (code === "account_not_linked") {
    return `${name} has not verified this email, so it cannot be joined to your account. Sign in with your password.`;
  }
  return `Sign-in with ${name} failed. Try again.`;
};

export const ProviderSignIn = ({
  errorCode,
  errorPage,
  name,
  returnTo,
}: {
  errorCode: string | undefined;
  errorPage: string;
  name: string;
  returnTo: string;
}) => {
  const { busy, error, run } = useAction();
  const start = () =>
    run(async () => {
      // On success the client sends the browser to the provider.
      const res = await authClient.signIn.social({
        callbackURL: returnTo,
        errorCallbackURL: errorPage,
        provider: OIDC_PROVIDER,
      });
      return res.error
        ? (res.error.message ?? `Could not reach ${name}.`)
        : undefined;
    });

  return (
    <div className="mt-4 flex flex-col gap-3 border-t pt-4">
      <FormError
        error={error ?? (errorCode ? failure(errorCode, name) : undefined)}
      />
      <Button
        className="w-full"
        disabled={busy}
        onClick={start}
        type="button"
        variant="outline"
      >
        Continue with {name}
      </Button>
    </div>
  );
};
