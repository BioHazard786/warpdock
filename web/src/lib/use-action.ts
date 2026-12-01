import { useState } from "react";

const messageOf = (error: unknown) =>
  error instanceof Error ? error.message : "Something went wrong.";

/**
 * Busy/error state for a form action. The action returns an error message to show,
 * or nothing on success; thrown errors (e.g. network) are shown too, and busy always resets.
 */
export const useAction = () => {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const run = async (action: () => Promise<string | undefined>) => {
    setBusy(true);
    setError(undefined);
    // No try/finally: React Compiler cannot lower it, so both paths reset explicitly.
    const message = await action().catch(messageOf);
    setBusy(false);
    setError(message);
  };
  return { busy, error, run };
};
