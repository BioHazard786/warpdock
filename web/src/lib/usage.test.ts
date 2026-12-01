import { describe, expect, it } from "vitest";

import { share, usageLevel } from "./usage";

describe("usage", () => {
  it("asks for attention at 75% and 90%", () => {
    expect([74.9, 75, 89.9, 90].map((p) => usageLevel(p).tone)).toEqual([
      "up",
      "degraded",
      "degraded",
      "down",
    ]);
  });

  it("shares of nothing are nothing", () => {
    expect(share(5, 0)).toBe(0);
    expect(share(5, 10)).toBe(50);
  });
});
