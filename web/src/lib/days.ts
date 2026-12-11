/** The day a moment belongs to: in UTC on the server, the viewer's own once hydrated (as When shows it). */
export const dayOf = (date: Date, local: boolean) =>
  local
    ? `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`
    : date.toISOString().slice(0, 10);

/** Splits a newest-first list where the day changes, keeping its order. */
export const byDay = <T>(
  items: T[],
  dateOf: (item: T) => Date,
  local: boolean
): T[][] => {
  const days: T[][] = [];
  let current = "";
  for (const item of items) {
    const day = dayOf(dateOf(item), local);
    if (day !== current) {
      days.push([]);
      current = day;
    }
    days.at(-1)?.push(item);
  }
  return days;
};
