import type { ReactNode } from "react";

import { AsciiLogo } from "@/components/ascii-logo";
import { SiteFooter } from "@/components/site-footer";
import { ThemeToggle } from "@/components/theme-toggle";
import { Card, CardContent } from "@/components/ui/card";

export const AuthCard = ({
  children,
  description,
  title,
}: {
  children: ReactNode;
  description?: ReactNode;
  title: string;
}) => (
  <main className="relative flex min-h-svh flex-col items-center justify-center gap-8 px-4 py-16">
    <div className="absolute top-4 right-4">
      <ThemeToggle />
    </div>
    <AsciiLogo className="max-w-xl" />
    <div className="flex w-full max-w-sm flex-col gap-5">
      <div className="flex flex-col gap-2 text-center">
        <h1 className="font-serif text-2xl tracking-tight text-balance">
          {title}
        </h1>
        {description ? (
          <p className="text-muted-foreground text-sm text-pretty">
            {description}
          </p>
        ) : null}
      </div>
      <Card>
        <CardContent>{children}</CardContent>
      </Card>
      <SiteFooter />
    </div>
  </main>
);
