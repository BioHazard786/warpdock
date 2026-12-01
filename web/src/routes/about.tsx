import { IconExternalLink } from "@tabler/icons-react";
import { createFileRoute } from "@tanstack/react-router";

import { AsciiLogo } from "@/components/ascii-logo";
import { GithubIcon } from "@/components/brand-icons";
import { SiteFooter } from "@/components/site-footer";
import { Section } from "@/components/status";
import { ThemeToggle } from "@/components/theme-toggle";

const GITHUB = "https://github.com/BioHazard786";

const link =
  "inline-flex items-center gap-1 underline underline-offset-4 hover:text-foreground";

const AboutPage = () => (
  <div className="relative flex min-h-svh flex-col">
    <div className="absolute top-4 right-4">
      <ThemeToggle />
    </div>
    <main className="mx-auto flex w-full max-w-3xl flex-1 flex-col gap-10 px-4 pt-16 pb-16 sm:px-6 sm:pt-20">
      <section className="flex flex-col gap-5">
        <AsciiLogo />
        <div className="flex flex-col gap-2">
          <h1 className="font-serif text-2xl tracking-tight text-balance sm:text-3xl">
            Deploy without fear.
          </h1>
          <p className="text-muted-foreground text-base leading-relaxed text-pretty">
            A self-hosted Docker manager that cannot own your server, and undoes
            a bad deploy, data included.
          </p>
        </div>
      </section>
      <Section title="The Warp family">
        <p className="text-muted-foreground text-sm leading-relaxed">
          Warpdock is part of Warp, a family of small open-source tools. See
          them all at{" "}
          <a
            href="https://warplabs.info"
            target="_blank"
            rel="noopener noreferrer"
            className={link}
          >
            warplabs.info <IconExternalLink className="size-3.5" />
          </a>
          , or read the{" "}
          <a
            href={`${GITHUB}/warpdock`}
            target="_blank"
            rel="noopener noreferrer"
            className={link}
          >
            <GithubIcon className="size-3.5" /> Warpdock source
          </a>
          .
        </p>
      </Section>
      <Section title="The developer">
        <p className="text-muted-foreground text-sm leading-relaxed">
          Built and maintained by Mohd Zaid (
          <a
            className={link}
            href={GITHUB}
            rel="noopener noreferrer"
            target="_blank"
          >
            @BioHazard786
          </a>
          ). Everything here is open source: bug reports, ideas and pull
          requests are welcome.
        </p>
      </Section>
    </main>
    <div className="mx-auto w-full max-w-3xl px-4 pb-8 sm:px-6">
      <SiteFooter />
    </div>
  </div>
);

export const Route = createFileRoute("/about")({
  head: () => ({ meta: [{ title: "About · Warpdock" }] }),
  component: AboutPage,
});
