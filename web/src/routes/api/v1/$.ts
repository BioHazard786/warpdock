import { createFileRoute } from "@tanstack/react-router";

import { db } from "@/db/index";
import { handleApi } from "@/server/api/v1";
import { hub } from "@/server/hub-client";

export const Route = createFileRoute("/api/v1/$")({
  server: {
    handlers: {
      GET: ({ request }) => handleApi(db, hub, request),
      POST: ({ request }) => handleApi(db, hub, request),
    },
  },
});
