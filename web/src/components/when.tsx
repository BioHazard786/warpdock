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

const localTime = new Intl.DateTimeFormat(undefined, { timeStyle: "short" });
const utcTime = new Intl.DateTimeFormat("en-GB", {
  timeStyle: "short",
  timeZone: "UTC",
});

const FORMATS = {
  both: { local, utc, zone: " UTC" },
  date: { local: localDate, utc: utcDate, zone: "" },
  time: { local: localTime, utc: utcTime, zone: " UTC" },
};

/** Server render shows UTC (deterministic); after hydration it switches to the viewer's local time. */
export const When = ({
  dateOnly = false,
  timeOnly = false,
  value,
}: {
  dateOnly?: boolean;
  timeOnly?: boolean;
  value: Date | number;
}) => {
  const hydrated = useHydrated();
  const date = new Date(value);
  let format = FORMATS.both;
  if (dateOnly) {
    format = FORMATS.date;
  } else if (timeOnly) {
    format = FORMATS.time;
  }
  const text = hydrated
    ? format.local.format(date)
    : `${format.utc.format(date)}${format.zone}`;
  return <time dateTime={date.toISOString()}>{text}</time>;
};
