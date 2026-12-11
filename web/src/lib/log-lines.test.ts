import { describe, expect, it } from "vitest";

import {
  appendLog,
  displayLine,
  EMPTY_LOG,
  MAX_LINES,
  mergeLogs,
} from "./log-lines";

describe("appendLog", () => {
  it("joins chunks that split a line", () => {
    const log = ["one\ntw", "o\nthree"].reduce(appendLog, EMPTY_LOG);
    expect(log).toEqual({ first: 1, lines: ["one", "two", "three"] });
  });

  it("keeps line numbers stable when old lines are dropped", () => {
    const text = Array.from({ length: MAX_LINES + 10 }, (_, i) => `l${i + 1}`);
    const log = appendLog(EMPTY_LOG, text.join("\n"));
    expect(log.lines).toHaveLength(MAX_LINES);
    expect(log.first).toBe(11);
    expect(log.lines[0]).toBe("l11");
  });

  it("caps a line that never ends", () => {
    const log = ["x".repeat(20_000), "end"].reduce(appendLog, EMPTY_LOG);
    expect(log.lines[0]).toHaveLength(10_000);
    expect(log.lines[0].endsWith("end")).toBe(true);
  });
});

describe("displayLine", () => {
  it("drops escape codes, even those that came in two chunks", () => {
    const log = ["\u001B[3", "2mok\u001B[0m\r"].reduce(appendLog, EMPTY_LOG);
    expect(displayLine(log.lines[0]).text).toBe("ok");
  });

  it("splits off Docker's timestamp, and leaves a line without one alone", () => {
    const line = displayLine("2026-12-01T13:47:14.191284667Z 10%\r20%\r");
    expect(line.text).toBe("20%");
    expect(line.iso).toBe("2026-12-01T13:47:14.191284667Z");
    expect(line.time).toMatch(/^2026-12-0[12] \d\d:\d\d:14$/u);
    expect(displayLine("2026-12-01 plain")).toEqual({
      iso: undefined,
      text: "2026-12-01 plain",
      time: undefined,
    });
    // A blank line still has a time.
    expect(displayLine("2026-12-01T13:47:14.1Z ").text).toBe("");
  });

  it("shows the last state of a progress line", () => {
    expect(displayLine("10%\r50%\r100%").text).toBe("100%");
  });
});

describe(mergeLogs, () => {
  it("orders several containers by Docker's time, keeping unstamped lines in place", () => {
    const web = appendLog(
      EMPTY_LOG,
      "2026-12-01T10:00:00.1Z a\ncontinued\n2026-12-01T10:00:00.3Z c\n"
    );
    const db = appendLog(EMPTY_LOG, "2026-12-01T10:00:00.19Z b\n");
    const merged = mergeLogs([
      ["web", web],
      ["db", db],
    ]);
    expect(
      merged.map((l) => `${l.source} ${l.raw.split("Z ").at(-1)}`)
    ).toStrictEqual(["web a", "web continued", "db b", "web c"]);
    expect(new Set(merged.map((l) => l.key)).size).toBe(4);
  });

  it("keeps only the newest lines of all of them", () => {
    const text = Array.from({ length: MAX_LINES }, (_, i) => `l${i}`).join(
      "\n"
    );
    const log = appendLog(EMPTY_LOG, text);
    expect(
      mergeLogs([
        ["a", log],
        ["b", log],
      ])
    ).toHaveLength(MAX_LINES);
  });
});
