import { cn } from "cn";
import { useEffect, useState } from "react";

// "ANSI Shadow" glyphs, 6 rows each, same set as the other warp tools.
const GLYPHS: Record<string, string[]> = {
  C: [" ██████╗", "██╔════╝", "██║     ", "██║     ", "╚██████╗", " ╚═════╝"],
  D: ["██████╗ ", "██╔══██╗", "██║  ██║", "██║  ██║", "██████╔╝", "╚═════╝ "],
  K: ["██╗  ██╗", "██║ ██╔╝", "█████╔╝ ", "██╔═██╗ ", "██║  ██╗", "╚═╝  ╚═╝"],
  O: [
    " ██████╗ ",
    "██╔═══██╗",
    "██║   ██║",
    "██║   ██║",
    "╚██████╔╝",
    " ╚═════╝ ",
  ],
  A: [" █████╗ ", "██╔══██╗", "███████║", "██╔══██║", "██║  ██║", "╚═╝  ╚═╝"],
  E: ["███████╗", "██╔════╝", "█████╗  ", "██╔══╝  ", "███████╗", "╚══════╝"],
  L: ["██╗     ", "██║     ", "██║     ", "██║     ", "███████╗", "╚══════╝"],
  P: ["██████╗ ", "██╔══██╗", "██████╔╝", "██╔═══╝ ", "██║     ", "╚═╝     "],
  R: ["██████╗ ", "██╔══██╗", "██████╔╝", "██╔══██╗", "██║  ██║", "╚═╝  ╚═╝"],
  S: ["███████╗", "██╔════╝", "███████╗", "╚════██║", "███████║", "╚══════╝"],
  U: [
    "██╗   ██╗",
    "██║   ██║",
    "██║   ██║",
    "██║   ██║",
    "╚██████╔╝",
    " ╚═════╝ ",
  ],
  W: [
    "██╗    ██╗",
    "██║    ██║",
    "██║ █╗ ██║",
    "██║███╗██║",
    "╚███╔███╔╝",
    " ╚══╝╚══╝ ",
  ],
};
const ROWS = 6;
// A letter without a glyph throws, rather than quietly leaving a hole in the name.
const word = (w: string) =>
  Array.from({ length: ROWS }, (_, r) =>
    [...w].map((c) => GLYPHS[c][r]).join("")
  ).join("\n");

const SHADOW = word("WARPDOCK");
const BOX_DRAWING = /[^█\n]/gu;
// The solid layer is the shadow with every box-drawing character blanked.
const SOLID = SHADOW.replaceAll(BOX_DRAWING, " ");

/** Typewriter-reveal ASCII wordmark. Server renders the outline; the client types the solid layer in. */
export const AsciiLogo = ({
  className,
  delay = 100,
  duration = 450,
}: {
  className?: string;
  delay?: number;
  duration?: number;
}) => {
  const [text, setText] = useState("");

  useEffect(() => {
    const reduced = matchMedia("(prefers-reduced-motion: reduce)").matches;
    const ms = reduced ? 0 : duration;
    let raf = 0;
    const timer = setTimeout(
      () => {
        const t0 = performance.now();
        const tick = (now: number) => {
          const t = ms ? Math.min((now - t0) / ms, 1) : 1;
          const eased = 1 - (1 - t) ** 3;
          setText(SOLID.slice(0, Math.floor(eased * SOLID.length)));
          if (t < 1) {
            raf = requestAnimationFrame(tick);
          }
        };
        raf = requestAnimationFrame(tick);
      },
      reduced ? 0 : delay
    );
    return () => {
      clearTimeout(timer);
      cancelAnimationFrame(raf);
    };
  }, [delay, duration]);

  const typing = text.length > 0 && text.length < SOLID.length;
  return (
    <div
      aria-label="Warpdock"
      className={cn("relative max-w-full overflow-hidden", className)}
      role="img"
    >
      <pre aria-hidden className="ascii-wordmark invisible">
        {SHADOW}
      </pre>
      <pre
        aria-hidden
        className="ascii-wordmark text-muted-foreground absolute top-0 left-0"
      >
        {SHADOW}
      </pre>
      <pre
        aria-hidden
        className="ascii-wordmark text-foreground absolute top-0 left-0"
      >
        {text}
        {typing ? (
          <span className="bg-muted-foreground/80 ml-px inline-block h-lh w-2 animate-pulse align-middle" />
        ) : null}
      </pre>
    </div>
  );
};
