import { describe, expect, it } from "vitest";

import { compatNotice, methodMissing } from "./agent-version";

describe("agent version", () => {
  it("tells an old agent from other failures", () => {
    expect(methodMissing(new Error('unknown method "backups"'))).toBeTruthy();
    expect(methodMissing(new Error("The host is offline."))).toBeFalsy();
    expect(methodMissing("unknown method")).toBeFalsy();
  });

  it("says something only when the versions differ", () => {
    expect(compatNotice("behind", "v0.4.0")).toContain("older than the panel");
    expect(compatNotice("ahead", "v0.7.0")).toContain("update the panel first");
    expect(compatNotice("ok")).toBeNull();
    expect(compatNotice("unknown")).toBeNull();
    expect(compatNotice(undefined)).toBeNull();
  });
});
