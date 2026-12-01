import { Link } from "@tanstack/react-router";

import { REPO_URL } from "@/components/github-link";
import { Marker, MarkerContent } from "@/components/ui/marker";

/** The footer every warp tool ends with. */
export const SiteFooter = () => (
  <footer className="w-full print:hidden">
    <Marker className="font-mono text-xs" variant="separator">
      <MarkerContent>
        warpdock · <Link to="/about">about</Link> ·{" "}
        <a href={REPO_URL} rel="noopener noreferrer" target="_blank">
          open source
        </a>
      </MarkerContent>
    </Marker>
  </footer>
);
