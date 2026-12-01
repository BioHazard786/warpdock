import { TanStackDevtools } from "@tanstack/react-devtools";
import { HotkeysProvider, detectPlatform } from "@tanstack/react-hotkeys";
import type { QueryClient } from "@tanstack/react-query";
import {
  HeadContent,
  Link,
  Outlet,
  Scripts,
  ScriptOnce,
  createRootRouteWithContext,
} from "@tanstack/react-router";
import type { ErrorComponentProps } from "@tanstack/react-router";
import { TanStackRouterDevtoolsPanel } from "@tanstack/react-router-devtools";
import { createIsomorphicFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import type { ReactNode } from "react";

import { buttonVariants } from "@/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@/components/ui/empty";
import { Toaster } from "@/components/ui/toast";
import { TooltipProvider } from "@/components/ui/tooltip";
import { THEME_SCRIPT } from "@/lib/theme";

import TanStackQueryDevtools from "../integrations/tanstack-query/devtools";

import appCss from "../styles.css?url";

interface MyRouterContext {
  queryClient: QueryClient;
}

const StatusView = ({
  children,
  code,
  title,
}: {
  children: ReactNode;
  code: number;
  title: string;
}) => (
  <main className="grid min-h-svh place-items-center p-6">
    <Empty className="max-w-md flex-none border-2 border-dashed py-12">
      <EmptyHeader>
        <span aria-hidden className="font-pixel text-6xl leading-none">
          {code}
        </span>
        <EmptyTitle className="font-serif text-xl">{title}</EmptyTitle>
        <EmptyDescription>{children}</EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Link className={buttonVariants({ variant: "outline" })} to="/">
          Back to stacks
        </Link>
      </EmptyContent>
    </Empty>
  </main>
);

/** Server and browser read the same user agent, so shortcut labels (⌘ or Ctrl) never differ. */
const userPlatform = createIsomorphicFn()
  .server(() => detectPlatform(getRequestHeader("user-agent") ?? ""))
  .client(() => detectPlatform(navigator.userAgent));

const Root = () => (
  <HotkeysProvider defaultOptions={{ platform: userPlatform() }}>
    <Outlet />
  </HotkeysProvider>
);

const NotFound = () => (
  <StatusView code={404} title="Page not found">
    That page does not exist, or it moved.
  </StatusView>
);

const ErrorView = ({ error }: ErrorComponentProps) => (
  <StatusView code={500} title="Something broke">
    {error instanceof Error ? error.message : "Try again in a moment."}
  </StatusView>
);

const RootDocument = ({ children }: { children: ReactNode }) => (
  <html lang="en" suppressHydrationWarning>
    <head>
      <HeadContent />
    </head>
    <body className="min-h-svh">
      <ScriptOnce>{THEME_SCRIPT}</ScriptOnce>
      <Toaster>
        <TooltipProvider>{children}</TooltipProvider>
      </Toaster>
      <TanStackDevtools
        config={{ position: "bottom-right" }}
        plugins={[
          { name: "Tanstack Router", render: <TanStackRouterDevtoolsPanel /> },
          TanStackQueryDevtools,
        ]}
      />
      <Scripts />
    </body>
  </html>
);

export const Route = createRootRouteWithContext<MyRouterContext>()({
  head: () => ({
    links: [
      { href: appCss, rel: "stylesheet" },
      {
        href: "/favicon-96x96.png",
        rel: "icon",
        sizes: "96x96",
        type: "image/png",
      },
      { href: "/favicon.svg", rel: "icon", type: "image/svg+xml" },
      { href: "/favicon.ico", rel: "shortcut icon" },
      {
        href: "/apple-touch-icon.png",
        rel: "apple-touch-icon",
        sizes: "180x180",
      },
      { href: "/site.webmanifest", rel: "manifest" },
    ],
    meta: [
      { charSet: "utf-8" },
      { content: "width=device-width, initial-scale=1", name: "viewport" },
      { content: "Warpdock", name: "apple-mobile-web-app-title" },
      { title: "Warpdock" },
    ],
  }),
  component: Root,
  errorComponent: ErrorView,
  notFoundComponent: NotFound,
  shellComponent: RootDocument,
});
