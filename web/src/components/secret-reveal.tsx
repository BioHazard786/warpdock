import { IconCheck } from "@tabler/icons-react";
import type { ReactNode } from "react";

/** A freshly created secret and how to use it, as the last section of the card that made it. */
export const SecretReveal = ({
  children,
  description,
  title,
}: {
  children: ReactNode;
  description: string;
  title: string;
}) => (
  <output className="mt-6 flex min-w-0 flex-col gap-4 border-t pt-6">
    <span className="flex items-start gap-3">
      <span className="bg-up/15 text-up-ink grid size-8 shrink-0 place-items-center rounded-lg">
        <IconCheck className="size-4" />
      </span>
      <span className="flex min-w-0 flex-col gap-0.5 text-sm">
        <span className="font-medium">{title}</span>
        <span className="text-muted-foreground">{description}</span>
      </span>
    </span>
    {children}
  </output>
);
