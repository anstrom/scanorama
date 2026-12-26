import { describe, expect, it } from "vitest";
import { copyName } from "./profile-name";

describe("copyName", () => {
  it("adds the suffix to a name that leaves room for it", () => {
    expect(copyName("Quick scan")).toBe("Quick scan (copy)");
    expect(copyName("a".repeat(93))).toBe(`${"a".repeat(93)} (copy)`);
  });

  it("leaves no double space where the cut ends on a space", () => {
    expect(copyName(`${"a".repeat(92)} tail`)).toBe(`${"a".repeat(92)} (copy)`);
  });
});
