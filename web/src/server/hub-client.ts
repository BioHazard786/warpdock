// The web app's only door to agents: the hub's internal API (protocol/PROTOCOL.md §4).
// Callers check the user's permissions and the agent's organization first.
import type { Compat } from "@/lib/agent-version";

import { hubUrl, internalKey } from "./env";

/** The hub or agent refused; `status` is the hub's HTTP status (502 refused, 503 offline, 504 timeout). */
export class HubError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "HubError";
    this.status = status;
  }
}

const REFUSED = 502;
const OFFLINE = 503;
const TIMEOUT = 504;
// The hub's own per-method timeouts are the real limit; this only stops a stuck socket.
const DEPLOY_TIMEOUT_MS = 31 * 60_000;
const TICKET_TIMEOUT_MS = 10_000;

const post = async <T>(path: string, body: unknown, timeoutMs: number) => {
  const res = await fetch(`${hubUrl()}${path}`, {
    body: JSON.stringify(body),
    headers: {
      Authorization: `Bearer ${internalKey()}`,
      "Content-Type": "application/json",
    },
    method: "POST",
    signal: AbortSignal.timeout(timeoutMs),
  }).catch((error: unknown) => {
    if (error instanceof Error && error.name === "TimeoutError") {
      throw new HubError("The host did not answer in time.", TIMEOUT);
    }
    throw new HubError("The hub is not reachable.", OFFLINE);
  });
  const json = (await res.json().catch(() => null)) as
    | (T & { error?: string })
    | null;
  if (!res.ok) {
    const fallback =
      res.status === OFFLINE
        ? "The host is offline."
        : `Hub returned HTTP ${res.status}`;
    throw new HubError(json?.error ?? fallback, res.status);
  }
  if (!json) {
    throw new HubError("The hub's answer was cut off.", REFUSED);
  }
  return json;
};

export interface Hub {
  call: (
    agentId: string,
    method: string,
    params: object,
    timeoutMs?: number
  ) => Promise<unknown>;
  ticket: (
    agentId: string,
    method: "logs" | "exec" | "deploy" | "stats",
    params: object
  ) => Promise<string>;
  /** How the connected agent's version stands against the hub's; "unknown" when it cannot be told. */
  compat: (agentId: string) => Promise<Compat>;
}

export const hub: Hub = {
  call: async (agentId, method, params, timeoutMs = DEPLOY_TIMEOUT_MS) => {
    const res = await post<{ result: unknown }>(
      `/internal/agents/${encodeURIComponent(agentId)}/call`,
      { method, params },
      timeoutMs
    );
    return res.result;
  },
  ticket: async (agentId, method, params) => {
    const res = await post<{ ticket: string }>(
      "/internal/streams",
      { agent: agentId, method, params },
      TICKET_TIMEOUT_MS
    );
    return res.ticket;
  },
  compat: async (agentId) => {
    const res = await fetch(`${hubUrl()}/internal/agents`, {
      headers: { Authorization: `Bearer ${internalKey()}` },
      signal: AbortSignal.timeout(TICKET_TIMEOUT_MS),
    }).catch(() => null);
    const json = (await res?.json().catch(() => null)) as {
      agents?: { compat: Compat; id: string }[];
    } | null;
    return json?.agents?.find((a) => a.id === agentId)?.compat ?? "unknown";
  },
};

/** Sends a test alert to a channel; the caller checks it belongs to the user's workspace. */
export const testChannelOnHub = (id: string) =>
  post(`/internal/channels/${encodeURIComponent(id)}/test`, {}, 30_000);
