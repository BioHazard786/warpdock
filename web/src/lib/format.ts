// Client-safe display helpers.
export type Tone =
  | "up"
  | "down"
  | "degraded"
  | "maintenance"
  | "pending"
  | "paused";

const STATUS: Record<string, { label: string; tone: Tone }> = {
  degraded: { label: "Degraded", tone: "degraded" },
  down: { label: "Down", tone: "down" },
  maintenance: { label: "Maintenance", tone: "maintenance" },
  paused: { label: "Paused", tone: "paused" },
  pending: { label: "Pending", tone: "pending" },
  up: { label: "Up", tone: "up" },
};

export const statusMeta = (status: string) => STATUS[status] ?? STATUS.pending;

export const TONE_DOT: Record<Tone, string> = {
  degraded: "bg-degraded",
  down: "bg-down",
  maintenance: "bg-maintenance",
  paused: "bg-paused",
  pending: "bg-pending",
  up: "bg-up",
};

/** Badge colours per tone, in shadcn's custom badge style: soft fill, strong text. */
export const TONE_BADGE: Record<Tone, string> = {
  degraded: "bg-degraded/15 text-degraded-ink dark:bg-degraded/20",
  down: "bg-down/10 text-down-ink dark:bg-down/20",
  maintenance: "bg-maintenance/10 text-maintenance-ink dark:bg-maintenance/20",
  paused: "bg-secondary text-secondary-foreground",
  pending: "bg-secondary text-secondary-foreground",
  up: "bg-up/10 text-up-ink dark:bg-up/20",
};

/** Docker's container state (and health check, when it has one) in the status colours. */
export const containerStatus = (state: string, health?: string) => {
  if (state !== "running") {
    return state === "restarting" ? "degraded" : "paused";
  }
  if (health === "unhealthy") {
    return "down";
  }
  return health === "starting" ? "pending" : "up";
};

/** The worst container decides the stack's status. */
export const stackStatus = (
  containers: { health?: string; state: string }[]
): Tone => {
  const all = new Set<Tone>(
    containers.map((c) => containerStatus(c.state, c.health))
  );
  for (const status of ["down", "degraded", "pending", "up"] as const) {
    if (all.has(status)) {
      return status;
    }
  }
  return "paused";
};

const BYTE_UNITS = ["B", "KB", "MB", "GB", "TB"] as const;

/** 1536 -> "1.5 KB" (powers of 1024, at most one decimal). */
export const formatBytes = (bytes: number) => {
  let n = bytes;
  let i = 0;
  while (n >= 1024 && i < BYTE_UNITS.length - 1) {
    n /= 1024;
    i += 1;
  }
  return `${Math.round(n * 10) / 10} ${BYTE_UNITS[i]}`;
};

const UNITS = [
  { ms: 86_400_000, suffix: "d" },
  { ms: 3_600_000, suffix: "h" },
  { ms: 60_000, suffix: "m" },
] as const;

export const relativeTime = (
  ts: number | Date | null | undefined,
  now = Date.now()
) => {
  if (ts === null || ts === undefined) {
    return "never";
  }
  const diff = now - (ts instanceof Date ? ts.getTime() : ts);
  for (const unit of UNITS) {
    const n = Math.floor(Math.abs(diff) / unit.ms);
    if (n > 0) {
      return diff > 0 ? `${n}${unit.suffix} ago` : `in ${n}${unit.suffix}`;
    }
  }
  return "just now";
};

/** "2d 2h": the two largest units, at least a minute. */
export const formatDuration = (ms: number) => {
  let rest = Math.max(ms, 60_000);
  const parts: string[] = [];
  for (const unit of UNITS) {
    const n = Math.floor(rest / unit.ms);
    rest -= n * unit.ms;
    if (n > 0) {
      parts.push(`${n}${unit.suffix}`);
    }
  }
  return parts.slice(0, 2).join(" ");
};

const NON_SLUG = /[^a-z\d]+/gu;
const EDGE_DASHES = /^-|-$/gu;

export const slugify = (name: string) =>
  name.toLowerCase().replaceAll(NON_SLUG, "-").replaceAll(EDGE_DASHES, "") ||
  "workspace";
