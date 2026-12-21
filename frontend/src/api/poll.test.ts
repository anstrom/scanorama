import { describe, it, expect, beforeEach } from "vitest";
import { pollInterval, pollingPaused } from "./poll";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../lib/auth";

describe("pollInterval", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("returns the interval while no sign-in is pending", () => {
    expect(pollingPaused()).toBe(false);
    expect(pollInterval(30_000)()).toBe(30_000);
    expect(pollInterval(false)()).toBe(false);
  });

  it("pauses while the sign-in prompt is open and resumes after sign-in", () => {
    const interval = pollInterval(30_000);
    markAuthRequired();
    expect(pollingPaused()).toBe(true);
    expect(interval()).toBe(false);

    markSignedIn();
    expect(pollingPaused()).toBe(false);
    expect(interval()).toBe(30_000);
  });
});
