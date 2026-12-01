import { describe, expect, it } from "vitest";

import {
  containerStatus,
  formatBytes,
  formatDuration,
  relativeTime,
  slugify,
  statusMeta,
} from "./format";

describe("formatting", () => {
  it("describes time relative to now", () => {
    const now = 1_000_000_000;
    expect(relativeTime(now - 5000, now)).toBe("just now");
    expect(relativeTime(now - 3 * 60_000, now)).toBe("3m ago");
    expect(relativeTime(now - 5 * 3_600_000, now)).toBe("5h ago");
    expect(relativeTime(now - 2 * 86_400_000, now)).toBe("2d ago");
    expect(relativeTime(null, now)).toBe("never");
  });

  it("counts down to upcoming moments", () => {
    expect(relativeTime(1000 + 3 * 86_400_000, 1000)).toBe("in 3d");
    expect(relativeTime(1000 + 5 * 60_000, 1000)).toBe("in 5m");
  });

  it("maps every status to a label and tone, including unknown ones", () => {
    expect(statusMeta("up")).toMatchObject({ label: "Up", tone: "up" });
    expect(statusMeta("down")).toMatchObject({ label: "Down", tone: "down" });
    expect(statusMeta("paused").label).toBe("Paused");
    expect(statusMeta("weird").tone).toBe("pending");
  });

  it("colours containers by state and health", () => {
    expect(containerStatus("running")).toBe("up");
    expect(containerStatus("running", "healthy")).toBe("up");
    expect(containerStatus("running", "starting")).toBe("pending");
    expect(containerStatus("running", "unhealthy")).toBe("down");
    expect(containerStatus("restarting")).toBe("degraded");
    expect(containerStatus("exited")).toBe("paused");
  });

  it("formats byte counts", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(5 * 1024 ** 3)).toBe("5 GB");
  });
});

describe(slugify, () => {
  it("makes URL-safe slugs and falls back when nothing is left", () => {
    expect(slugify("Acme Inc. — Prod!")).toBe("acme-inc-prod");
    expect(slugify("  ")).toBe("workspace");
  });
});

describe(formatDuration, () => {
  it("keeps the two largest units", () => {
    expect(formatDuration(30_000)).toBe("1m");
    expect(formatDuration(45 * 60_000)).toBe("45m");
    expect(formatDuration(3 * 3_600_000)).toBe("3h");
    expect(formatDuration(90 * 60_000)).toBe("1h 30m");
    expect(formatDuration(50 * 3_600_000)).toBe("2d 2h");
  });
});
