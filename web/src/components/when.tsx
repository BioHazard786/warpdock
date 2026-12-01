import { useHydrated } from "@tanstack/react-router";

const local = new Intl.DateTimeFormat(undefined, {
  dateStyle: "medium",
  timeStyle: "short",
});
const utc = new Intl.DateTimeFormat("en-GB", {
  dateStyle: "medium",
  timeStyle: "short",
  timeZone: "UTC",
});
const localDate = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });
const utcDate = new Intl.DateTimeFormat("en-GB", {
  dateStyle: "medium",
  timeZone: "UTC",
});

/** Server render shows UTC (deterministic); after hydration it switches to the viewer's local time. */
export const When = ({
  dateOnly = false,
  value,
}: {
  dateOnly?: boolean;
  value: Date | number;
}) => {
  const hydrated = useHydrated();
  const date = new Date(value);
  const format = dateOnly
    ? { local: localDate, utc: utcDate, zone: "" }
    : { local, utc, zone: " UTC" };
  const text = hydrated
    ? format.local.format(date)
    : `${format.utc.format(date)}${format.zone}`;
  return <time dateTime={date.toISOString()}>{text}</time>;
};
