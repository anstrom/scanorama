// @vitest-environment node
import { describe, it, expect } from "vitest";
import { scanOrigin } from "./scan-origin";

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
