export interface DiffLine {
  kind: "same" | "add" | "del";
  text: string;
}

// Above this many lines × lines, the changed middle is shown as removed then added.
const MAX_CELLS = 4_000_000;
const FINAL_NEWLINE = /\n$/u;

// The newline that ends a file is not a line of its own.
const lines = (s: string) =>
  s === "" ? [] : s.replace(FINAL_NEWLINE, "").split("\n");

/** The longest common subsequence between the parts that differ, walked back into lines. */
const middle = (a: string[], b: string[]): DiffLine[] => {
  const n = a.length;
  const m = b.length;
  if (n * m > MAX_CELLS) {
    return [
      ...a.map((text) => ({ kind: "del" as const, text })),
      ...b.map((text) => ({ kind: "add" as const, text })),
    ];
  }
  // lcs[i * (m + 1) + j]: common lines of a[i..] and b[j..].
  const lcs = new Uint32Array((n + 1) * (m + 1));
  for (let i = n - 1; i >= 0; i -= 1) {
    for (let j = m - 1; j >= 0; j -= 1) {
      lcs[i * (m + 1) + j] =
        a[i] === b[j]
          ? lcs[(i + 1) * (m + 1) + j + 1] + 1
          : Math.max(lcs[(i + 1) * (m + 1) + j], lcs[i * (m + 1) + j + 1]);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < n || j < m) {
    if (i < n && j < m && a[i] === b[j]) {
      out.push({ kind: "same", text: a[i] });
      i += 1;
      j += 1;
    } else if (
      j < m &&
      (i === n || lcs[i * (m + 1) + j + 1] > lcs[(i + 1) * (m + 1) + j])
    ) {
      out.push({ kind: "add", text: b[j] });
      j += 1;
    } else {
      out.push({ kind: "del", text: a[i] });
      i += 1;
    }
  }
  return out;
};

const same = (text: string): DiffLine => ({ kind: "same", text });

/** A line diff of two texts; an empty text is a file that does not exist. */
export const lineDiff = (before: string, after: string): DiffLine[] => {
  const a = lines(before);
  const b = lines(after);
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) {
    start += 1;
  }
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA -= 1;
    endB -= 1;
  }
  return [
    ...a.slice(0, start).map(same),
    ...middle(a.slice(start, endA), b.slice(start, endB)),
    ...a.slice(endA).map(same),
  ];
};
