import { describe, it, expect } from "vitest";
import { MAX_NAME_LENGTH, buildDNSZoneRequest, initialForm } from "./dns-zone-form";

// One character written as two UTF-16 units.
const wide = "𠀋";

const build = (name: string) =>
  buildDNSZoneRequest({
    ...initialForm(),
    name,
    zoneName: "home.example.com",
    server: "192.0.2.53",
  });

describe("buildDNSZoneRequest name limit", () => {
  it("accepts as many characters as the limit", () => {
    expect(build(wide.repeat(MAX_NAME_LENGTH))).toHaveProperty("body");
  });

  it("refuses one character more", () => {
    expect(build(wide.repeat(MAX_NAME_LENGTH + 1))).toEqual({
      error: `Display name must be at most ${MAX_NAME_LENGTH} characters.`,
    });
  });
});
