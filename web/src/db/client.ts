import type { Database } from "bun:sqlite";

import { drizzle } from "drizzle-orm/bun-sqlite";

import * as authSchema from "./auth-schema";
import * as appSchema from "./schema";

export const schema = { ...authSchema, ...appSchema };

export const createDb = (sqlite: Database) => drizzle(sqlite, { schema });

export type Db = ReturnType<typeof createDb>;
