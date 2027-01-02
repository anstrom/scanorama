// @vitest-environment node
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";

vi.mock("./client", () => import("../test/api"));

import { api } from "../test/api";
import {
  SESSION_CHECK_TIMEOUT_MS,
  checkSession,
  oidcLoginURL,
  signIn,
  signOut,
} from "./session";
import { RATE_LIMIT_RETRY_MS } from "./query-client";
import { getAuthState, markAuthRequired, markSignedIn, resetAuthForTests } from "../lib/auth";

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
    expect(mockGet).toHaveBeenCalledWith("/auth/session", {
      signal: expect.any(AbortSignal),
    });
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

  it("records a failed check, not a released session, when the server is unreachable", async () => {
    mockGet.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(checkSession()).resolves.toBeUndefined();
    expect(getAuthState()).toEqual({
      authRequired: false,
      signedIn: false,
      sessionCheckFailed: true,
    });
    expect(getAuthState().sessionKnown).toBeFalsy();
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

  it("does not undo a sign-out when an older check is answered late", async () => {
    const signedInAnswer = {
      data: { auth_enabled: true, authenticated: true, user: { display_name: "ada" } },
      response: new Response(),
    };
    mockGet.mockReturnValueOnce(res(undefined, 503));
    await checkSession();
    expect(getAuthState().sessionCheckFailed).toBe(true);

    let answerOlder!: (v: unknown) => void;
    mockGet.mockReturnValueOnce(new Promise((r) => (answerOlder = r)) as never);
    const older = checkSession();
    mockGet.mockResolvedValueOnce(signedInAnswer as never);
    await checkSession();
    expect(getAuthState().signedIn).toBe(true);

    mockDelete.mockReturnValue(res(undefined, 204));
    await signOut();
    answerOlder(signedInAnswer);
    await older;
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("does not replace the user of a later sign-in with an older answer", async () => {
    let answer!: (v: unknown) => void;
    mockGet.mockReturnValue(new Promise((r) => (answer = r)) as never);
    const older = checkSession();
    markSignedIn({ display_name: "grace" });
    answer({
      data: { auth_enabled: true, authenticated: true, user: { display_name: "ada" } },
      response: new Response(),
    });
    await older;
    expect(getAuthState().user).toEqual({ display_name: "grace" });
  });

  it.each([500, 503])("records a failed check, not a sign-out, on status %i", async (status) => {
    mockGet.mockReturnValue(res(undefined, status));
    await checkSession();
    expect(getAuthState().sessionCheckFailed).toBe(true);
    expect(getAuthState().sessionKnown).toBeFalsy();
    expect(getAuthState().authRequired).toBe(false);
  });

  describe("when the check is rate limited", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("keeps trying instead of recording a failed check", async () => {
      mockGet.mockReturnValueOnce(res(undefined, 429)).mockReturnValueOnce(res(undefined, 429));
      mockGet.mockReturnValueOnce(res({ auth_enabled: false, authenticated: false }));
      const pending = checkSession();

      await vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS);
      expect(mockGet).toHaveBeenCalledTimes(2);
      expect(getAuthState()).toEqual({ authRequired: false, signedIn: false, sessionCheckWaiting: true });

      await vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS);
      await pending;
      expect(getAuthState()).toMatchObject({ sessionKnown: true, sessionCheckWaiting: undefined });
    });

    it("records a failed check when a later try cannot reach the server", async () => {
      mockGet.mockReturnValueOnce(res(undefined, 429)).mockRejectedValueOnce(new TypeError("Failed to fetch"));
      const pending = checkSession();
      await vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS);
      await pending;
      expect(getAuthState()).toMatchObject({ sessionCheckFailed: true, sessionCheckWaiting: undefined });
    });

    it("stops once the user has signed in", async () => {
      mockGet.mockReturnValue(res(undefined, 429));
      const pending = checkSession();
      await vi.advanceTimersByTimeAsync(0);
      markSignedIn();
      await vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS);
      await pending;
      expect(mockGet).toHaveBeenCalledTimes(1);
      expect(getAuthState().signedIn).toBe(true);
    });
  });

  it("opens the prompt when the session check itself gets 401", async () => {
    mockGet.mockReturnValue(res(undefined, 401));
    await checkSession();
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("clears a failed check once a retry gets an answer", async () => {
    mockGet.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await checkSession();
    expect(getAuthState().sessionCheckFailed).toBe(true);

    mockGet.mockReturnValue(res({ auth_enabled: false, authenticated: false }));
    await checkSession();
    expect(getAuthState().sessionCheckFailed).toBeFalsy();
    expect(getAuthState().sessionKnown).toBe(true);
  });

  describe("when the server never answers", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("aborts the request and records a failed check after the timeout", async () => {
      let signal: AbortSignal | undefined;
      mockGet.mockImplementation(((_path: string, init?: { signal?: AbortSignal }) => {
        signal = init?.signal;
        return new Promise((_resolve, reject) => {
          signal?.addEventListener("abort", () =>
            reject(new DOMException("aborted", "AbortError")),
          );
        });
      }) as never);

      const pending = checkSession();
      await vi.advanceTimersByTimeAsync(SESSION_CHECK_TIMEOUT_MS - 1);
      expect(signal?.aborted).toBe(false);
      expect(getAuthState().sessionCheckFailed).toBeFalsy();

      await vi.advanceTimersByTimeAsync(1);
      await pending;
      expect(signal?.aborted).toBe(true);
      expect(getAuthState().sessionCheckFailed).toBe(true);
      expect(getAuthState().sessionKnown).toBeFalsy();
    });

    it("honors a custom timeout", async () => {
      mockGet.mockImplementation(((_path: string, init?: { signal?: AbortSignal }) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => reject(new Error("aborted")));
        })) as never);
      const pending = checkSession(50);
      await vi.advanceTimersByTimeAsync(50);
      await pending;
      expect(getAuthState().sessionCheckFailed).toBe(true);
    });
  });
});

describe("security fix: apply session responses only to the current sign-in", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    resetAuthForTests();
    mockPost.mockReturnValue(res(undefined, 204));
    mockDelete.mockReturnValue(res(undefined, 204));
  });

  function deferResponse(method: typeof mockGet | typeof mockPost | typeof mockDelete) {
    let resolve!: (value: unknown) => void;
    const pending = new Promise((r) => (resolve = r));
    method.mockReturnValueOnce(pending as never);
    return async (data?: unknown) => {
      resolve({ data, response: new Response() });
      await pending;
    };
  }

  const session = (name?: string) => ({
    auth_enabled: true,
    authenticated: true,
    user: name ? { display_name: name, auth_method: "api_key" } : undefined,
  });

  it("leaves the sign-in prompt and user unchanged after sign-out", async () => {
    const answer = deferResponse(mockGet);
    await signIn("test-key-a", false);
    await signOut();
    const signedOut = getAuthState();
    expect(signedOut).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
    await answer(session("test-a"));
    expect(getAuthState()).toBe(signedOut);
  });

  it.each(["first", "last"])("keeps the current user when the previous refresh finishes %s", async (order) => {
    const answerA = deferResponse(mockGet);
    const answerB = deferResponse(mockGet);
    await signIn("test-key-a", false);
    await signOut();
    await signIn("test-key-b", false);
    if (order === "first") {
      await answerA(session("test-a"));
      expect(getAuthState().user).toBeUndefined();
    }
    await answerB(session("test-b"));
    expect(getAuthState().user?.display_name).toBe("test-b");
    if (order === "last") await answerA(session("test-a"));
    expect(getAuthState()).toMatchObject({
      authRequired: false, signedIn: true, user: { display_name: "test-b" },
    });
  });

  it("keeps the current name when an earlier refresh has no user", async () => {
    const answer = deferResponse(mockGet);
    await signIn("test-key-a", false);
    await signOut();
    mockGet.mockReturnValueOnce(res(session("test-b")));
    await signIn("test-key-b", false);
    await answer(session());
    expect(getAuthState().user?.display_name).toBe("test-b");
  });

  it("clears the name as soon as sign-out starts", async () => {
    markSignedIn({ display_name: "test-a" });
    const finish = deferResponse(mockDelete);
    const pending = signOut();
    expect(getAuthState().user).toBeUndefined();
    await finish();
    await pending;
    expect(getAuthState().user).toBeUndefined();
  });

  it("keeps the name hidden when a refresh arrives during a successful sign-out", async () => {
    const answer = deferResponse(mockGet);
    await signIn("test-key-a", false);
    const finish = deferResponse(mockDelete);
    const pending = signOut();
    await answer(session("test-a"));
    expect(getAuthState().user).toBeUndefined();
    await finish();
    await pending;
    expect(getAuthState().authRequired).toBe(true);
    expect(getAuthState().user).toBeUndefined();
    expect(getAuthState().signingOut).toBeUndefined();
  });

  it("restores only the current key's name after two refreshes during a failed sign-out", async () => {
    const answerA = deferResponse(mockGet);
    const answerB = deferResponse(mockGet);
    await signIn("test-key-a", false);
    await signOut();
    await signIn("test-key-b", false);

    let fail!: (error: Error) => void;
    mockDelete.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)) as never);
    const pending = signOut();
    await answerB(session("test-b"));
    await answerA(session("test-a"));
    expect(getAuthState().user).toBeUndefined();
    fail(new TypeError("unreachable"));
    expect(await pending).toMatchObject({ ok: false, signedOut: false });
    expect(getAuthState().user?.display_name).toBe("test-b");
  });

  it("ignores a sign-in response after sign-out even with the prompt already open", async () => {
    markAuthRequired();
    const answer = deferResponse(mockPost);
    const pending = signIn("test-key-a", false);
    await signOut();
    await answer();
    expect(await pending).toBeUndefined();
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("keeps the current user when a previous sign-in succeeds late", async () => {
    const answer = deferResponse(mockPost);
    const pending = signIn("test-key-a", false);
    mockGet.mockReturnValueOnce(res(session("test-b")));
    await signIn("test-key-b", false);
    await answer();
    expect(await pending).toBeUndefined();
    expect(getAuthState().user?.display_name).toBe("test-b");
  });

  it("keeps a later sign-in when sign-out finishes", async () => {
    markSignedIn({ display_name: "test-a" });
    const finish = deferResponse(mockDelete);
    const pending = signOut();
    markSignedIn({ display_name: "test-b" });
    await finish();
    expect(await pending).toBeUndefined();
    expect(getAuthState()).toMatchObject({
      authRequired: false, signedIn: true, user: { display_name: "test-b" },
    });
  });

  it("ignores a network error from an earlier sign-out", async () => {
    markSignedIn({ display_name: "test-a" });
    let fail!: (reason: Error) => void;
    mockDelete.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)) as never);
    const pending = signOut();
    markSignedIn({ display_name: "test-b" });
    fail(new TypeError("Failed to fetch"));
    expect(await pending).toBeUndefined();
    expect(getAuthState().user?.display_name).toBe("test-b");
  });

  it("restores the signed-in user when sign-out cannot reach the server", async () => {
    markSignedIn({ display_name: "test-a", auth_method: "oidc", role: "readonly" });
    mockDelete.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await signOut();
    expect(getAuthState()).toMatchObject({
      authRequired: false, signedIn: true, user: { display_name: "test-a", role: "readonly" },
    });
  });

  it("ignores an earlier session check's OIDC label after sign-out", async () => {
    markSignedIn();
    const answer = deferResponse(mockGet);
    const pending = checkSession();
    await signOut();
    await answer({ ...session("test-a"), oidc_enabled: true, oidc_button_label: "Test SSO" });
    await pending;
    expect(getAuthState()).toEqual({ authRequired: true, signedIn: false, sessionKnown: true });
  });

  it("ignores an earlier OIDC session answer while DELETE is pending", async () => {
    markSignedIn({ display_name: "test-a", role: "readonly" });
    const answer = deferResponse(mockGet);
    const check = checkSession();
    const finish = deferResponse(mockDelete);
    const pending = signOut();
    await answer({ ...session("test-a"), oidc_enabled: true, oidc_button_label: "Test SSO" });
    await check;
    expect(getAuthState().user).toBeUndefined();
    expect(getAuthState().oidcLabel).toBeUndefined();
    await finish();
    await pending;
    expect(getAuthState().authRequired).toBe(true);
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
    [
      503,
      "The server cannot check sign-ins right now because its database is not available. Try again shortly.",
    ],
    [429, "The server has received too many requests. Try again shortly."],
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
