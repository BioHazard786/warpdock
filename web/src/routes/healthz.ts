import { createFileRoute } from "@tanstack/react-router";

import { healthz } from "@/server/healthz";

export const Route = createFileRoute("/healthz")({
  server: { handlers: { GET: healthz } },
});
