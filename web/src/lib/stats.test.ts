import { describe, expect, it } from "vitest";

import { addSample, MAX_POINTS } from "./stats";
import type { Point } from "./stats";

const sample = (rx: number) => ({
  cpu: 5,
  memory: 100,
  memoryLimit: 1000,
  rx,
  tx: 0,
});

describe(addSample, () => {
  it("turns byte counters into a rate, and survives a restart", () => {
    let points: Point[] = [];
    for (const [rx, t] of [
      [1000, 0],
      [3000, 2000],
      [10, 3000],
    ]) {
      points = addSample(points, sample(rx), t);
    }
    expect(points.map((p) => p.net)).toStrictEqual([0, 1000, 0]);
  });

  it("keeps received and sent apart", () => {
    const first = addSample([], { ...sample(0), tx: 0 }, 0);
    const [, second] = addSample(first, { ...sample(4000), tx: 1000 }, 2000);
    expect(second).toMatchObject({ in: 2000, net: 2500, out: 500 });
  });

  it("keeps the last three minutes", () => {
    let points: Point[] = [];
    for (let i = 0; i < MAX_POINTS + 5; i += 1) {
      points = addSample(points, sample(i), i * 1000);
    }
    expect(points).toHaveLength(MAX_POINTS);
    expect(points[0]?.t).toBe(5000);
  });
});
