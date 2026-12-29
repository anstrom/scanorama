/** The server's oui.RandomizedLabel describes the address, not a maker. */
export function makerName(value?: string): string | undefined {
  return value === "Randomized MAC" ? undefined : value;
}

/** "1 host", "1,204 hosts". */
export function plural(n: number, noun: string): string {
  return `${n.toLocaleString("en-US")} ${noun}${n === 1 ? "" : "s"}`;
}

const MS_PER_DAY = 86_400_000;
const DAYS_PER_WEEK = 7;

function startOfDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
}

/** "Today", "Yesterday", the weekday within the last week, else the date. */
export function dayLabel(at: string, now = new Date()): string {
  const date = new Date(at);
  if (Number.isNaN(date.getTime())) return "—";
  // Rounded: a day with a clock change is an hour shorter or longer.
  const days = Math.round((startOfDay(now) - startOfDay(date)) / MS_PER_DAY);
  if (days <= 0) return "Today";
  if (days === 1) return "Yesterday";
  if (days < DAYS_PER_WEEK) return date.toLocaleDateString("en-US", { weekday: "long" });
  return date.toLocaleDateString("en-US", { month: "short", day: "numeric" });
}

/** Whole days from one time to a later one, rounded to the nearest. */
export function daysBetween(from: string, to: string): number {
  return Math.round((Date.parse(to) - Date.parse(from)) / MS_PER_DAY);
}
