import { describe, expect, it } from "vitest";

import { byDay } from "./days";

describe(byDay, () => {
  it("splits where the UTC day changes and keeps the order", () => {
    const items = [
      "2026-12-02T23:59:00Z",
      "2026-12-02T08:00:00Z",
      "2026-12-01T12:00:00Z",
    ];
    expect(byDay(items, (s) => new Date(s), false)).toStrictEqual([
      ["2026-12-02T23:59:00Z", "2026-12-02T08:00:00Z"],
      ["2026-12-01T12:00:00Z"],
    ]);
  });

  it("gives nothing for nothing", () => {
    expect(byDay([], () => new Date(0), false)).toStrictEqual([]);
  });
});
