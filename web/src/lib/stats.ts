// A container's live resource use (engine/internal/agent: one sample about every second).

export interface Sample {
  cpu: number;
  memory: number;
  memoryLimit: number;
  /** Bytes since the container started. */
  rx: number;
  tx: number;
}

export interface Point {
  cpu: number;
  /** Bytes per second received. */
  in: number;
  memory: number;
  memoryLimit: number;
  /** Bytes per second, received and sent together. */
  net: number;
  /** Bytes per second sent. */
  out: number;
  rx: number;
  t: number;
  tx: number;
}

/** Three minutes at a sample a second. */
export const MAX_POINTS = 180;
export const WINDOW_MS = MAX_POINTS * 1000;

export const addSample = (
  points: Point[],
  sample: Sample,
  now: number
): Point[] => {
  const last = points.at(-1);
  const seconds = last ? (now - last.t) / 1000 : 0;
  // A restart resets the counters: no rate for that step.
  const ok =
    last !== undefined &&
    seconds > 0 &&
    sample.rx >= last.rx &&
    sample.tx >= last.tx;
  const rate = (current: number, previous: number) =>
    ok ? (current - previous) / seconds : 0;
  const rxRate = rate(sample.rx, last?.rx ?? 0);
  const txRate = rate(sample.tx, last?.tx ?? 0);
  return [
    ...points,
    {
      cpu: sample.cpu,
      in: rxRate,
      memory: sample.memory,
      memoryLimit: sample.memoryLimit,
      net: rxRate + txRate,
      out: txRate,
      rx: sample.rx,
      t: now,
      tx: sample.tx,
    },
  ].slice(-MAX_POINTS);
};

/** The highest value of one figure over the window, 0 when there is none. */
export const peak = (points: Point[], key: "cpu" | "memory" | "net") => {
  let max = 0;
  for (const p of points) {
    max = Math.max(max, p[key]);
  }
  return max;
};
