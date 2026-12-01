import { useId } from "react";
import { PolarAngleAxis, RadialBar, RadialBarChart } from "recharts";

import { ChartContainer } from "@/components/ui/chart";
import type { Usage } from "@/lib/usage";

// Three quarters of a circle, open at the bottom like a speedometer.
const START = 225;
const END = -45;
const SIZE = { height: 176, width: 176 };
const FULL = [0, 100];
// Diagonal stripes: one every STRIPE px, half as wide, in a darker shade of the ring.
const STRIPE = 5;

/** One ring per resource, the first one outermost, and the fullest of them in the middle. */
export const UsageRings = ({ usage }: { usage: Usage[] }) => {
  const id = useId().replaceAll(":", "");
  const [fullest] = usage.toSorted((a, b) => b.percent - a.percent);
  // Recharts draws from the inside out.
  const data = usage.toReversed().map(({ label, percent }) => ({
    fill: `url(#${id}-${label})`,
    label,
    percent,
  }));
  return (
    // The same figures stand next to the chart as text.
    // Cropped below the ends of the rings, where the square chart is empty.
    <div aria-hidden className="relative h-39 shrink-0 overflow-hidden">
      <ChartContainer
        className="aspect-square size-44"
        config={{}}
        initialDimension={SIZE}
      >
        <RadialBarChart
          accessibilityLayer={false}
          barSize={10}
          data={data}
          endAngle={END}
          innerRadius={46}
          margin={{ bottom: 0, left: 0, right: 0, top: 0 }}
          outerRadius={88}
          startAngle={START}
        >
          <defs>
            {usage.map(({ color, label }) => (
              <pattern
                height={STRIPE}
                id={`${id}-${label}`}
                key={label}
                patternTransform="rotate(45)"
                patternUnits="userSpaceOnUse"
                width={STRIPE}
              >
                <rect fill={color} height={STRIPE} width={STRIPE} />
                <rect
                  fill="black"
                  fillOpacity={0.22}
                  height={STRIPE}
                  width={STRIPE / 2}
                />
              </pattern>
            ))}
          </defs>
          <PolarAngleAxis domain={FULL} tick={false} type="number" />
          <RadialBar
            background
            cornerRadius={5}
            dataKey="percent"
            isAnimationActive={false}
          />
        </RadialBarChart>
      </ChartContainer>
      <div className="pointer-events-none absolute inset-x-0 top-0 flex h-44 flex-col items-center justify-center">
        <span className="font-pixel text-2xl leading-none tabular-nums">
          {Math.round(fullest.percent)}%
        </span>
        <span className="text-muted-foreground text-xs">{fullest.label}</span>
      </div>
    </div>
  );
};
