import { describe, expect, it } from "vitest";

import { NAV, visibleNav } from "./nav";

const labels = (role: string | undefined) =>
  visibleNav(role).flatMap((g) => g.items.map((n) => n.label));

describe(visibleNav, () => {
  it("shows an owner everything", () => {
    expect(labels("owner")).toHaveLength(
      NAV.reduce((n, g) => n + g.items.length, 0)
    );
  });

  it("hides what a client may not read and drops groups left empty", () => {
    expect(labels("client")).not.toContain("Audit log");
    expect(labels("client")).not.toContain("Hosts");
    expect(labels("client")).not.toContain("Alerts");
    expect(labels("client")).not.toContain("Members");
    expect(labels("editor")).toContain("Alerts");
  });

  it("hides the audit log from a member limited to some stacks", () => {
    const shown = visibleNav("viewer", true).flatMap((g) =>
      g.items.map((n): string => n.label)
    );
    expect(shown).not.toContain("Audit log");
    expect(shown).toContain("Hosts");
  });

  it("gives every destination its own G-sequence key", () => {
    const keys = visibleNav("owner").flatMap((g) =>
      g.items.map((n): string => n.key)
    );
    expect(new Set(keys).size).toBe(keys.length);
  });
});
