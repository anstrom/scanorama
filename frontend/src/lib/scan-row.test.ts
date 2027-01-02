// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isCombined, scanKind, scanResult, scanStarter, scanSubject } from "./scan-row";

const named = { id: "h", display_name: "printer-hall", display_name_source: "custom" };
const unnamed = { id: "h", display_name: "192.0.2.10", display_name_source: "ip" };

describe("scanSubject", () => {
  it.each([
    ["a device by its name", { host: named, targets: ["192.0.2.10"] }, { name: "printer-hall", detail: "192.0.2.10" }],
    ["a device without a name by its address", { host: unnamed, targets: ["192.0.2.10"] }, { name: "192.0.2.10" }],
    ["a network by its name", { network_name: "Lab", targets: ["192.0.2.0/24"] }, { name: "Lab", detail: "192.0.2.0/24" }],
    ["several targets by the scan's own name", { name: "Weekly", targets: ["192.0.2.1", "192.0.2.2"] },
      { name: "Weekly", detail: "192.0.2.1, 192.0.2.2" }],
    ["one address never by the scan's own name", { name: "Smart Scan: 192.0.2.10", targets: ["192.0.2.10"] },
      { name: "192.0.2.10" }],
  ])("names %s", (_, scan, want) => {
    expect(scanSubject(scan as never)).toEqual(want);
  });
});

describe("scanKind", () => {
  it.each([
    [{ smart_scan: { combined: true } }, "Smart Scan"],
    [{ smart_scan: { stage: "os_detection" } }, "Smart Scan, operating system"],
    [{ smart_scan: { stage: "something_new" } }, "Smart Scan"],
    [{ profile_name: "Web servers", ports: "80" }, "Web servers"],
    [{ ports: "" }, "Common ports"],
    [{ ports: "", scan_type: "udp" }, "Common UDP ports"],
    [{ ports: "1-65535" }, "All TCP ports"],
    [{ ports: "-", scan_type: "syn" }, "All TCP ports"],
    [{ ports: "1-65535", scan_type: "udp" }, "All UDP ports"],
    [{ ports: "22" }, "Port 22"],
    [{ ports: "22,80" }, "Ports 22, 80"],
  ])("%j is %s", (scan, want) => {
    expect(scanKind(scan as never)).toBe(want);
  });

  it("tells a combined Smart Scan from one of its steps", () => {
    expect(isCombined({ smart_scan: { combined: true } })).toBe(true);
    expect(isCombined({ smart_scan: { stage: "os_detection" } })).toBe(false);
    expect(isCombined({})).toBe(false);
  });
});

describe("scanStarter", () => {
  it.each([
    [{ kind: "user", name: "ada", you: true }, "You"],
    [{ kind: "user", name: "ada", you: false }, "ada"],
    [{ kind: "api_key", name: "backup" }, "API key backup"],
    [{ kind: "schedule", name: "Nightly" }, "Nightly"],
    [{ kind: "follow_up" }, "Automatic follow-up"],
    [{ kind: "remote" }, "Another scanner"],
    [undefined, ""],
  ])("%j is %s", (started_by, want) => {
    expect(scanStarter({ started_by } as never)).toBe(want);
  });
});

describe("scanResult", () => {
  it.each([
    [{ status: "completed", host: named, hosts_up: 1, open_ports: 6 }, "Done", "6 open ports"],
    [{ status: "completed", host: named, hosts_up: 1, open_ports: 1 }, "Done", "1 open port"],
    [{ status: "completed", host: named, hosts_up: 1, open_ports: 0 }, "Done", "no open ports"],
    [{ status: "completed", host: named, hosts_up: 0, open_ports: 0 }, "Done", "no answer"],
    [{ status: "completed", hosts_up: 31, open_ports: 80 }, "Done", "31 hosts"],
    // One step may not have looked for ports.
    [{ status: "completed", host: named, hosts_up: 1, open_ports: 0, smart_scan: { stage: "os_detection" } }, "Done", undefined],
    [{ status: "running", smart_scan: { combined: true, step: 2, steps: 4 } }, "Running", "step 2 of 4"],
    [{ status: "running" }, "Running", undefined],
    [{ status: "pending" }, "Waiting", undefined],
    [{ status: "failed", stopped: true, error_message: "stopped by user" }, "Stopped", undefined],
    [{ status: "failed", error_message: "Connection refused" }, "Failed", "Connection refused"],
  ])("%j", (scan, status, detail) => {
    expect(scanResult(scan as never)).toMatchObject({ status });
    expect(scanResult(scan as never).detail).toBe(detail);
  });
});
