import { GithubIcon } from "@/components/brand-icons";
import { buttonVariants } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";

export const REPO_URL = "https://github.com/BioHazard786/warpdock";

export const GithubLink = () => (
  <Tooltip>
    <TooltipTrigger
      render={
        <a
          aria-label="Warpdock on GitHub"
          className={buttonVariants({ size: "icon-sm", variant: "ghost" })}
          href={REPO_URL}
          rel="noopener noreferrer"
          target="_blank"
        />
      }
    >
      <GithubIcon />
    </TooltipTrigger>
    <TooltipContent>Open source on GitHub</TooltipContent>
  </Tooltip>
);
