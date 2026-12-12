import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef } from "react";

import { errorOf, openStream } from "@/lib/stream";

// The hub and the agent accept frames up to 64 KiB; a large paste goes in several.
const CHUNK = 16_384;

/** A shell in a container through the hub (protocol §5); closes the socket on unmount. */
export const Terminal = ({
  agentId,
  stack,
  container,
}: {
  agentId: string;
  stack: string;
  container: string;
}) => {
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = box.current;
    if (!el) {
      return;
    }
    const abort = new AbortController();
    const { signal } = abort;
    let cleanup = () => {};
    const open = async () => {
      // Loaded on demand: xterm needs a browser, and most pages never open a shell.
      const [{ Terminal: Xterm }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
      ]);
      if (signal.aborted) {
        return;
      }
      const term = new Xterm({ cursorBlink: true, fontSize: 13 });
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(el);
      fit.fit();
      const observer = new ResizeObserver(() => fit.fit());
      observer.observe(el);
      let ws: WebSocket | undefined;
      cleanup = () => {
        observer.disconnect();
        ws?.close();
        term.dispose();
      };
      const fail = (message: string) =>
        term.write(`\r\n\u001B[31m${message}\u001B[0m\r\n`);
      try {
        ws = await openStream(
          { agentId, container, method: "exec", stack },
          signal
        );
      } catch (error) {
        if (!signal.aborted) {
          fail(error instanceof Error ? error.message : String(error));
        }
        return;
      }
      const socket = ws;
      const send = (data: string | Uint8Array<ArrayBuffer>) => {
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(data);
        }
      };
      const resize = () =>
        send(JSON.stringify({ resize: [term.cols, term.rows] }));
      const encoder = new TextEncoder();
      socket.addEventListener("open", resize);
      term.onResize(resize);
      term.onData((data) => {
        const bytes = encoder.encode(data);
        for (let i = 0; i < bytes.length; i += CHUNK) {
          send(bytes.slice(i, i + CHUNK));
        }
      });
      socket.addEventListener("message", (e) => {
        if (typeof e.data === "string") {
          fail(errorOf(e.data));
          return;
        }
        term.write(new Uint8Array(e.data as ArrayBuffer));
      });
      socket.addEventListener("close", (e) => {
        if (!signal.aborted) {
          fail(e.reason || "The shell ended.");
        }
      });
      term.focus();
    };
    open().catch((error: unknown) => {
      el.textContent = error instanceof Error ? error.message : String(error);
    });
    return () => {
      abort.abort();
      cleanup();
    };
  }, [agentId, stack, container]);

  return (
    <div
      className="min-h-0 flex-1 overflow-hidden rounded-md bg-black p-2"
      ref={box}
    />
  );
};
