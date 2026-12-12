import {
  IconArrowDown,
  IconClock,
  IconListNumbers,
  IconSearch,
  IconTextWrap,
} from "@tabler/icons-react";
import { memo, useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";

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
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { appendLog, displayLine, EMPTY_LOG, mergeLogs } from "@/lib/log-lines";
import type { Log, Merged } from "@/lib/log-lines";
import { errorOf, openStream } from "@/lib/stream";

const NEAR_BOTTOM_PX = 24;
const MAX_BUFFER = 1_000_000;

// Memoised: thousands of lines stay put while new ones arrive.
const LogLine = memo(
  ({
    raw,
    source,
    stamped,
  }: {
    raw: string;
    source?: string;
    stamped: boolean;
  }) => {
    const { iso, text, time } = displayLine(raw);
    return (
      <CodeBlockLine>
        {stamped && time ? (
          <time className="text-muted-foreground" dateTime={iso} title={iso}>
            {time}{" "}
          </time>
        ) : null}
        {source ? <b className="font-medium">{source} </b> : null}
        {text || (stamped ? null : "\n")}
      </CodeBlockLine>
    );
  }
);
LogLine.displayName = "LogLine";

const copyText = (lines: Merged[], stamped: boolean, named: boolean) =>
  lines
    .map(({ raw, source }) => {
      const { iso, text } = displayLine(raw);
      return [stamped ? iso : "", named ? source : "", text]
        .filter(Boolean)
        .join(" ");
    })
    .join("\n");

/** Follows the logs of some containers through the hub (protocol §5); closes the sockets on unmount. */
const useLogs = (agentId: string, stack: string, containers: string[]) => {
  const [logs, setLogs] = useState<Record<string, Log>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  // Container names cannot hold a newline.
  const names = containers.join("\n");

  useEffect(() => {
    const sockets: WebSocket[] = [];
    const abort = new AbortController();
    const { signal } = abort;
    const buffers = new Map<string, string>();
    let size = 0;
    let frame = 0;
    // One render per frame, however many chunks arrive. Hidden tabs get no frames, hence MAX_BUFFER.
    const flush = () => {
      frame = 0;
      size = 0;
      const pending = [...buffers];
      buffers.clear();
      setLogs((old) => {
        const next = { ...old };
        for (const [name, chunk] of pending) {
          next[name] = appendLog(next[name] ?? EMPTY_LOG, chunk);
        }
        return next;
      });
    };
    const push = (name: string, chunk: string) => {
      buffers.set(name, (buffers.get(name) ?? "") + chunk);
      size += chunk.length;
      if (size > MAX_BUFFER) {
        cancelAnimationFrame(frame);
        flush();
        return;
      }
      frame ||= requestAnimationFrame(flush);
    };
    const fail = (name: string, message: string) => {
      if (!signal.aborted) {
        setErrors((old) => (old[name] ? old : { ...old, [name]: message }));
      }
    };
    const open = async (name: string) => {
      const ws = await openStream(
        { agentId, container: name, method: "logs", stack },
        signal
      );
      sockets.push(ws);
      const decoder = new TextDecoder();
      ws.addEventListener("close", (e) =>
        fail(name, e.reason || "The stream ended.")
      );
      ws.addEventListener("message", (e) => {
        if (typeof e.data === "string") {
          fail(name, errorOf(e.data));
          return;
        }
        push(name, decoder.decode(e.data as ArrayBuffer, { stream: true }));
      });
    };
    for (const name of names.split("\n")) {
      open(name).catch((error: unknown) =>
        fail(name, error instanceof Error ? error.message : String(error))
      );
    }
    return () => {
      abort.abort();
      cancelAnimationFrame(frame);
      for (const ws of sockets) {
        ws.close();
      }
    };
  }, [agentId, stack, names]);

  return { errors, logs };
};

export const LogStream = ({
  agentId,
  stack,
  containers,
  picker,
  title,
}: {
  agentId: string;
  stack: string;
  containers: string[];
  /** Shown in the header in place of the title, to switch containers. */
  picker?: ReactNode;
  title: string;
}) => {
  const { errors, logs } = useLogs(agentId, stack, containers);
  const [isNumbered, setIsNumbered] = useState(true);
  const [isStamped, setIsStamped] = useState(true);
  const [isWrapped, setIsWrapped] = useState(true);
  const [query, setQuery] = useState("");
  // Off once the reader scrolls up, on again at the bottom.
  const [isFollowing, setIsFollowing] = useState(true);
  const box = useRef<HTMLPreElement>(null);

  const named = containers.length > 1;
  const all = mergeLogs(containers.map((c) => [c, logs[c] ?? EMPTY_LOG]));
  const needle = query.trim().toLowerCase();
  const lines = needle
    ? all.filter((l) =>
        `${named ? l.source : ""} ${displayLine(l.raw).text}`
          .toLowerCase()
          .includes(needle)
      )
    : all;
  const failed = Object.entries(errors);

  useEffect(() => {
    if (isFollowing) {
      box.current?.scrollTo({ top: box.current.scrollHeight });
    }
  }, [logs, errors, query, isFollowing]);

  return (
    <CodeBlock className="h-[60svh] min-h-80" size="sm">
      {/* One toolbar: which log, what to find in it, how to show it. */}
      <CodeBlockHeader className="flex-wrap gap-y-2 pb-2">
        {picker ?? (
          <CodeBlockTitle className="font-mono">{title}</CodeBlockTitle>
        )}
        <InputGroup className="bg-background h-7 w-full sm:w-64">
          <InputGroupAddon>
            <IconSearch />
          </InputGroupAddon>
          <InputGroupInput
            aria-label="Search the log"
            className="text-xs"
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search"
            type="search"
            value={query}
          />
          {needle ? (
            <InputGroupAddon
              align="inline-end"
              className="font-mono text-xs tabular-nums"
            >
              {lines.length}/{all.length}
            </InputGroupAddon>
          ) : null}
        </InputGroup>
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
          <CodeBlockCopyButton value={copyText(lines, isStamped, named)} />
        </CodeBlockActions>
      </CodeBlockHeader>
      <CodeBlockContent
        className="flex-1"
        // Numbers mean a place in one log: not in a search or a merge.
        lineNumbers={isNumbered && !named && !needle}
        onScroll={(e) => {
          const el = e.currentTarget;
          setIsFollowing(
            el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_BOTTOM_PX
          );
        }}
        ref={box}
        startLine={logs[containers[0] ?? ""]?.first ?? 1}
        wrap={isWrapped}
      >
        {lines.map((l) => (
          <LogLine
            key={l.key}
            raw={l.raw}
            source={named ? l.source : undefined}
            stamped={isStamped}
          />
        ))}
      </CodeBlockContent>
      {all.length === 0 && failed.length === 0 ? (
        <p className="text-muted-foreground px-3 pb-3">Waiting for output…</p>
      ) : null}
      {failed.map(([name, message]) => (
        <p className="text-destructive px-3 pb-3" key={name}>
          {named ? `${name}: ` : ""}
          {message}
        </p>
      ))}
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
