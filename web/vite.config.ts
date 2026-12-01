import babel from "@rolldown/plugin-babel";
import tailwindcss from "@tailwindcss/vite";
import { devtools } from "@tanstack/devtools-vite";
import { tanstackStart } from "@tanstack/react-start/plugin/vite";
import viteReact, { reactCompilerPreset } from "@vitejs/plugin-react";
import { nitro } from "nitro/vite";
import { defineConfig } from "vite";

const config = defineConfig({
  server: {
    port: Number(process.env.WARPDOCK_PORT) || 3000,
    // In production the reverse proxy does this: agents and browser streams go straight to the hub.
    proxy: Object.fromEntries(
      // Not plain "/agent": that prefix also matches the dashboard's /agents page.
      ["^/agent/", "/stream"].map((p) => [
        p,
        {
          target: `http://127.0.0.1:${process.env.WARPDOCK_HUB_PORT || 8080}`,
          ws: true,
        },
      ])
    ),
  },
  resolve: { tsconfigPaths: true },
  plugins: [
    devtools(),
    nitro({ preset: "bun", rollupConfig: { external: [/^@sentry\//] } }),
    tailwindcss(),
    tanstackStart(),
    viteReact(),
    babel({ presets: [reactCompilerPreset()] }),
  ],
});

export default config;
