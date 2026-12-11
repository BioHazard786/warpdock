import type { z } from "zod";

import type { streamInput } from "@/server/domain/stacks";
import { streamTicketFn } from "@/server/functions/stacks";

/** The agent's only text frame is {"error"}, before it closes. */
export const errorOf = (frame: string) => {
  try {
    return (JSON.parse(frame) as { error?: string }).error ?? frame;
  } catch {
    return frame;
  }
};

/**
 * Opens a container's log or shell, or a deploy's output, through the hub (protocol §5). Rejects
 * when the signal aborts before there is a socket; after that the caller closes it.
 */
export const openStream = async (
  data: z.input<typeof streamInput>,
  signal: AbortSignal
) => {
  const ticket = await streamTicketFn({ data, signal });
  signal.throwIfAborted();
  const origin = window.location.origin.replace(/^http/u, "ws");
  const ws = new WebSocket(
    `${origin}/stream?ticket=${encodeURIComponent(ticket)}`
  );
  ws.binaryType = "arraybuffer";
  return ws;
};
