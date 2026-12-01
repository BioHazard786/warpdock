import { IconBrightness } from "@tabler/icons-react";
import { useHotkey } from "@tanstack/react-hotkeys";

import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { toggleTheme } from "@/lib/theme";

/** Light/dark switch. D toggles it from anywhere outside a text field. */
export const ThemeToggle = () => {
  useHotkey("D", toggleTheme, {
    meta: { name: "Toggle theme" },
    requireReset: true,
  });
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            aria-keyshortcuts="d"
            aria-label="Toggle theme"
            onClick={toggleTheme}
            size="icon-sm"
            variant="ghost"
          />
        }
      >
        <IconBrightness />
      </TooltipTrigger>
      <TooltipContent>
        Toggle theme <Kbd>D</Kbd>
      </TooltipContent>
    </Tooltip>
  );
};
