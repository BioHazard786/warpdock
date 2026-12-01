// How full something is, and from where that needs attention.
import type { Tone } from "./format";

export interface Usage {
  color: string;
  detail: string;
  label: string;
  percent: number;
}

const HIGH = 75;
const CRITICAL = 90;

export const usageLevel = (percent: number): { label: string; tone: Tone } => {
  if (percent >= CRITICAL) {
    return { label: "critical", tone: "down" };
  }
  return percent >= HIGH
    ? { label: "high", tone: "degraded" }
    : { label: "ok", tone: "up" };
};

export const share = (used: number, total: number) =>
  total > 0 ? Math.min((used / total) * 100, 100) : 0;
