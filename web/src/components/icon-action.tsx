import type { ComponentProps } from "react";

import { Button } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";

/** An icon-only button whose label shows as a tooltip. */
export const IconAction = ({
  children,
  label,
  size = "icon-sm",
  variant = "ghost",
  ...props
}: ComponentProps<typeof Button> & { label: string }) => (
  <Tooltip>
    <TooltipTrigger
      render={
        <Button aria-label={label} size={size} variant={variant} {...props} />
      }
    >
      {children}
    </TooltipTrigger>
    <TooltipContent>{label}</TooltipContent>
  </Tooltip>
);
