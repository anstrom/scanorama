// @vitest-environment node
import { describe, it, expect } from "vitest";
import { scanOrigin, scanResultSummary } from "./scan-origin";

describe("scanOrigin", () => {
  it.each([
    [{ source: "api" }, "manual"],
    [{ source: "api", network_id: "n-1" }, "network"],
    [{ source: "auto" }, "smart"],
    [{ source: "auto", network_id: "n-1" }, "smart"],
    [{ source: "scheduled" }, "scheduled"],
    [{ source: "remote" }, "remote"],
    [{ source: "remote", network_id: "n-1" }, "remote"],
    [{}, "manual"],
  ] as const)("%j is %s", (scan, want) => {
    expect(scanOrigin(scan)).toBe(want);
  });
});

describe("scanResultSummary", () => {
  it("reports hosts up and open ports for a completed scan", () => {
    expect(
      scanResultSummary({ status: "completed", hosts_up: 12, open_ports: 7 }),
    ).toEqual({ text: "12 hosts up · 7 open", tone: "default" });
  });

  it("uses the singular for one host", () => {
    expect(
      scanResultSummary({ status: "completed", hosts_up: 1, open_ports: 0 })
        ?.text,
    ).toBe("1 host up · 0 open");
  });

  it("falls back to open ports when the scan recorded no stats", () => {
    expect(
      scanResultSummary({ status: "completed", open_ports: 3 })?.text,
    ).toBe("3 open");
  });

  it("shows the error for a failed scan", () => {
    expect(
      scanResultSummary({ status: "failed", error_message: "Connection refused" }),
    ).toEqual({ text: "Connection refused", tone: "danger" });
    expect(scanResultSummary({ status: "failed" })?.text).toBe("Failed");
  });

  it("does not show a stopped scan as an error", () => {
    expect(
      scanResultSummary({ status: "failed", stopped: true, error_message: "stopped by user" }),
    ).toEqual({ text: "stopped by user", tone: "default" });
  });

  it.each(["pending", "running"] as const)("has no result while %s", (status) => {
    expect(scanResultSummary({ status, hosts_up: 1 })).toBeNull();
  });
});
