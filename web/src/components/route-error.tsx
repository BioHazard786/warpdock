import { IconLock, IconMoodSad } from "@tabler/icons-react";
import { Link } from "@tanstack/react-router";
import type { ErrorComponentProps } from "@tanstack/react-router";

import { EmptyState } from "@/components/status";
import { buttonVariants } from "@/components/ui/button";
import { isForbidden } from "@/server/domain/actor";

/** A page that failed to load, shown inside the app where the page would have been. */
export const RouteError = ({ error }: ErrorComponentProps) => {
  const forbidden = isForbidden(error);
  return (
    <EmptyState
      action={
        <Link className={buttonVariants({ variant: "outline" })} to="/">
          Back to stacks
        </Link>
      }
      icon={forbidden ? IconLock : IconMoodSad}
      title={forbidden ? "No access" : "Something broke"}
    >
      {error instanceof Error ? error.message : "Try again in a moment."}
    </EmptyState>
  );
};
