import { describe, expect, it } from "vitest";

import { isFilePath } from "./file-path";

describe(isFilePath, () => {
  it("accepts names and paths inside the stack", () => {
    for (const ok of [".env", "compose.yaml", "conf/nginx.conf", "a/b/c/d/e"]) {
      expect(isFilePath(ok)).toBeTruthy();
    }
  });

  it("refuses what the agent refuses", () => {
    for (const bad of [
      "",
      ".",
      "/etc/passwd",
      "../x",
      "a/../../x",
      "a//b",
      "a\\b",
      ".git/config",
      "a/.git/x",
      ".data.failed-1/x",
      ".data.replaced-1/x",
      "a/b/c/d/e/f",
    ]) {
      expect(isFilePath(bad)).toBeFalsy();
    }
  });
});
