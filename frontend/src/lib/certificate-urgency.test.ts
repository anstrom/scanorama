// @vitest-environment node
import { describe, expect, it } from "vitest";
import { certificateUrgency } from "./certificate-urgency";

const DAY = 86_400_000;

describe("certificateUrgency", () => {
  it("uses the same thresholds everywhere", () => {
    const now = Date.parse("2026-03-01T12:00:00Z");
    const level = (days: number) =>
      certificateUrgency(new Date(now + days * DAY + 1000).toISOString(), now)?.level;
    expect(level(-1)).toBe("expired");
    expect(level(0)).toBe("critical");
    expect(level(7)).toBe("critical");
    expect(level(8)).toBe("high");
    expect(level(14)).toBe("high");
    expect(level(15)).toBe("warning");
    expect(level(30)).toBe("warning");
    expect(level(31)).toBe("ok");
  });

  it("rounds days down and flags expiry at the exact moment", () => {
    const now = Date.parse("2026-03-01T12:00:00Z");
    expect(certificateUrgency(new Date(now + 8 * DAY - 1).toISOString(), now)?.daysLeft).toBe(7);
    const expired = certificateUrgency(new Date(now).toISOString(), now);
    expect(expired?.level).toBe("expired");
    expect(expired?.className).toBe("text-danger");
  });

  it("returns null for a missing or invalid date", () => {
    expect(certificateUrgency(undefined, 0)).toBeNull();
    expect(certificateUrgency("nope", 0)).toBeNull();
  });

  it("compares absolute instants, so a UTC offset in not_after does not matter", () => {
    const end = "2026-03-09T00:00:00-08:00"; // 08:00 UTC
    const before = Date.parse("2026-03-08T23:59:59-08:00");
    const after = Date.parse("2026-03-09T00:00:01-08:00");
    expect(certificateUrgency(end, before)?.level).toBe("critical");
    expect(certificateUrgency(end, after)?.level).toBe("expired");
  });
});
