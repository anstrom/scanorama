import { describe, it, expect, beforeEach } from "vitest";
import { act, renderHook } from "@testing-library/react";
import {
  authGeneration,
  getAuthState,
  markAuthRequired,
  markSignedIn,
  resetAuthForTests,
  useAuth,
} from "./auth";

describe("auth store", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("starts neither required nor signed in (auth-disabled default)", () => {
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: false });
  });

  it("markAuthRequired opens the prompt and drops signed-in", () => {
    markSignedIn();
    markAuthRequired();
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false });
  });

  it("markAuthRequired is idempotent and does not re-notify", () => {
    const { result } = renderHook(() => useAuth());
    act(() => markAuthRequired());
    const first = result.current;
    act(() => markAuthRequired());
    expect(result.current).toBe(first);
  });

  it("markSignedIn closes the prompt and notifies subscribers", () => {
    const { result } = renderHook(() => useAuth());
    act(() => markAuthRequired());
    act(() => markSignedIn());
    expect(result.current).toEqual({ authRequired: false, signedIn: true });
  });

  it("ignores a 401 from a request started before the latest sign-in", () => {
    const before = authGeneration();
    markSignedIn();
    markAuthRequired(before);
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true });

    markAuthRequired(authGeneration());
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false });
  });
});
