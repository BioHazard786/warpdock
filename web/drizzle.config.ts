import { config } from "dotenv";
import { defineConfig } from "drizzle-kit";

config({ path: "../.env" });

export default defineConfig({
  dbCredentials: {
    url: process.env.WARPDOCK_DB_PATH ?? "./data/warpdock.db",
  },
  dialect: "sqlite",
  out: "./drizzle",
  schema: ["./src/db/auth-schema.ts", "./src/db/schema.ts"],
});
