import { sql } from "drizzle-orm";

import { db } from "@/db/index";

/** 200 only while the database answers. */
export const healthz = () => {
  db.run(sql`select 1`);
  return Response.json({ status: "ok" });
};
