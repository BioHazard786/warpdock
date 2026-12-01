import { defineConfig } from "oxlint";
import core from "ultracite/oxlint/core";
import drizzle from "ultracite/oxlint/drizzle";
import { jsPluginSettings, selectJsPlugins } from "ultracite/oxlint/js-plugins";
import react from "ultracite/oxlint/react";
import shadcn from "ultracite/oxlint/shadcn";
import tanstack from "ultracite/oxlint/tanstack";
import tanstackJsPlugins from "ultracite/oxlint/tanstack/js-plugins";
import vitest from "ultracite/oxlint/vitest";

const jsPlugins = selectJsPlugins(["react-doctor"]);

export default defineConfig({
  env: core.env,
  extends: [
    core,
    react,
    tanstack,
    vitest,
    drizzle,
    jsPlugins,
    tanstackJsPlugins,
    shadcn,
  ],
  // shadcn/ui sources are vendored with upstream style; don't lint them.
  ignorePatterns: [
    ...core.ignorePatterns,
    "src/components/ui/**",
    "src/hooks/use-highlighted-code.ts",
    "src/hooks/use-mobile.ts",
    "src/lib/highlighter.tsx",
    ".agents/**",
    ".claude/**",
  ],
  jsPlugins: [...jsPlugins.jsPlugins, ...shadcn.jsPlugins],
  rules: {
    // Pages tune component typography (mono labels, pixel numerals) on purpose.
    "shadcn/no-restyle": "off",
  },
  settings: jsPluginSettings,
});
