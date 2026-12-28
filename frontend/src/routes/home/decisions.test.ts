// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ExpiringCertificate } from "../../api/hooks/use-expiring-certs";
import { certificateName, expiryText, groupFailures, splitCertificates } from "./decisions";

const NOW = Date.parse("2026-12-23T12:00:00Z");
const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const iso = (ms: number) => new Date(ms).toISOString();

const cert = (days: number, extra: Partial<ExpiringCertificate> = {}): ExpiringCertificate => ({
  host_id: `h${days}`,
  host_ip: "192.0.2.1",
  hostname: "",
  port: 443,
  protocol: "tcp",
  subject_cn: `c${days}`,
  not_after: iso(NOW + days * DAY + HOUR),
  days_left: days,
  scanned_at: iso(NOW - HOUR),
  ...extra,
});

describe("groupFailures", () => {
  it("has one entry per target list, latest first", () => {
    const scan = (id: string, targets: string[], hoursAgo: number, error_message?: string) => ({
      id,
      targets,
      error_message,
      completed_at: iso(NOW - hoursAgo * HOUR),
    });
    const got = groupFailures([
      scan("a1", ["10.0.0.1", "10.0.0.2"], 5, "timed out"),
      scan("b", ["10.0.0.3"], 3),
      scan("a2", ["10.0.0.2", "10.0.0.1"], 1, "nmap failed"),
    ]);
    expect(got.map((f) => [f.run.id, f.reason, f.count])).toEqual([
      ["a2", "nmap failed", 2],
      ["b", undefined, 1],
    ]);
  });

  it("reads the networks and error of a discovery", () => {
    const run = { id: "d1", networks: ["10.0.0.0/24"], last_error: "nmap failed" };
    expect(groupFailures([run])).toEqual([{ run, reason: "nmap failed", count: 1 }]);
  });

  it("falls back to the start or creation time", () => {
    const got = groupFailures<{ id: string; targets: string[]; started_at?: string; created_at?: string }>([
      { id: "none", targets: ["c"] },
      { id: "c", targets: ["b"], created_at: iso(NOW - 2 * HOUR) },
      { id: "s", targets: ["a"], started_at: iso(NOW - HOUR) },
    ]);
    expect(got.map((f) => f.run.id)).toEqual(["s", "c", "none"]);
  });
});

describe("splitCertificates", () => {
  it("lists the first three that are expired or within a week, and the rest", () => {
    const got = splitCertificates([20, 6, 3, -2, 5, 11].map((d) => cert(d)), NOW);
    expect(got.urgent.map((c) => c.subject_cn)).toEqual(["c-2", "c3", "c5"]);
    expect(got.rest.map((c) => c.subject_cn)).toEqual(["c6", "c11", "c20"]);
    expect(got.restHasExpired).toBe(false);
  });

  it("says when an expired certificate is among the rest", () => {
    const got = splitCertificates([-9, -8, -7, -6].map((d) => cert(d)), NOW);
    expect(got.rest).toHaveLength(1);
    expect(got.restHasExpired).toBe(true);
  });
});

describe("expiryText", () => {
  it.each([
    [-2, "has expired"],
    [0, "expires within a day"],
    [1, "expires in 1 day"],
    [12, "expires in 12 days"],
  ])("%i days left", (days, want) => {
    expect(expiryText(cert(days), NOW)).toBe(want);
  });

  it("says a certificate has expired only when it was observed after expiry", () => {
    expect(expiryText(cert(-2, { scanned_at: iso(NOW - HOUR) }), NOW)).toBe("has expired");
    expect(expiryText(cert(-2, { scanned_at: iso(NOW - 3 * DAY) }), NOW)).toBe("is past its expiry date");
  });

  it("handles a missing date", () => {
    expect(expiryText(cert(1, { not_after: "" }), NOW)).toBe("has no valid expiry date");
  });
});

it("names a certificate by DNS SAN, then CN, then the host's display name, then address", () => {
  const ptr = { hostname: "old.example.test", display_name: "new.example.test", display_name_source: "ptr" };
  expect(certificateName(cert(1, { sans: [" ", " api.test ", "web.test"] }))).toBe("api.test");
  expect(certificateName(cert(1, { subject_cn: "", sans: ["web.test"] }))).toBe("web.test");
  expect(certificateName(cert(1, ptr))).toBe("c1");
  expect(certificateName(cert(1, { subject_cn: "", ...ptr }))).toBe("new.example.test");
  expect(certificateName(cert(1, { subject_cn: "" }))).toBe("192.0.2.1");
});
