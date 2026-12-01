import { createFileRoute } from "@tanstack/react-router";

import { healthz } from "@/server/healthz";

export const Route = createFileRoute("/api/healthz")({
  server: { handlers: { GET: healthz } },
});
