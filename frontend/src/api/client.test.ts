// @vitest-environment node
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { RATE_LIMIT_MESSAGE, apiFetch, request, type ApiResult } from "./client";
import { ApiError } from "./errors";
import { createHost, deleteHost, getHost, listHosts, testWebhook, updateHostCustomName } from "./generated";
import { describeTestFailure } from "./hooks/use-webhooks";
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

  it("words the rate limit's answer for the user and keeps the rest", async () => {
    const refused = { error: "Rate limit exceeded", message: "Maximum 100 requests per 1m0s", retry_after: 12 };
    mockFetch.mockResolvedValue(new Response(JSON.stringify(refused), { status: 429, headers: { "Retry-After": "12" } }));
    const res = await apiFetch("/api/v1/tags");
    expect(res.status).toBe(429);
    expect(res.headers.get("Retry-After")).toBe("12");
    expect(await res.json()).toEqual({ ...refused, message: RATE_LIMIT_MESSAGE });

    mockFetch.mockResolvedValue(new Response(JSON.stringify(refused), { status: 429 }));
    const { error, response } = await updateHostCustomName("h1", { custom_name: "Lab" });
    expect(new ApiError(response.status, error).message).toBe(RATE_LIMIT_MESSAGE);
  });

  it.each(['{"message":"too many live previews"}', "<html>", "null"])(
    "leaves another 429 as it is (%s)", async (body) => {
      mockFetch.mockResolvedValue(new Response(body, { status: 429 }));
      expect(await (await apiFetch("/api/v1/tags")).text()).toBe(body);
    },
  );

  it("leaves auth state alone on other errors", async () => {
    mockFetch.mockResolvedValue(new Response("{}", { status: 500 }));
    await apiFetch("/api/v1/tags");
    expect(getAuthState().authRequired).toBe(false);
  });
});

describe("request", () => {
  beforeEach(() => {
    resetAuthForTests();
    mockFetch.mockReset().mockImplementation(async () => new Response("{}"));
    vi.stubGlobal("fetch", mockFetch);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const sent = () => {
    const [url, init] = mockFetch.mock.lastCall as [string, RequestInit];
    return { url, ...init, headers: Object.fromEntries(new Headers(init.headers)) };
  };
  const get = (params?: object) => request({ url: "/things", method: "GET", params });

  describe("sends", () => {
    it.each<[object | undefined, string]>([
      [undefined, ""],
      [{}, ""],
      [{ a: undefined, b: null, c: [] }, ""],
      [{ empty: "", zero: 0, no: false }, "?empty=&zero=0&no=false"],
      [{ levels: ["warn", "error"], page: 2 }, "?levels=warn&levels=error&page=2"],
      [{ q: "a b+c&d=e/ü%,#" }, "?q=a%20b%2Bc%26d%3De%2F%C3%BC%25%2C%23"],
    ])("the query %j as %j", async (params, query) => {
      await get(params);
      expect(sent().url).toBe(`/api/v1/things${query}`);
    });

    it("path parameters encoded", async () => {
      await getHost("a/b c:d");
      expect(sent().url).toBe("/api/v1/hosts/a%2Fb%20c%3Ad");
    });

    it("a body as JSON", async () => {
      await updateHostCustomName("h1", { custom_name: null });
      expect(sent()).toMatchObject({
        url: "/api/v1/hosts/h1/custom-name",
        method: "PATCH",
        headers: { "content-type": "application/json" },
        body: '{"custom_name":null}',
      });
    });

    it("no Content-Type without a body", async () => {
      await request({
        url: "/refresh", method: "POST", headers: { "Content-Type": "application/json" },
      });
      expect(sent()).toMatchObject({ method: "POST", headers: {} });
      expect(sent().headers).toEqual({});
      expect(sent().body).toBeUndefined();
    });

    it("the caller's cache mode, headers and signal", async () => {
      const { signal } = new AbortController();
      await listHosts({}, { cache: "no-store", headers: { "If-None-Match": '"tag"' }, signal });
      expect(sent()).toMatchObject({
        method: "GET", cache: "no-store", headers: { "if-none-match": '"tag"' }, signal,
      });
    });
  });

  describe("answers with", () => {
    const answer = (body: string | null, init?: ResponseInit) =>
      mockFetch.mockResolvedValue(new Response(body, init));

    it("data and the response", async () => {
      answer('{"id":"h1"}', { headers: { ETag: '"tag"' } });
      const { data, error, response } = await getHost("h1");
      expect(data).toEqual({ id: "h1" });
      expect(error).toBeUndefined();
      expect(response.headers.get("ETag")).toBe('"tag"');
    });

    it.each([[204, null], [200, ""], [202, ""]])("no data for a %i without a body", async (status, body) => {
      answer(body, { status });
      const { data, error, response } = await deleteHost("h1");
      expect(data).toBeUndefined();
      expect(error).toBeUndefined();
      expect(response.status).toBe(status);
    });

    it("the server's error", async () => {
      answer('{"message":"taken"}', { status: 409 });
      const { data, error, response } = await createHost({ ip_address: "192.0.2.1" });
      expect(data).toBeUndefined();
      expect(error).toEqual({ message: "taken" });
      expect(new ApiError(response.status, error).message).toBe("taken");
    });

    it("the text of an error that isn't JSON", async () => {
      answer("<html>Bad gateway</html>", { status: 502 });
      const { error, response } = await listHosts();
      expect(error).toBe("<html>Bad gateway</html>");
      expect(new ApiError(response.status, error).message).toBe("Request failed with status 502");
    });

    it.each([[502, null], [503, ""], [500, "null"], [404, '""']])(
      "an error for a %i with the body %j", async (status, body) => {
        answer(body, { status });
        const { data, error, response } = await deleteHost("h1");
        expect(data).toBeUndefined();
        expect(error).toBeTruthy();
        expect(new ApiError(response.status, error).message).toBe(`Request failed with status ${status}`);
      },
    );

    it("no delivery error for a webhook test that a proxy refused", async () => {
      answer(null, { status: 502 });
      const { error, response } = await testWebhook("ep-1");
      expect(describeTestFailure(new ApiError(response.status, error))).toBe(
        "Test failed: Request failed with status 502",
      );
    });

    it("neither for a 304", async () => {
      answer(null, { status: 304 });
      const { data, error, response } = await listHosts();
      expect(data).toBeUndefined();
      expect(error).toBeFalsy();
      expect(response.status).toBe(304);
    });
  });

  it("rejects when a successful answer isn't JSON", async () => {
    mockFetch.mockResolvedValue(new Response("<html>"));
    await expect(get()).rejects.toThrow(SyntaxError);
  });

  it.each([new TypeError("Failed to fetch"), new DOMException("aborted", "AbortError")])(
    "rejects with the error of a request without an answer: %s", async (failure) => {
      mockFetch.mockRejectedValue(failure);
      await expect(get()).rejects.toBe(failure);
    },
  );

  it("opens the sign-in prompt on 401", async () => {
    mockFetch.mockResolvedValue(new Response('{"error":"sign in"}', { status: 401 }));
    const { error } = await get();
    expect(error).toEqual({ error: "sign in" });
    expect(getAuthState().authRequired).toBe(true);
  });

  it("ignores a 401 for a request sent before sign-in completed", async () => {
    let resolve!: (r: Response) => void;
    mockFetch.mockReturnValue(new Promise<Response>((r) => (resolve = r)));
    const pending = get();
    markSignedIn();
    resolve(new Response("{}", { status: 401 }));
    await pending;
    expect(getAuthState()).toEqual({ authRequired: false, signedIn: true, sessionKnown: true });
  });
});

// Never called: the type check fails when one of these lines compiles.
export async function mistakes() {
  // @ts-expect-error an unknown query parameter
  await listHosts({ pages: 1 });
  // @ts-expect-error a value outside the enum
  await listHosts({ status: "asleep" });
  // @ts-expect-error a missing path parameter
  await getHost();
  // @ts-expect-error an unknown body field
  await updateHostCustomName("h1", { name: "x" });
  // @ts-expect-error a missing body
  await createHost();
  // @ts-expect-error a method set by the caller
  await getHost("h1", { method: "POST" });
  const { data } = await getHost("h1");
  // @ts-expect-error data before the error check
  void data.id;
  const answer: ApiResult<{ id: string }> = await request({ url: "/", method: "GET" });
  if (answer.error) return;
  // @ts-expect-error an unknown field
  void answer.data.identifier;
}
