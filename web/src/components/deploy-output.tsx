import { useEffect, useRef, useState } from "react";

import {
  CodeBlock,
  CodeBlockContent,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { MAX_LINES } from "@/lib/log-lines";
import { errorOf, openStream } from "@/lib/stream";

/** One line of a deploy's log (engine/internal/stack/progress.go). */
interface Line {
  level?: "warn" | "error";
  msg: string;
  t: string;
}

/** A line as shown: numbered for its key, its time already formatted. */
interface Shown extends Line {
  n: number;
  time: string;
}

const VARIANT = { error: "removed", warn: "highlighted" } as const;

const clock = new Intl.DateTimeFormat(undefined, { timeStyle: "medium" });

const parse = (raw: string, n: number): Shown => {
  let line: Line = { msg: raw, t: "" };
  try {
    line = JSON.parse(raw) as Line;
  } catch {
    // Shown as it came.
  }
  return { ...line, n, time: line.t ? clock.format(new Date(line.t)) : "" };
};

/**
 * What a deploy did, as it happens: deploy `id`, or with `wait` the one about to start (opened
 * as the deploy is asked for). The host keeps the log, so a reload picks it up again.
 */
export const DeployOutput = ({
  agentId,
  id,
  stack,
  wait,
}: {
  agentId: string;
  id?: string;
  stack: string;
  wait?: boolean;
}) => {
  const [lines, setLines] = useState<Shown[]>([]);
  const [error, setError] = useState<string>();
  const box = useRef<HTMLPreElement>(null);

  useEffect(() => {
    let ws: WebSocket | undefined;
    const abort = new AbortController();
    const { signal } = abort;
    const decoder = new TextDecoder();
    let n = 0;
    const open = async () => {
      ws = await openStream(
        { agentId, id, method: "deploy", stack, wait },
        signal
      );
      ws.addEventListener("message", (e) => {
        if (typeof e.data === "string") {
          setError(errorOf(e.data));
          return;
        }
        n += 1;
        const line = parse(decoder.decode(e.data as ArrayBuffer), n);
        setLines((old) => [...old, line].slice(-MAX_LINES));
      });
    };
    open().catch((error_: unknown) => {
      if (!signal.aborted) {
        setError(error_ instanceof Error ? error_.message : String(error_));
      }
    });
    return () => {
      abort.abort();
      ws?.close();
    };
  }, [agentId, id, stack, wait]);

  useEffect(() => {
    if (lines.length > 0) {
      box.current?.scrollTo({ top: box.current.scrollHeight });
    }
  }, [lines]);

  return (
    <CodeBlock className="max-h-80" size="sm">
      <CodeBlockHeader className="justify-between pb-2">
        <CodeBlockTitle>Deploy output</CodeBlockTitle>
        {lines.length > 0 ? (
          <span className="text-muted-foreground font-mono text-xs tabular-nums">
            {lines.length === 1 ? "1 line" : `${lines.length} lines`}
          </span>
        ) : null}
      </CodeBlockHeader>
      <CodeBlockContent className="flex-1" ref={box} wrap>
        {lines.map((l) => (
          <CodeBlockLine
            key={l.n}
            variant={l.level ? VARIANT[l.level] : "default"}
          >
            {l.time ? (
              <time
                className="text-muted-foreground/70 mr-3 inline-block min-w-[9ch] tabular-nums select-none"
                dateTime={l.t}
              >
                {l.time}
              </time>
            ) : null}
            {l.msg}
          </CodeBlockLine>
        ))}
      </CodeBlockContent>
      {lines.length === 0 && !error ? (
        <p className="text-muted-foreground px-3 pb-3">Waiting for output…</p>
      ) : null}
      {error ? <p className="text-destructive px-3 pb-3">{error}</p> : null}
    </CodeBlock>
  );
};
