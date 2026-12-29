import { describe, expect, it } from "vitest";
import {
  buildingLayout,
  cellAddress,
  offsetAt,
  windowPosition,
  windowsPath,
} from "./building";

describe("buildingLayout", () => {
  it.each([
    [256, 32, 106], // /24
    [128, 16, 106], // /25
    [512, 64, 106], // /23
    [1024, 64, 202], // /22
    [8, 8, 22], // /29
    [300, 38, 106], // IPv6 network with 300 hosts
  ])("lays out %i windows in %i columns", (cells, columns, height) => {
    expect(buildingLayout(cells)).toMatchObject({ columns, height });
  });

  it("still draws a building for a network without windows", () => {
    expect(buildingLayout(0)).toMatchObject({ columns: 1, height: 22 });
  });
});

describe("offsetAt", () => {
  const layout = buildingLayout(20);

  it("finds the window that windowPosition placed", () => {
    for (const offset of [0, 15, 16, 19]) {
      const { x, y } = windowPosition(layout, offset);
      expect(offsetAt(layout, x + 2, y + 2)).toBe(offset);
    }
  });

  it("finds nothing on the wall or past the last window", () => {
    expect(offsetAt(layout, 1, 20)).toBeNull();
    expect(offsetAt(layout, 20, 1)).toBeNull();
    expect(offsetAt(layout, layout.width - 1, 20)).toBeNull();
    const last = windowPosition(layout, 19);
    expect(offsetAt(layout, last.x + 10, last.y + 2)).toBeNull();
    expect(offsetAt(layout, 10, layout.height + 20)).toBeNull();
  });
});

describe("windowsPath", () => {
  it("draws one shape per window", () => {
    const layout = buildingLayout(16);
    for (const shape of ["full", "outline", "sill", "slash"] as const) {
      expect(windowsPath(layout, [0, 3, 7], shape).match(/M/g)).toHaveLength(3);
    }
    expect(windowsPath(layout, [], "full")).toBe("");
  });
});

describe("cellAddress", () => {
  it.each([
    ["10.0.0.0/24", 32, 7, "10.0.0.7"],
    ["10.20.20.0/23", 32, 300, "10.20.21.44"],
    ["192.168.0.0/16", 24, 3, "192.168.3.0/24"],
    ["240.0.0.0/4", 12, 255, "255.240.0.0/12"],
  ])("%s in /%i windows, window %i is %s", (cidr, prefix, offset, want) => {
    expect(cellAddress(cidr, prefix, offset)).toBe(want);
  });

  it("has no answer for IPv6", () => {
    expect(cellAddress("fd00::/64", 128, 3)).toBeNull();
  });
});
