import { type ClassValue, clsx } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// The page count for a pagination bar. A later page that failed to load has no
// total, so count up to the open page: Previous stays usable.
export function shownPageCount(page: number, totalPages: number, isError: boolean): number {
  return isError ? Math.max(page, totalPages) : totalPages;
}

const SECS_MINUTE = 60;
const SECS_HOUR = 3600;
const SECS_DAY = 86400;
const SECS_WEEK = 604800;

// formatRelativeTime renders a timestamp relative to now: "5m ago" for the
// past. A future timestamp is clock skew and reads "just now" unless the
// caller opts in with { future: true } (schedule next runs), which gives
// "in 5m" or "in less than a minute". An unparseable date renders "—".
export function formatRelativeTime(
  date: string | Date,
  opts: { future?: boolean } = {},
): string {
  const then = new Date(date);
  const ms = then.getTime();
  if (Number.isNaN(ms)) return "—";
  const delta = Math.trunc((ms - Date.now()) / 1000);
  const future = delta > 0;
  const seconds = Math.abs(delta);

  if (opts.future && future && seconds < SECS_MINUTE) return "in less than a minute";
  if (seconds < SECS_MINUTE || (future && !opts.future)) return "just now";
  if (seconds >= SECS_WEEK) return then.toLocaleDateString();
  let value: string;
  if (seconds < SECS_HOUR) value = `${Math.floor(seconds / SECS_MINUTE)}m`;
  else if (seconds < SECS_DAY) value = `${Math.floor(seconds / SECS_HOUR)}h`;
  else value = `${Math.floor(seconds / SECS_DAY)}d`;
  return future ? `in ${value}` : `${value} ago`;
}

const NS_PER_MS = 1e6;
const MS_PER_SECOND = 1000;
const SECONDS_PER_MINUTE = 60;
const SECONDS_PER_HOUR = 3600;

// formatDuration renders a length of time given in milliseconds as "47 ms",
// "24.2 s", "3 m 5 s" or "1 h 20 m". It is the one duration format used across
// the UI.
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "—";
  if (ms < MS_PER_SECOND) return `${Math.round(ms)} ms`;
  // Round to tenths first so 59.96 s becomes "1 m 0 s" rather than "60.0 s".
  const tenths = Math.round(ms / (MS_PER_SECOND / 10));
  const seconds = tenths / 10;
  if (seconds < SECONDS_PER_MINUTE) return `${seconds.toFixed(1)} s`;
  const whole = Math.round(ms / MS_PER_SECOND);
  if (whole < SECONDS_PER_HOUR) {
    return `${Math.floor(whole / SECONDS_PER_MINUTE)} m ${whole % SECONDS_PER_MINUTE} s`;
  }
  const minutes = Math.floor((whole % SECONDS_PER_HOUR) / SECONDS_PER_MINUTE);
  return `${Math.floor(whole / SECONDS_PER_HOUR)} h ${minutes} m`;
}

// formatJobDuration renders a Go time.Duration, which the API sends as
// nanoseconds.
export function formatJobDuration(ns: number): string {
  return formatDuration(ns / NS_PER_MS);
}

export function formatAbsoluteTime(date: string | Date): string {
  return new Date(date).toLocaleString();
}

/** Formats an instant as a date in the viewer's locale, with a written month. */
export function formatCalendarDate(date: string | Date): string {
  return new Date(date).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
}

// formatInZone renders an instant in an IANA zone with its short name, e.g.
// "12/18/2026, 2:00:00 AM CET". An unknown zone falls back to UTC, labeled.
export function formatInZone(date: string | Date, timeZone?: string): string {
  const d = new Date(date);
  if (Number.isNaN(d.getTime())) return "—";
  try {
    return d.toLocaleString(undefined, { timeZone, timeZoneName: "short" });
  } catch {
    return d.toLocaleString(undefined, { timeZone: "UTC", timeZoneName: "short" });
  }
}

// formatSchedulerTime renders an instant the way the scheduler sees it, and
// adds the browser-local equivalent only when it reads differently.
export function formatSchedulerTime(
  date: string | Date,
  schedulerZone?: string,
): { scheduler: string; local: string | null } {
  const scheduler = formatInZone(date, schedulerZone);
  if (!schedulerZone) return { scheduler, local: null };
  const d = new Date(date);
  if (Number.isNaN(d.getTime())) return { scheduler, local: null };
  let zoned: string;
  try {
    zoned = d.toLocaleString(undefined, { timeZone: schedulerZone, hour12: false });
  } catch {
    // An unknown zone was already shown as UTC by formatInZone.
    zoned = d.toLocaleString(undefined, { timeZone: "UTC", hour12: false });
  }
  const sameClock = zoned === d.toLocaleString(undefined, { hour12: false });
  return { scheduler, local: sameClock ? null : formatInZone(date) };
}

/**
 * The first and last hour of an hour field with a range, such as 9-17, when its
 * hours follow each other. They may pass midnight: 0-1,5-23 runs from 5 to 1.
 */
function hourSpan(field: string): [string, string] | undefined {
  if (!/^\d+(-\d+)?(,\d+(-\d+)?)*$/.test(field) || !field.includes("-")) return;
  const hours = new Set<number>();
  for (const part of field.split(",")) {
    const [from, to = from] = part.split("-").map(Number);
    if (from > to || to > 23) return;
    for (let hour = from; hour <= to; hour++) hours.add(hour);
  }
  const starts = [...hours].filter((hour) => !hours.has((hour + 23) % 24));
  if (starts.length !== 1) return;
  return [String(starts[0]), String((starts[0] + hours.size - 1) % 24)];
}

export function describeCron(expr: string): string {
  const parts = expr.trim().split(/\s+/);
  if (parts.length !== 5) return expr;
  const [min, hr, dom, month, dow] = parts;

  const DAYS = [
    "Sunday",
    "Monday",
    "Tuesday",
    "Wednesday",
    "Thursday",
    "Friday",
    "Saturday",
  ];
  const allStar = (v: string) => v === "*";

  const timeStr = (h: string, m: string) =>
    `${h.padStart(2, "0")}:${m.padStart(2, "0")}`;

  const step = (v: string) => /^\*\/([1-9]\d*)$/.exec(v)?.[1];
  const plural = (n: string, unit: string) =>
    n === "1" ? `Every ${unit}` : `Every ${n} ${unit}s`;
  const minuteStep = step(min);
  const hourStep = step(hr);
  if (minuteStep && 60 % Number(minuteStep) === 0 && [hr, dom, month, dow].every(allStar))
    return plural(minuteStep, "minute");
  const num = (v: string) => /^\d+$/.test(v);
  if (num(min) && hourStep && 24 % Number(hourStep) === 0 && [dom, month, dow].every(allStar))
    return plural(hourStep, "hour") + (Number(min) === 0 ? "" : ` at :${min.padStart(2, "0")}`);

  if ([min, hr, dom, month, dow].every(allStar)) return "Every minute";
  if (allStar(min) && [hr, dom, month, dow].every(allStar))
    return "Every minute"; // same
  const numList = (v: string) => /^\d+(,\d+)+$/.test(v);
  const joined = (values: string[]) =>
    `${values.slice(0, -1).join(", ")} and ${values.at(-1)}`;
  if (numList(min) && [hr, dom, month, dow].every(allStar))
    return `Every hour at ${joined(min.split(",").map((m) => `:${m.padStart(2, "0")}`))}`;
  if (num(min) && numList(hr) && [dom, month, dow].every(allStar))
    return `Every day at ${joined(hr.split(",").map((h) => timeStr(h, min)))}`;
  const span = num(min) && [dom, month, dow].every(allStar) ? hourSpan(hr) : undefined;
  if (span) return `Every hour from ${timeStr(span[0], min)} to ${timeStr(span[1], min)}`;
  if (num(hr) && min === "0" && [dom, month, dow].every(allStar))
    return `Every day at ${timeStr(hr, "0")}`;
  if (num(min) && num(hr) && [dom, month, dow].every(allStar))
    return `Every day at ${timeStr(hr, min)}`;
  if (num(min) && allStar(hr) && [dom, month, dow].every(allStar))
    return `Every hour at :${min.padStart(2, "0")}`;
  if (/^[0-6]$/.test(dow) && num(hr) && num(min) && [dom, month].every(allStar))
    return `Every ${DAYS[Number(dow)]} at ${timeStr(hr, min)}`;
  return expr;
}

/**
 * Validates an nmap-style port specification.
 * Returns an error message string, or null if the spec is valid.
 * Accepts: single ports (22), ranges (1-1024), comma-separated (22,80,443),
 * protocol-prefixed (T:22, U:53), and combinations.
 */
export function validatePortSpec(spec: string): string | null {
  const trimmed = spec.trim();
  if (!trimmed) return "Port specification is required.";

  // Strip optional leading protocol prefix for the whole spec (T: or U:)
  // Individual tokens can also have T:/U: prefixes
  const tokens = trimmed.split(",").map((t) => t.trim());
  // nmap, and so the API, allows one trailing comma and no other empty entry.
  if (tokens.length > 1 && tokens[tokens.length - 1] === "") tokens.pop();
  if (tokens.includes("")) return "Empty port entry: remove the extra comma.";

  for (const raw of tokens) {
    // Strip per-token protocol prefix
    const t = raw.replace(/^[TtUu]:/, "");

    // All-ports shorthand
    if (t === "-" || t === "*") continue;

    // Range: lo-hi
    const rangeMatch = t.match(/^(\d+)-(\d+)$/);
    if (rangeMatch) {
      const lo = parseInt(rangeMatch[1], 10);
      const hi = parseInt(rangeMatch[2], 10);
      if (lo < 1 || hi > 65535)
        return `Port range ${lo}-${hi}: values must be between 1 and 65535.`;
      if (lo > hi) return `Port range ${lo}-${hi}: start must not exceed end.`;
      continue;
    }

    // Single port
    const portMatch = t.match(/^\d+$/);
    if (portMatch) {
      const p = parseInt(t, 10);
      if (p < 1 || p > 65535) return `Port ${p}: must be between 1 and 65535.`;
      continue;
    }

    return `Invalid port token: "${raw}".`;
  }

  return null;
}

/**
 * Converts an unknown thrown value from an API call into a human-readable
 * error message. Handles both Error instances and raw API ErrorResponse objects.
 */
export function formatApiError(err: unknown): string {
  if (err instanceof Error) return err.message;
  if (err && typeof err === "object") {
    const e = err as Record<string, unknown>;
    if (typeof e["message"] === "string" && e["message"]) return e["message"];
    if (typeof e["error"] === "string" && e["error"]) return e["error"];
  }
  return "An unexpected error occurred.";
}

const UUID_BYTES = 16;
const VERSION_BYTE = 6;
const VARIANT_BYTE = 8;

/**
 * Returns a random v4 UUID. crypto.randomUUID() only exists in secure
 * contexts (HTTPS or localhost), so plain-HTTP deployments reached by IP fall
 * back to crypto.getRandomValues(), which is available everywhere.
 */
/** Toast text for adding hosts to a group, from the count the API reports. */
export function describeGroupAdd(added: number): string {
  if (added === 0) return "The selected hosts are already in the group.";
  return `Added ${added} host${added !== 1 ? "s" : ""} to group.`;
}

export function generateId(): string {
  if (typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  const bytes = crypto.getRandomValues(new Uint8Array(UUID_BYTES));
  bytes[VERSION_BYTE] = (bytes[VERSION_BYTE] & 0x0f) | 0x40;
  bytes[VARIANT_BYTE] = (bytes[VARIANT_BYTE] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/**
 * Most host bits a scan's CIDR target may have: the server caps a scan at
 * 65,536 addresses, an IPv4 /16 or an IPv6 /112 (services.MaxScanAddresses).
 */
export const MAX_SCAN_ADDRESS_BITS = 16;

/**
 * Reports whether a CIDR range covers more addresses than one scan may
 * target. A string without a prefix length counts as a single address.
 */
export function cidrTooLargeToScan(cidr: string): boolean {
  const slash = cidr.lastIndexOf("/");
  if (slash < 0) return false;
  const prefix = Number(cidr.slice(slash + 1));
  if (!Number.isInteger(prefix)) return false;
  const bits = cidr.includes(":") ? 128 : 32;
  return bits - prefix > MAX_SCAN_ADDRESS_BITS;
}

// TARGETS_SHOWN is how many scan targets formatTargets lists before it
// summarizes the rest.
export const TARGETS_SHOWN = 2;

// formatTargets renders scan targets compactly: up to TARGETS_SHOWN of them,
// then "+N more", so a scan of many hosts fits on one line. No targets is "—".
export function formatTargets(
  targets: readonly string[] | null | undefined,
  shown = TARGETS_SHOWN,
): string {
  if (!targets || targets.length === 0) return "—";
  const head = targets.slice(0, shown).join(", ");
  const rest = targets.length - shown;
  return rest > 0 ? `${head} +${rest} more` : head;
}

/**
 * "58 hosts", or "12 of 58 hosts" when a filter narrows the list and the
 * unfiltered total is known.
 */
export function countSummary(
  total: number,
  unfilteredTotal: number | undefined,
  noun: string,
): string {
  const label = (n: number) => `${n} ${noun}${n === 1 ? "" : "s"}`;
  if (unfilteredTotal !== undefined && unfilteredTotal > total) {
    return `${total} of ${label(unfilteredTotal)}`;
  }
  return label(total);
}

/**
 * The number of characters in text, as the server's length limits count them.
 * text.length counts UTF-16 units instead, which is two for some characters.
 */
export function charCount(text: string): number {
  return [...text].length;
}

/**
 * Whether text, sent without surrounding spaces, is over a server limit of max
 * characters. Fields keep what was typed and block saving instead of cutting:
 * maxLength counts UTF-16 units, and cutting changes what the user entered.
 */
export function overLimit(text: string, max: number): boolean {
  return charCount(text.trim()) > max;
}
