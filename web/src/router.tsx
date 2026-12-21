import { createRouter as createTanStackRouter } from "@tanstack/react-router";
import { setupRouterSsrQueryIntegration } from "@tanstack/react-router-ssr-query";
import { getGlobalStartContext } from "@tanstack/react-start";

import { RouteError } from "./components/route-error";
import { getContext } from "./integrations/tanstack-query/root-provider";
import { routeTree } from "./routeTree.gen";

export function getRouter() {
  const context = getContext();

  // Server: the per-request values from src/start.ts. Client: undefined.
  const start = getGlobalStartContext() as { nonce?: string } | undefined;
  const router = createTanStackRouter({
    routeTree,
    context,
    ssr: { nonce: start?.nonce },
    scrollRestoration: true,
    // The app shell scrolls inside its panel, not the window.
    scrollToTopSelectors: ["#app-scroll"],
    defaultPreload: "intent",
    defaultPreloadStaleTime: 0,
    defaultErrorComponent: RouteError,
  });

  setupRouterSsrQueryIntegration({ router, queryClient: context.queryClient });

  return router;
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof getRouter>;
  }
}
