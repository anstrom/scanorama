// @vitest-environment node
import { describe, expect, it } from "vitest";
import { networksBeingScanned } from "./running-scans";

const NETWORKS = [
  { id: "office", cidr: "10.0.0.0/24" },
  { id: "campus", cidr: "10.8.0.0/16" },
  { id: "lab", cidr: "fd00::/64" },
];
const scanned = (scan: object) => [
  ...networksBeingScanned(NETWORKS, [{ status: "running", ...scan }]),
];

describe("networksBeingScanned", () => {
  it.each([
    ["an address", ["10.0.0.255"], ["office"]],
    ["an address just outside", ["10.0.1.0"], []],
    ["a part of a network", ["10.8.4.0/24"], ["campus"]],
    ["a range around networks", ["10.0.0.0/8"], ["office", "campus"]],
    ["several targets", ["10.8.0.1", "10.0.0.1"], ["office", "campus"]],
    ["an IPv6 network", ["fd00::/64"], ["lab"]],
    ["a host name", ["nas.example.com"], []],
  ])("finds the networks of %s", (_, targets, want) => {
    expect(scanned({ targets })).toEqual(want);
  });

  it("uses the network a scan was started for", () => {
    expect(scanned({ network_id: "lab", targets: ["fd00::7"] })).toEqual(["lab"]);
  });

  it("ignores scans that are not running", () => {
    expect(scanned({ status: "pending", targets: ["10.0.0.1"] })).toEqual([]);
    expect(scanned({})).toEqual([]);
  });
});
