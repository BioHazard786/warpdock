import {
  IconArrowDown,
  IconClock,
  IconListNumbers,
  IconTextWrap,
} from "@tabler/icons-react";
import { memo, useEffect, useRef, useState } from "react";

import { IconAction } from "@/components/icon-action";
import { Button } from "@/components/ui/button";
import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockCopyButton,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";
import { appendLog, displayLine, EMPTY_LOG } from "@/lib/log-lines";
import { errorOf, openStream } from "@/lib/stream";

const NEAR_BOTTOM_PX = 24;
const MAX_BUFFER = 1_000_000;

// Memoised: thousands of lines stay put while new ones arrive.
const LogLine = memo(({ raw, stamped }: { raw: string; stamped: boolean }) => {
  const { iso, text, time } = displayLine(raw);
  return (
    <CodeBlockLine>
      {stamped && time ? (
        <time className="text-muted-foreground" dateTime={iso} title={iso}>
          {time}{" "}
        </time>
      ) : null}
      {text || (stamped ? null : "\n")}
    </CodeBlockLine>
  );
});
LogLine.displayName = "LogLine";

const copyText = (lines: string[], stamped: boolean) =>
  lines
    .map((raw) => {
      const { iso, text } = displayLine(raw);
      return stamped && iso ? `${iso} ${text}` : text;
    })
    .join("\n");

/** Follows a container's log through the hub (protocol §5); closes the socket on unmount. */
export const LogStream = ({
  agentId,
  container,
}: {
  agentId: string;
  container: string;
}) => {
  const [log, setLog] = useState(EMPTY_LOG);
  const [error, setError] = useState<string>();
  const [isNumbered, setIsNumbered] = useState(true);
  const [isStamped, setIsStamped] = useState(true);
  const [isWrapped, setIsWrapped] = useState(true);
  // Off once the reader scrolls up, on again at the bottom.
  const [isFollowing, setIsFollowing] = useState(true);
  const box = useRef<HTMLPreElement>(null);

  useEffect(() => {
    let ws: WebSocket | undefined;
    const abort = new AbortController();
    const { signal } = abort;
    let buffer = "";
    let frame = 0;
    const decoder = new TextDecoder();
    // One render per frame, however many chunks arrive. Hidden tabs get no frames, hence MAX_BUFFER.
    const flush = () => {
      frame = 0;
      const pending = buffer;
      buffer = "";
      setLog((old) => appendLog(old, pending));
    };
    const push = (chunk: string) => {
      buffer += chunk;
      if (buffer.length > MAX_BUFFER) {
        cancelAnimationFrame(frame);
        flush();
        return;
      }
      frame ||= requestAnimationFrame(flush);
    };
    const open = async () => {
      ws = await openStream({ agentId, container, method: "logs" }, signal);
      ws.addEventListener("close", (e) => {
        if (!signal.aborted) {
          setError((old) => old ?? (e.reason || "The stream ended."));
        }
      });
      ws.addEventListener("message", (e) => {
        if (typeof e.data === "string") {
          setError(errorOf(e.data));
          return;
        }
        push(decoder.decode(e.data as ArrayBuffer, { stream: true }));
      });
    };
    open().catch((error_: unknown) => {
      if (!signal.aborted) {
        setError(error_ instanceof Error ? error_.message : String(error_));
      }
    });
    return () => {
      abort.abort();
      cancelAnimationFrame(frame);
      ws?.close();
    };
  }, [agentId, container]);

  useEffect(() => {
    if (isFollowing) {
      box.current?.scrollTo({ top: box.current.scrollHeight });
    }
  }, [log, error, isFollowing]);

  // The line after the last newline is empty until something is written to it.
  const lines = log.lines.at(-1) ? log.lines : log.lines.slice(0, -1);
  return (
    <CodeBlock className="h-[60svh] min-h-80" size="sm">
      <CodeBlockHeader className="pb-2">
        <CodeBlockTitle className="font-mono">{container}</CodeBlockTitle>
        <CodeBlockActions>
          <IconAction
            aria-pressed={isStamped}
            className="aria-pressed:text-foreground"
            label="Timestamps"
            onClick={() => setIsStamped(!isStamped)}
            size="icon-xs"
          >
            <IconClock />
          </IconAction>
          <IconAction
            aria-pressed={isNumbered}
            className="aria-pressed:text-foreground"
            label="Line numbers"
            onClick={() => setIsNumbered(!isNumbered)}
            size="icon-xs"
          >
            <IconListNumbers />
          </IconAction>
          <IconAction
            aria-pressed={isWrapped}
            className="aria-pressed:text-foreground"
            label="Wrap lines"
            onClick={() => setIsWrapped(!isWrapped)}
            size="icon-xs"
          >
            <IconTextWrap />
          </IconAction>
          <CodeBlockCopyButton value={copyText(lines, isStamped)} />
        </CodeBlockActions>
      </CodeBlockHeader>
      <CodeBlockContent
        className="flex-1"
        lineNumbers={isNumbered}
        onScroll={(e) => {
          const el = e.currentTarget;
          setIsFollowing(
            el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_BOTTOM_PX
          );
        }}
        ref={box}
        startLine={log.first}
        wrap={isWrapped}
      >
        {lines.map((raw, i) => (
          <LogLine key={log.first + i} raw={raw} stamped={isStamped} />
        ))}
      </CodeBlockContent>
      {lines.length === 0 && !error ? (
        <p className="text-muted-foreground px-3 pb-3">Waiting for output…</p>
      ) : null}
      {error ? <p className="text-destructive px-3 pb-3">{error}</p> : null}
      {isFollowing ? null : (
        <Button
          className="absolute bottom-3 left-1/2 -translate-x-1/2"
          onClick={() => setIsFollowing(true)}
          size="xs"
          variant="outline"
        >
          <IconArrowDown data-icon="inline-start" />
          Jump to latest
        </Button>
      )}
    </CodeBlock>
  );
};
