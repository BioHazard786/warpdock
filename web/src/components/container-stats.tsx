import { IconArrowDown, IconArrowUp } from "@tabler/icons-react";
import { cn } from "cn";
import { useEffect, useId, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import {
  Area,
  AreaChart,
  CartesianGrid,
  ReferenceLine,
  XAxis,
  YAxis,
} from "recharts";

import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import type { ChartConfig } from "@/components/ui/chart";
import { formatBytes } from "@/lib/format";
import { addSample, peak, WINDOW_MS } from "@/lib/stats";
import type { Point, Sample } from "@/lib/stats";
import { errorOf, openStream } from "@/lib/stream";

const SIZE = { height: 80, width: 320 };
// A faint vertical line every 30 seconds, counted back from the newest sample.
const TICK_MS = 30_000;
const TICKS = WINDOW_MS / TICK_MS;

type SeriesKey = "cpu" | "memory" | "in" | "out";

interface Series {
  color: string;
  key: SeriesKey;
  label: string;
}

const percent = (n: number) => `${n.toFixed(n < 10 ? 1 : 0)}%`;
const perSecond = (n: number) => `${formatBytes(n)}/s`;
const ago = (ms: number) =>
  ms < 1500 ? "now" : `${Math.round(ms / 1000)} s ago`;

const TooltipRow = ({
  color,
  label,
  value,
}: {
  color?: string;
  label: ReactNode;
  value: string;
}) => (
  <div className="flex w-full items-center gap-2">
    <span
      className="size-2 shrink-0 rounded-xs bg-(--dot)"
      style={{ "--dot": color } as CSSProperties}
    />
    <span className="text-muted-foreground">{label}</span>
    <span className="ml-auto font-mono font-medium tabular-nums">{value}</span>
  </div>
);

/** A tooltip row per series: its colour, its name and the value in the figure's own unit. */
const tooltipRow = (config: ChartConfig, format: (n: number) => string) => {
  const Row = (value: unknown, name: unknown, item: { color?: string }) => (
    <TooltipRow
      color={item.color}
      label={config[String(name)]?.label}
      value={format(Number(value))}
    />
  );
  return Row;
};

/**
 * One figure: its value now in the house's pixel numerals, a quiet line under it, and the
 * last three minutes as a chart that fills from the right like a monitor.
 */
const Meter = ({
  children,
  data,
  end,
  floor,
  format,
  hint,
  label,
  series,
}: {
  children: ReactNode;
  data: Point[];
  /** When the newest sample came; the chart's right edge. */
  end: number;
  /** The least the y axis shows, so an idle container does not draw noise at full height. */
  floor: number;
  format: (n: number) => string;
  hint: ReactNode;
  label: string;
  series: Series[];
}) => {
  const id = useId().replaceAll(":", "");
  const config: ChartConfig = Object.fromEntries(
    series.map((s) => [s.key, { color: s.color, label: s.label }])
  );
  const top = Math.max(0, ...data.flatMap((p) => series.map((s) => p[s.key])));
  const ticks = Array.from({ length: TICKS }, (_, i) => end - i * TICK_MS);
  return (
    <div className="flex min-w-0 flex-col pt-4">
      <dt className="text-muted-foreground px-4 font-mono text-xs tracking-wider uppercase">
        {label}
      </dt>
      <dd className="flex min-w-0 flex-col">
        <span className="font-pixel truncate px-4 pt-1.5 text-3xl leading-8 tabular-nums">
          {children}
        </span>
        <span className="text-muted-foreground flex h-5 items-center gap-1 truncate px-4 text-xs tabular-nums">
          {hint}
        </span>
        <ChartContainer
          className="mt-2 aspect-auto h-20 w-full"
          config={config}
          initialDimension={SIZE}
        >
          <AreaChart
            accessibilityLayer={false}
            data={data}
            margin={{ bottom: 0, left: 0, right: 0, top: 6 }}
          >
            <defs>
              {series.map((s) => (
                <linearGradient
                  id={`${id}-${s.key}`}
                  key={s.key}
                  x1="0"
                  x2="0"
                  y1="0"
                  y2="1"
                >
                  <stop
                    offset="0%"
                    stopColor={`var(--color-${s.key})`}
                    stopOpacity={0.32}
                  />
                  <stop
                    offset="100%"
                    stopColor={`var(--color-${s.key})`}
                    stopOpacity={0}
                  />
                </linearGradient>
              ))}
            </defs>
            <CartesianGrid horizontal={false} strokeDasharray="2 4" />
            <XAxis
              allowDataOverflow
              dataKey="t"
              domain={[end - WINDOW_MS, end]}
              hide
              ticks={ticks}
              type="number"
            />
            <YAxis
              domain={[0, (max: number) => Math.max(max * 1.15, floor)]}
              hide
            />
            {top > 0 ? (
              <ReferenceLine
                ifOverflow="extendDomain"
                strokeDasharray="3 3"
                y={top}
              />
            ) : null}
            <ChartTooltip
              content={
                <ChartTooltipContent
                  className="min-w-36"
                  formatter={tooltipRow(config, format)}
                  labelClassName="text-muted-foreground font-normal"
                  labelFormatter={(_, payload) => {
                    const t = (payload[0]?.payload as Point | undefined)?.t;
                    return t === undefined ? null : ago(end - t);
                  }}
                />
              }
              cursor={{ strokeDasharray: "2 2" }}
              isAnimationActive={false}
            />
            {series.map((s) => (
              <Area
                activeDot={{ r: 3, strokeWidth: 0 }}
                dataKey={s.key}
                fill={`url(#${id}-${s.key})`}
                isAnimationActive={false}
                key={s.key}
                stroke={`var(--color-${s.key})`}
                strokeWidth={1.5}
                type="monotone"
              />
            ))}
          </AreaChart>
        </ChartContainer>
      </dd>
    </div>
  );
};

const NetHint = ({ last }: { last: Point }) => (
  <>
    <IconArrowDown aria-label="in" className="text-chart-1 size-3" />
    {perSecond(last.in)}
    <IconArrowUp aria-label="out" className="text-chart-2 ml-2 size-3" />
    {perSecond(last.out)}
  </>
);

const memoryHint = (last: Point | undefined) => {
  if (!last) {
    return "connecting…";
  }
  return last.memoryLimit
    ? `${Math.round((last.memory / last.memoryLimit) * 100)}% of ${formatBytes(last.memoryLimit)}`
    : "no limit set";
};

/** A running container's resource use, live while shown. */
export const ContainerStats = ({
  agentId,
  stack,
  container,
}: {
  agentId: string;
  stack: string;
  container: string;
}) => {
  const [points, setPoints] = useState<Point[]>([]);
  const [error, setError] = useState<string>();

  useEffect(() => {
    let ws: WebSocket | undefined;
    const abort = new AbortController();
    const { signal } = abort;
    const decoder = new TextDecoder();
    const open = async () => {
      ws = await openStream(
        { agentId, container, method: "stats", stack },
        signal
      );
      ws.addEventListener("message", (e) => {
        if (typeof e.data === "string") {
          setError(errorOf(e.data));
          return;
        }
        const sample = JSON.parse(
          decoder.decode(e.data as ArrayBuffer)
        ) as Sample;
        setPoints((old) => addSample(old, sample, Date.now()));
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
  }, [agentId, stack, container]);

  const last = points.at(-1);
  const end = last?.t ?? 0;
  const live = Boolean(last) && !error;
  return (
    <section
      aria-label={`${container} resource use`}
      className="overflow-hidden rounded-xl border"
    >
      <header className="flex items-center justify-between gap-3 border-b px-4 py-2.5">
        <h3 className="flex min-w-0 items-center gap-2 font-mono text-xs">
          <span
            aria-hidden
            className={cn(
              "size-1.5 shrink-0 rounded-full",
              live ? "bg-up animate-pulse" : "bg-pending"
            )}
          />
          <span className="truncate">{container}</span>
        </h3>
        <span className="text-muted-foreground shrink-0 text-xs">
          {live ? "Last 3 minutes, live" : "Connecting…"}
        </span>
      </header>
      {error ? (
        <p className="text-destructive p-4 text-sm">{error}</p>
      ) : (
        <dl className="bg-border *:bg-background grid gap-px sm:grid-cols-3">
          <Meter
            data={points}
            end={end}
            floor={5}
            format={percent}
            hint={last ? `peak ${percent(peak(points, "cpu"))}` : "connecting…"}
            label="CPU"
            series={[{ color: "var(--chart-1)", key: "cpu", label: "CPU" }]}
          >
            {last ? percent(last.cpu) : "—"}
          </Meter>
          <Meter
            data={points}
            end={end}
            floor={1024 * 1024}
            format={formatBytes}
            hint={memoryHint(last)}
            label="Memory"
            series={[
              { color: "var(--chart-1)", key: "memory", label: "Memory" },
            ]}
          >
            {last ? formatBytes(last.memory) : "—"}
          </Meter>
          <Meter
            data={points}
            end={end}
            floor={1024}
            format={perSecond}
            hint={last ? <NetHint last={last} /> : "connecting…"}
            label="Network"
            series={[
              { color: "var(--chart-1)", key: "in", label: "In" },
              { color: "var(--chart-2)", key: "out", label: "Out" },
            ]}
          >
            {last ? perSecond(last.net) : "—"}
          </Meter>
        </dl>
      )}
    </section>
  );
};
