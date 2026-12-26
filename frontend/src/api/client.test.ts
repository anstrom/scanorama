// @vitest-environment node
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { apiFetch, authMiddleware } from "./client";
import { getAuthState, markSignedIn, resetAuthForTests } from "../lib/auth";

const mockFetch = vi.fn();

describe("apiFetch", () => {
  beforeEach(() => {
    resetAuthForTests();
    mockFetch.mockReset();
    vi.stubGlobal("fetch", mockFetch);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("passes arguments through unchanged", async () => {
    mockFetch.mockResolvedValue(new Response("{}", { status: 200 }));
    await apiFetch("/api/v1/tags");
    expect(mockFetch).toHaveBeenCalledWith("/api/v1/tags");

    const init = { method: "POST", body: "{}" };
    await apiFetch("/api/v1/tags", init);
    expect(mockFetch).toHaveBeenLastCalledWith("/api/v1/tags", init);
  });

  it("opens the sign-in prompt on 401", async () => {
    mockFetch.mockResolvedValue(new Response("{}", { status: 401 }));
    const res = await apiFetch("/api/v1/tags");
    expect(res.status).toBe(401);
    expect(getAuthState().authRequired).toBe(true);
  });

  it("ignores a 401 for a request sent before sign-in completed", async () => {
    let resolve!: (r: Response) => void;
    mockFetch.mockReturnValue(new Promise<Response>((r) => (resolve = r)));
    const pending = apiFetch("/api/v1/hosts");
    markSignedIn();
    resolve(new Response("{}", { status: 401 }));
    await pending;
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });

  it("leaves auth state alone on other errors", async () => {
    mockFetch.mockResolvedValue(new Response("{}", { status: 500 }));
    await apiFetch("/api/v1/tags");
    expect(getAuthState().authRequired).toBe(false);
  });
});

describe("authMiddleware", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  type ResParams = Parameters<NonNullable<typeof authMiddleware.onResponse>>[0];

  type ReqParams = Parameters<NonNullable<typeof authMiddleware.onRequest>>[0];

  it("opens the sign-in prompt on a 401 response", async () => {
    await authMiddleware.onRequest!({ id: "r1" } as ReqParams);
    await authMiddleware.onResponse!({
      id: "r1",
      response: new Response("{}", { status: 401 }),
    } as ResParams);
    expect(getAuthState().authRequired).toBe(true);
  });

  it("ignores a 401 for a request started before sign-in", async () => {
    await authMiddleware.onRequest!({ id: "r2" } as ReqParams);
    markSignedIn();
    await authMiddleware.onResponse!({
      id: "r2",
      response: new Response("{}", { status: 401 }),
    } as ResParams);
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });

  it("ignores successful responses", async () => {
    await authMiddleware.onResponse!({
      response: new Response("{}", { status: 200 }),
    } as ResParams);
    expect(getAuthState().authRequired).toBe(false);
  });
});
