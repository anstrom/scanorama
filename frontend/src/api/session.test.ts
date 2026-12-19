import { describe, it, expect, beforeEach, vi } from "vitest";

vi.mock("./client", () => ({
  API_BASE_URL: "/api/v1",
  api: { GET: vi.fn(), POST: vi.fn(), DELETE: vi.fn() },
}));

import { api } from "./client";
import { checkSession, oidcLoginURL, signIn, signOut } from "./session";
import { getAuthState, markSignedIn, resetAuthForTests } from "../lib/auth";

const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);
const mockDelete = vi.mocked(api.DELETE);

const res = (data: unknown, status = 200) =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(null, { status: status === 204 ? 204 : status }),
  }) as never;

describe("checkSession", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
  });

  it("does nothing when auth is disabled", async () => {
    mockGet.mockReturnValue(res({ auth_enabled: false, authenticated: false }));
    await checkSession();
    expect(mockGet).toHaveBeenCalledWith("/auth/session");
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: false, sessionKnown: true });
  });

  it("opens the prompt when auth is on and there is no session", async () => {
    mockGet.mockReturnValue(res({ auth_enabled: true, authenticated: false }));
    await checkSession();
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("marks signed in when the session cookie is valid", async () => {
    mockGet.mockReturnValue(res({ auth_enabled: true, authenticated: true }));
    await checkSession();
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });

  it("stays quiet when the server is unreachable", async () => {
    mockGet.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(checkSession()).resolves.toBeUndefined();
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: false, sessionKnown: true });
  });

  it("does not reopen the prompt if sign-in finished while it was in flight", async () => {
    let resolve!: (v: unknown) => void;
    mockGet.mockReturnValue(new Promise((r) => (resolve = r)) as never);
    const pending = checkSession();
    markSignedIn();
    resolve({
      data: { auth_enabled: true, authenticated: false },
      response: new Response(),
    });
    await pending;
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });

  it("stays quiet when the check fails", async () => {
    mockGet.mockReturnValue(res(undefined, 500));
    await checkSession();
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: false, sessionKnown: true });
  });
});

describe("signIn", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
  });

  it("posts the key and remember flag and marks signed in", async () => {
    mockPost.mockReturnValue(res({ auth_enabled: true, authenticated: true }));
    await expect(signIn("sk_good", true)).resolves.toEqual({ ok: true });
    expect(mockPost).toHaveBeenCalledWith("/auth/session", {
      body: { api_key: "sk_good", remember: true },
    });
    expect(getAuthState().signedIn).toBe(true);
  });

  it.each([
    [401, "Invalid API key."],
    [503, "Sign-in needs the server's database."],
    [500, "Server error (500)."],
  ])("reports status %i", async (status, message) => {
    mockPost.mockReturnValue(res(undefined, status));
    await expect(signIn("sk_x", false)).resolves.toEqual({
      ok: false,
      message,
    });
    expect(getAuthState().signedIn).toBe(false);
  });

  it("reports network failures", async () => {
    mockPost.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(signIn("sk_x", false)).resolves.toEqual({
      ok: false,
      message: "Could not reach the server.",
    });
  });
});

describe("signOut", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSignedIn();
  });

  it("ends the server session and reopens the prompt", async () => {
    mockDelete.mockReturnValue(res(undefined, 204));
    await expect(signOut()).resolves.toEqual({ ok: true });
    expect(mockDelete).toHaveBeenCalledWith("/auth/session");
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("reports a server failure but is signed out locally (cookie cleared)", async () => {
    mockDelete.mockReturnValue(res(undefined, 500));
    const result = await signOut();
    expect(result).toMatchObject({ ok: false, signedOut: true });
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("stays signed in when the server is unreachable", async () => {
    mockDelete.mockRejectedValue(new TypeError("Failed to fetch"));
    const result = await signOut();
    expect(result).toMatchObject({ ok: false, signedOut: false });
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });
});

describe("OIDC session details", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
  });

  it("records the OIDC button label and the signed-in user", async () => {
    mockGet.mockReturnValue(
      res({
        auth_enabled: true,
        authenticated: true,
        oidc_enabled: true,
        oidc_button_label: "Microsoft",
        user: { display_name: "Ada", auth_method: "oidc", role: "operator" },
      }),
    );
    await checkSession();
    expect(getAuthState()).toEqual({
      authRequired: false,
      signedIn: true,
      oidcLabel: "Microsoft",
      sessionKnown: true,
      user: { display_name: "Ada", auth_method: "oidc", role: "operator" },
    });
  });

  it("keeps the OIDC label when the prompt opens", async () => {
    mockGet.mockReturnValue(
      res({
        auth_enabled: true,
        authenticated: false,
        oidc_enabled: true,
        oidc_button_label: "Contoso",
      }),
    );
    await checkSession();
    expect(getAuthState()).toEqual({
      authRequired: true,
      signedIn: false,
      oidcLabel: "Contoso",
      sessionKnown: true,
    });
  });

  it("has no OIDC label when the server does not offer it", async () => {
    mockGet.mockReturnValue(
      res({ auth_enabled: true, authenticated: false, oidc_enabled: false }),
    );
    await checkSession();
    expect(getAuthState().oidcLabel).toBeUndefined();
  });

  it("fetches the user after an API key sign-in", async () => {
    mockPost.mockReturnValue(res({ auth_enabled: true, authenticated: true }));
    mockGet.mockReturnValue(
      res({
        auth_enabled: true,
        authenticated: true,
        user: { display_name: "ci-key", auth_method: "api_key" },
      }),
    );
    await signIn("sk_x", false);
    await vi.waitFor(() =>
      expect(getAuthState().user).toEqual({
        display_name: "ci-key",
        auth_method: "api_key",
      }),
    );
  });

  it("builds the OIDC login URL", () => {
    expect(oidcLoginURL(true)).toBe("/api/v1/auth/oidc/login?remember=true");
    expect(oidcLoginURL(false)).toBe("/api/v1/auth/oidc/login?remember=false");
  });
});
