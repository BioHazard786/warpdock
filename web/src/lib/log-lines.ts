// Keeps the browser responsive on chatty containers.
export const MAX_LINES = 2000;
const MAX_LINE_CHARS = 10_000;

// Colours and cursor moves; the viewer shows plain text.
// oxlint-disable-next-line no-control-regex
const ANSI = /\u001B\[[0-?]*[ -/]*[@-~]/gu;

/** The newest lines of a log, as received. The last one may still be growing. */
export interface Log {
  /** Number of the oldest line kept, so numbers stay put as old lines are dropped. */
  first: number;
  lines: string[];
}

export const EMPTY_LOG: Log = { first: 1, lines: [""] };

export const appendLog = (log: Log, chunk: string): Log => {
  const [head, ...rest] = chunk.split("\n");
  const last = `${log.lines.at(-1) ?? ""}${head}`.slice(-MAX_LINE_CHARS);
  const lines = [...log.lines.slice(0, -1), last, ...rest];
  const dropped = Math.max(0, lines.length - MAX_LINES);
  return { first: log.first + dropped, lines: lines.slice(dropped) };
};

// Docker puts the time in front of every line when asked to.
const STAMP = /^(?<stamp>\d{4}-\d\d-\d\dT[\d:.]+Z) (?<rest>[^]*)$/u;
// sv-SE writes 2026-12-01 19:17:14, in the reader's own time zone.
const clock = new Intl.DateTimeFormat("sv-SE", {
  dateStyle: "short",
  timeStyle: "medium",
});

/**
 * What a terminal would leave on the line: no escape codes, and a carriage return starts it over.
 * `iso` is when Docker received it, `time` the same for people; both missing without a stamp.
 */
export const displayLine = (raw: string) => {
  const { rest = raw, stamp } = STAMP.exec(raw)?.groups ?? {};
  const plain = rest.replaceAll(ANSI, "").replace(/\r+$/u, "");
  return {
    iso: stamp,
    text: plain.slice(plain.lastIndexOf("\r") + 1),
    time: stamp && clock.format(new Date(stamp)),
  };
};

export interface Merged {
  key: string;
  raw: string;
  source: string;
}

/** Docker's stamp with its fraction padded, so stamps compare as text. */
const sortKey = (raw: string) => {
  const stamp = STAMP.exec(raw)?.groups?.stamp;
  if (!stamp) {
    return;
  }
  const [whole, fraction = ""] = stamp.slice(0, -1).split(".");
  return `${whole}.${fraction.padEnd(9, "0")}`;
};

/**
 * The newest lines of several logs in the order Docker received them. A line without a stamp
 * stays with the one before it. Keys stay put as lines are added.
 */
export const mergeLogs = (logs: [source: string, log: Log][]): Merged[] => {
  const all = logs.flatMap(([source, log]) => {
    let at = "";
    return log.lines.flatMap((raw, i) => {
      if (!raw) {
        return [];
      }
      at = sortKey(raw) ?? at;
      return [{ at, key: `${source}:${log.first + i}`, raw, source }];
    });
  });
  if (logs.length > 1) {
    all.sort((a, b) => a.at.localeCompare(b.at));
  }
  return all
    .slice(-MAX_LINES)
    .map(({ key, raw, source }) => ({ key, raw, source }));
};
