// @vitest-environment node
import { describe, expect, it } from "vitest";
import { dayLabel, daysBetween, plural } from "./text";

const at = (y: number, m: number, d: number, h = 12) => new Date(y, m - 1, d, h);

describe("dayLabel", () => {
  const now = at(2026, 12, 23, 9); // a Wednesday

  it.each([
    [at(2026, 12, 23, 1), "Today"],
    [at(2026, 12, 23, 10), "Today"], // clock skew
    [at(2026, 12, 22, 23), "Yesterday"],
    [at(2026, 12, 21, 1), "Monday"],
    [at(2026, 12, 17, 1), "Thursday"],
    [at(2026, 12, 16, 23), "Dec 16"], // same weekday as today
  ])("labels %s", (date, want) => {
    expect(dayLabel(date.toISOString(), now)).toBe(want);
  });

  it("shows a dash for an invalid date", () => {
    expect(dayLabel("nope", now)).toBe("—");
  });
});

it("daysBetween rounds to whole days", () => {
  expect(daysBetween("2026-12-01T00:00:00Z", "2026-12-13T02:00:00Z")).toBe(12);
});

it("plural groups thousands", () => {
  expect(plural(1, "host")).toBe("1 host");
  expect(plural(0, "host")).toBe("0 hosts");
  expect(plural(1204, "host")).toBe("1,204 hosts");
});
