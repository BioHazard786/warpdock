import { createServerFn } from "@tanstack/react-start";

import { db } from "@/db/index";

import { listAudit } from "../domain/audit";
import { actorMiddleware } from "../middleware";

export const listAuditFn = createServerFn({ method: "GET" })
  .middleware([actorMiddleware])
  .handler(({ context }) => listAudit(db, context.actor));
