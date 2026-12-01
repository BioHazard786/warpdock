import { describe, expect, it } from "vitest";

import { createRateLimiter } from "./rate-limit";

describe(createRateLimiter, () => {
  it("allows up to the limit per key per window, then resets", () => {
    let now = 0;
    const limit = createRateLimiter({ max: 2, windowMs: 1000, now: () => now });
    expect(limit("a")).toBe(true);
    expect(limit("a")).toBe(true);
    expect(limit("a")).toBe(false);
    expect(limit("b")).toBe(true);
    now = 1000;
    expect(limit("a")).toBe(true);
  });
});
