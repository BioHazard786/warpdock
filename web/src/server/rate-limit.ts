/** Fixed-window in-memory limiter. shortcut: per-process memory, fine for one web container; move to SQLite if you scale out. */
export const createRateLimiter = ({
  max,
  windowMs,
  now = Date.now,
}: {
  max: number;
  windowMs: number;
  now?: () => number;
}) => {
  const hits = new Map<string, { count: number; resetAt: number }>();
  return (key: string): boolean => {
    const t = now();
    const entry = hits.get(key);
    if (!entry || t >= entry.resetAt) {
      if (hits.size > 10_000) {
        hits.clear();
      }
      hits.set(key, { count: 1, resetAt: t + windowMs });
      return true;
    }
    entry.count += 1;
    return entry.count <= max;
  };
};
