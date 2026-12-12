import { describe, expect, it } from "vitest";

import { lineDiff } from "./line-diff";

const show = (before: string, after: string) =>
  lineDiff(before, after).map(
    (l) => `${{ add: "+", del: "-", same: " " }[l.kind]}${l.text}`
  );

describe(lineDiff, () => {
  it("marks changed lines and keeps the rest", () => {
    expect(show("a\nb\nc\nd", "a\nB\nc\nd\ne")).toStrictEqual([
      " a",
      "-b",
      "+B",
      " c",
      " d",
      "+e",
    ]);
  });

  it("treats a missing file as empty", () => {
    expect(show("", "x\ny")).toStrictEqual(["+x", "+y"]);
    expect(show("x", "")).toStrictEqual(["-x"]);
    expect(show("", "")).toStrictEqual([]);
  });

  it("shows no line for a file's final newline", () => {
    expect(show("", "x\ny\n")).toStrictEqual(["+x", "+y"]);
  });

  it("finds moved lines in the middle", () => {
    expect(show("1\nx\ny\nz\n9", "1\ny\nz\nx\n9")).toStrictEqual([
      " 1",
      "-x",
      " y",
      " z",
      "+x",
      " 9",
    ]);
  });
});
