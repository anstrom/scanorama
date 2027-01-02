// @vitest-environment node
import { describe, it, expect, vi, afterEach } from "vitest";
import {
  countSummary,
  describeGroupAdd,
  cidrTooLargeToScan,
  formatRelativeTime,
  formatAbsoluteTime,
  formatDuration,
  formatJobDuration,
  formatTargets,
  describeCron,
  formatSchedulerTime,
  formatInZone,
  generateId,
  overLimit,
  validatePortSpec,
} from "./utils";

afterEach(() => {
  vi.useRealTimers();
});

// ── formatRelativeTime ────────────────────────────────────────────────────────

describe("formatRelativeTime", () => {
  function freeze(isoNow: string) {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(isoNow));
  }

  it('returns "just now" for 0 seconds ago', () => {
    freeze("2024-06-01T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("just now");
  });

  it('returns "just now" for 59 seconds ago', () => {
    freeze("2024-06-01T12:00:59Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("just now");
  });

  it('returns "1m ago" for exactly 60 seconds ago', () => {
    freeze("2024-06-01T12:01:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1m ago");
  });

  it('returns "30m ago" for 30 minutes ago', () => {
    freeze("2024-06-01T12:30:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("30m ago");
  });

  it('returns "59m ago" for 59 minutes ago', () => {
    freeze("2024-06-01T12:59:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("59m ago");
  });

  it('returns "1h ago" for exactly 1 hour ago', () => {
    freeze("2024-06-01T13:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1h ago");
  });

  it('returns "5h ago" for 5 hours ago', () => {
    freeze("2024-06-01T17:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("5h ago");
  });

  it('returns "23h ago" for 23 hours ago', () => {
    freeze("2024-06-02T11:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("23h ago");
  });

  it('returns "1d ago" for exactly 1 day ago', () => {
    freeze("2024-06-02T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1d ago");
  });

  it('returns "3d ago" for 3 days ago', () => {
    freeze("2024-06-04T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("3d ago");
  });

  it('returns "6d ago" for 6 days ago', () => {
    freeze("2024-06-07T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("6d ago");
  });

  const FUT = { future: true };

  it('opt-in future: +59 s is "in less than a minute", +60 s is "in 1m"', () => {
    freeze("2024-06-01T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:59Z", FUT)).toBe("in less than a minute");
    expect(formatRelativeTime("2024-06-01T12:01:00Z", FUT)).toBe("in 1m");
  });

  it('opt-in future: minutes, hours and days ahead', () => {
    freeze("2024-06-01T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:05:00Z", FUT)).toBe("in 5m");
    expect(formatRelativeTime("2024-06-01T13:00:00Z", FUT)).toBe("in 1h");
    expect(formatRelativeTime("2024-06-01T15:00:00Z", FUT)).toBe("in 3h");
    expect(formatRelativeTime("2024-06-03T12:00:00Z", FUT)).toBe("in 2d");
  });

  it("opt-in future: exactly +7 d falls back to the locale date", () => {
    freeze("2024-06-01T12:00:00Z");
    const t = "2024-06-08T12:00:00Z";
    expect(formatRelativeTime(t, FUT)).toBe(new Date(t).toLocaleDateString());
  });

  it('clamps future timestamps to "just now" without the opt-in', () => {
    freeze("2024-06-01T12:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:05:00Z")).toBe("just now");
    expect(formatRelativeTime("2024-06-03T12:00:00Z")).toBe("just now");
  });

  it("keeps sub-minute past rounding: 59.5 s ago is just now", () => {
    freeze("2024-06-01T12:00:59.500Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("just now");
  });

  it('renders "—" for an invalid date', () => {
    expect(formatRelativeTime("")).toBe("—");
    expect(formatRelativeTime("garbage")).toBe("—");
  });

  it("returns a locale date string for 7 days ago (exactly at boundary)", () => {
    freeze("2024-06-08T12:00:00Z");
    const result = formatRelativeTime("2024-06-01T12:00:00Z");
    // Should not be a relative string — falls through to toLocaleDateString()
    expect(result).not.toMatch(/ago$/);
    expect(result).not.toBe("just now");
    expect(result.length).toBeGreaterThan(0);
  });

  it("returns a locale date string for dates older than a week", () => {
    freeze("2024-07-01T12:00:00Z");
    const result = formatRelativeTime("2024-06-01T12:00:00Z");
    expect(result).not.toMatch(/ago$/);
    expect(result.length).toBeGreaterThan(0);
  });

  it("accepts a Date object as input", () => {
    freeze("2024-06-01T12:05:00Z");
    const date = new Date("2024-06-01T12:00:00Z");
    expect(formatRelativeTime(date)).toBe("5m ago");
  });

  it("floors minutes correctly (89 seconds → 1m ago)", () => {
    freeze("2024-06-01T12:01:29Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1m ago");
  });

  it("floors hours correctly (119 minutes → 1h ago)", () => {
    freeze("2024-06-01T13:59:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1h ago");
  });

  it("floors days correctly (47 hours → 1d ago)", () => {
    freeze("2024-06-03T11:00:00Z");
    expect(formatRelativeTime("2024-06-01T12:00:00Z")).toBe("1d ago");
  });
});

// ── formatAbsoluteTime ────────────────────────────────────────────────────────

describe("formatAbsoluteTime", () => {
  it("accepts an ISO string and returns a non-empty string", () => {
    const result = formatAbsoluteTime("2024-06-01T12:00:00Z");
    expect(result).toBeTruthy();
    expect(typeof result).toBe("string");
  });

  it("accepts a Date object and returns a non-empty string", () => {
    const result = formatAbsoluteTime(new Date("2024-06-01T12:00:00Z"));
    expect(result).toBeTruthy();
    expect(typeof result).toBe("string");
  });

  it("produces the same output for equivalent string and Date inputs", () => {
    const iso = "2024-06-01T12:00:00Z";
    expect(formatAbsoluteTime(iso)).toBe(formatAbsoluteTime(new Date(iso)));
  });

  it("produces different output for different timestamps", () => {
    const a = formatAbsoluteTime("2024-01-01T00:00:00Z");
    const b = formatAbsoluteTime("2024-12-31T23:59:59Z");
    expect(a).not.toBe(b);
  });
});

// ── describeCron ──────────────────────────────────────────────────────────────

describe("formatSchedulerTime", () => {
  it("shows the scheduler hour and the browser-local equivalent", () => {
    const { scheduler, local } = formatSchedulerTime("2030-01-01T02:00:00Z", "UTC");
    expect(scheduler).toMatch(/2:00:00\s?AM UTC|02:00:00 UTC/);
    // Vitest runs in the host's zone; local is null only when it is UTC.
    const hostOffset = new Date("2030-01-01T02:00:00Z").getTimezoneOffset();
    expect(local === null).toBe(hostOffset === 0);
  });

  it("uses the scheduler's zone, not the browser's, for the hour", () => {
    const { scheduler } = formatSchedulerTime("2030-07-01T00:00:00Z", "Asia/Tokyo");
    expect(scheduler).toMatch(/9:00:00\s?AM|09:00:00/);
  });

  it("falls back to UTC for an unknown zone name", () => {
    expect(formatInZone("2030-01-01T02:00:00Z", "Not/AZone")).toMatch(/UTC/);
  });
});

describe("formatSchedulerTime with an invalid zone", () => {
  it("does not throw and reads as UTC", () => {
    for (const zone of ["CEST", "posix/Europe/Oslo"]) {
      const { scheduler } = formatSchedulerTime("2030-01-01T02:00:00Z", zone);
      expect(scheduler).toMatch(/UTC/);
    }
  });
});

describe("describeCron steps", () => {
  it("uses singular units for a step of 1", () => {
    expect(describeCron("*/1 * * * *")).toBe("Every minute");
    expect(describeCron("0 */1 * * *")).toBe("Every hour");
  });
  it("does not splice a step into a fixed-time summary", () => {
    expect(describeCron("*/5 9 * * *")).toBe("*/5 9 * * *");
  });
  it("describes hours that follow each other, also past midnight", () => {
    expect(describeCron("0 9-17 * * *")).toBe("Every hour from 09:00 to 17:00");
    expect(describeCron("10 0-1,5-23 * * *")).toBe("Every hour from 05:10 to 01:10");
  });
  it("leaves ranges that it can't put in a few words as they are", () => {
    for (const expr of ["0 1-3,7-9 * * *", "0 0-23 * * *", "0 22-2 * * *", "0 9-17 * * 1"])
      expect(describeCron(expr)).toBe(expr);
  });
  it("summarizes step expressions", () => {
    expect(describeCron("*/5 * * * *")).toBe("Every 5 minutes");
    expect(describeCron("0 */6 * * *")).toBe("Every 6 hours");
  });
});

describe("describeCron", () => {
  it.each([
    "*/15 * * * 1",
    "0 * * * 1",
    "30 */2 * * 1",
    "*/5 9 * * 1",
    "0 9-17 * * 1",
    "*/45 * * * *",
    "0 */5 * * *",
  ])("keeps the cron expression when the frequency cannot be summarized (%s)", (expr) => {
    expect(describeCron(expr)).toBe(expr);
  });
  it.each([
    ["20 */6 * * *", "Every 6 hours at :20"],
    ["5 */1 * * *", "Every hour at :05"],
    ["0,30 * * * *", "Every hour at :00 and :30"],
    ["5,25,45 * * * *", "Every hour at :05, :25 and :45"],
    ["15 6,18 * * *", "Every day at 06:15 and 18:15"],
  ])("describes %s as %s", (expr, text) => {
    expect(describeCron(expr)).toBe(text);
  });
  it('returns "Every minute" for "* * * * *"', () => {
    expect(describeCron("* * * * *")).toBe("Every minute");
  });

  it('returns "Every day at 02:00" for "0 2 * * *"', () => {
    expect(describeCron("0 2 * * *")).toBe("Every day at 02:00");
  });

  it('returns "Every day at 14:30" for "30 14 * * *"', () => {
    expect(describeCron("30 14 * * *")).toBe("Every day at 14:30");
  });

  it('returns "Every hour at :30" for "30 * * * *"', () => {
    expect(describeCron("30 * * * *")).toBe("Every hour at :30");
  });

  it('returns "Every Monday at 09:00" for "0 9 * * 1"', () => {
    expect(describeCron("0 9 * * 1")).toBe("Every Monday at 09:00");
  });

  it('returns "Every Friday at 14:00" for "0 14 * * 5"', () => {
    expect(describeCron("0 14 * * 5")).toBe("Every Friday at 14:00");
  });

  it("returns the raw expression when dom is not a wildcard", () => {
    expect(describeCron("0 2 1 * *")).toBe("0 2 1 * *");
  });

  it("returns the raw expression when input has fewer than 5 parts", () => {
    expect(describeCron("0 2 * *")).toBe("0 2 * *");
  });
});

// ── generateId ────────────────────────────────────────────────────────────────

const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("generateId", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("uses crypto.randomUUID when available", () => {
    expect(generateId()).toMatch(UUID_V4);
  });

  it("falls back to getRandomValues outside a secure context", () => {
    vi.stubGlobal("crypto", { getRandomValues: crypto.getRandomValues.bind(crypto) });
    const a = generateId();
    const b = generateId();
    expect(a).toMatch(UUID_V4);
    expect(b).toMatch(UUID_V4);
    expect(a).not.toBe(b);
  });
});

// ── formatJobDuration ─────────────────────────────────────────────────────────

describe("formatJobDuration", () => {
  it.each([
    [850_000_000, "850 ms"],
    [12_400_000_000, "12.4 s"],
    [185_000_000_000, "3 m 5 s"],
    [4_800_000_000_000, "1 h 20 m"],
  ])("formats %d ns as %s", (ns, want) => {
    expect(formatJobDuration(ns)).toBe(want);
  });
});

describe("formatDuration", () => {
  it.each([
    [0, "0 ms"],
    [46.932, "47 ms"],
    [999, "999 ms"],
    [1000, "1.0 s"],
    [1563, "1.6 s"],
    [24199, "24.2 s"],
    [59_949, "59.9 s"],
    [59_960, "1 m 0 s"],
    [185_000, "3 m 5 s"],
    [3_599_000, "59 m 59 s"],
    [4_800_000, "1 h 20 m"],
  ])("formats %d ms as %s", (ms, want) => {
    expect(formatDuration(ms)).toBe(want);
  });

  it.each([-1, Number.NaN, Number.POSITIVE_INFINITY])(
    "renders %s as an em-dash",
    (ms) => {
      expect(formatDuration(ms)).toBe("—");
    },
  );
});

describe("cidrTooLargeToScan", () => {
  it.each([
    ["10.0.0.0/16", false],
    ["10.0.0.0/24", false],
    ["10.0.0.0/15", true],
    ["10.0.0.0/8", true],
    ["0.0.0.0/0", true],
    ["fd00::/112", false],
    ["fd00::/120", false],
    ["fd00::/111", true],
    ["fd00::/64", true],
    ["10.0.0.1", false],
    ["10.0.0.0/x", false],
  ])("%s → %s", (cidr, want) => {
    expect(cidrTooLargeToScan(cidr)).toBe(want);
  });
});

describe("describeGroupAdd", () => {
  it("reports the hosts the API added", () => {
    expect(describeGroupAdd(1)).toBe("Added 1 host to group.");
    expect(describeGroupAdd(3)).toBe("Added 3 hosts to group.");
  });

  it("says so when every host was already a member", () => {
    expect(describeGroupAdd(0)).toBe("The selected hosts are already in the group.");
  });
});

// ── formatTargets ─────────────────────────────────────────────────────────────

describe("formatTargets", () => {
  it("renders an em-dash for no targets", () => {
    expect(formatTargets(undefined)).toBe("—");
    expect(formatTargets(null)).toBe("—");
    expect(formatTargets([])).toBe("—");
  });

  it("lists up to two targets in full", () => {
    expect(formatTargets(["10.0.0.0/23"])).toBe("10.0.0.0/23");
    expect(formatTargets(["10.0.0.1", "10.0.0.2"])).toBe("10.0.0.1, 10.0.0.2");
  });

  it("summarizes targets past the first two", () => {
    const targets = Array.from({ length: 12 }, (_, i) => `10.0.1.${i + 1}`);
    expect(formatTargets(targets)).toBe("10.0.1.1, 10.0.1.2 +10 more");
  });

  it("honors a custom count of targets shown", () => {
    expect(formatTargets(["a", "b", "c", "d"], 3)).toBe("a, b, c +1 more");
  });
});

describe("countSummary", () => {
  it("counts the items", () => {
    expect(countSummary(58, undefined, "host")).toBe("58 hosts");
    expect(countSummary(1, undefined, "host")).toBe("1 host");
    expect(countSummary(0, undefined, "host")).toBe("0 hosts");
  });

  it("shows how many of all items match while a filter narrows the list", () => {
    expect(countSummary(12, 58, "host")).toBe("12 of 58 hosts");
    expect(countSummary(1, 58, "host")).toBe("1 of 58 hosts");
  });

  it("shows a plain count when the filter matches everything", () => {
    expect(countSummary(58, 58, "host")).toBe("58 hosts");
  });
});

describe("overLimit", () => {
  it("counts characters, not UTF-16 units", () => {
    expect(overLimit("😀😀😀😀", 4)).toBe(false);
    expect(overLimit("界界界界界", 4)).toBe(true);
  });

  it("counts the text as it is sent, without surrounding spaces", () => {
    expect(overLimit("  abcd  ", 4)).toBe(false);
  });
});

describe("validatePortSpec", () => {
  it.each(["22,80", " 22 , 80 ", "22,80,", "22, ", "T:22,U:53,"])("accepts %j", (spec) => {
    expect(validatePortSpec(spec)).toBeNull();
  });

  it.each(["22,,80", ",22", "22,,", "22, ,80", ",", "T:22,,U:53"])(
    "refuses the empty entry in %j",
    (spec) => {
      expect(validatePortSpec(spec)).toBe("Empty port entry: remove the extra comma.");
    },
  );
});
