// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// Runs the same request through openapi-fetch and through request().
const BASE = vi.hoisted(() => {
  const base = "http://localhost/api/v1/";
  vi.stubEnv("VITE_API_BASE_URL", base);
  return base;
});
import createClient from "openapi-fetch";
import { authMiddleware, request, type RequestOptions } from "./client";
import { getAuthState, markSignedIn, resetAuthForTests } from "../lib/auth";
import * as generated from "./generated";

type Init = RequestOptions & { params?: { path?: object; query?: object }; body?: unknown };

const send = vi.fn<(r: Request) => Promise<Response>>();
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const old: any = createClient({ baseUrl: BASE, fetch: (r) => send(r) });
old.use(authMiddleware);

beforeEach(() => {
  resetAuthForTests();
  send.mockReset();
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => send(new Request(url, init)));
});
afterEach(() => vi.unstubAllGlobals());

async function seen(call: Promise<unknown>) {
  await call;
  const r = send.mock.lastCall![0];
  return {
    url: r.url, method: r.method, headers: [...r.headers], body: await r.text(),
    cache: r.cache, credentials: r.credentials, redirect: r.redirect, mode: r.mode,
  };
}

describe("requests", () => {
  beforeEach(() => void send.mockImplementation(async () => new Response("{}")));

  it.each<[string, string, Init | undefined]>([
    ["GET", "/hosts", undefined],
    ["GET", "/hosts", { params: { query: {} } }],
    ["GET", "/hosts", { params: { query: { a: undefined, b: null, c: "", d: 0, e: false, f: [] } } }],
    ["GET", "/hosts", { params: { query: { levels: ["warn", "error"], one: ["x"] } } }],
    ["GET", "/hosts", { params: { query: { q: "a b+c&d=e/ü%,*'()!~\"#?" } } }],
    ["GET", "/hosts", { cache: "no-store", headers: { "If-None-Match": '"tag"' } }],
    ["POST", "/hosts", undefined],
    ["POST", "/hosts", { body: {} }],
    ["POST", "/hosts", { body: { name: "ü", skip: undefined, none: null } }],
    ["PATCH", "/hosts", { body: { custom_name: null }, headers: { "If-Match": "1" } }],
    ["DELETE", "/hosts", { body: { ids: ["1"] } }],
  ])("%s %s %j", async (method, path, init) => {
    const { params, body, ...options } = init ?? {};
    const before = await seen(old[method](path, init));
    const after = await seen(request({ url: path, method, params: params?.query, data: body }, options));
    expect(after).toEqual(before);
  });

  it.each(["a/b c", "00:00:5e:00:53:01", "ü?#%", "$&", ".."])("path parameter %s", async (value) => {
    const before = await seen(old.GET("/hosts/{hostId}", { params: { path: { hostId: value } } }));
    expect(await seen(generated.getHost(value))).toEqual(before);
  });
});

describe("answers", () => {
  async function outcome(call: Promise<{ data?: unknown; error?: unknown; response: Response }>) {
    try {
      const { data, error, response } = await call;
      // Without a body the error is "" or undefined, depending on the client and
      // on Content-Length. Both are falsy, which is all that callers see.
      return { data, error: error === "" ? undefined : error, status: response.status, etag: response.headers.get("ETag") };
    } catch (error) {
      return { thrown: (error as Error).name };
    }
  }
  const answers: [string, () => Promise<Response>][] = [
    ["JSON", async () => new Response('{"a":1}', { headers: { ETag: '"x"' } })],
    ["JSON with a length", async () => new Response("[]", { headers: { "Content-Length": "2" } })],
    ["JSON null", async () => new Response("null")],
    ["204", async () => new Response(null, { status: 204 })],
    ["200 without a body", async () => new Response("")],
    ["200 with length 0", async () => new Response("", { headers: { "Content-Length": "0" } })],
    ["200 that isn't JSON", async () => new Response("<html>")],
    ["304", async () => new Response(null, { status: 304 })],
    ["400 with JSON", async () => new Response('{"message":"no"}', { status: 400 })],
    ["401", async () => new Response('{"error":"sign in"}', { status: 401 })],
    ["500 with JSON null", async () => new Response("null", { status: 500 })],
    ["500 without a body", async () => new Response("", { status: 500 })],
    ["500 with length 0", async () => new Response("", { status: 500, headers: { "Content-Length": "0" } })],
    ["502 with HTML", async () => new Response("<html>", { status: 502 })],
    ["a network error", async () => { throw new TypeError("Failed to fetch"); }],
    ["an abort", async () => { throw new DOMException("aborted", "AbortError"); }],
  ];
  it.each(answers)("%s", async (_name, answer) => {
    send.mockImplementation(answer);
    const before = await outcome(old.GET("/hosts"));
    const authBefore = getAuthState();
    resetAuthForTests();
    expect(await outcome(request({ url: "/hosts", method: "GET" }))).toEqual(before);
    expect(getAuthState()).toEqual(authBefore);
  });

  it("ignores a 401 from before a sign-in, as before", async () => {
    for (const call of [() => old.GET("/hosts"), () => request({ url: "/hosts", method: "GET" })]) {
      resetAuthForTests();
      let answer!: (r: Response) => void;
      send.mockReturnValue(new Promise((resolve) => (answer = resolve)));
      const pending = call();
      markSignedIn();
      answer(new Response("{}", { status: 401 }));
      await pending;
      expect(getAuthState().authRequired).toBe(false);
    }
  });

  it("passes an abort on, also one from before the request", async () => {
    send.mockImplementation((r) => new Promise((_resolve, reject) => {
      if (r.signal.aborted) reject(r.signal.reason);
      r.signal.addEventListener("abort", () => reject(r.signal.reason));
    }));
    for (const early of [true, false]) {
      for (const call of [
        (signal: AbortSignal) => old.GET("/hosts", { signal }),
        (signal: AbortSignal) => request({ url: "/hosts", method: "GET" }, { signal }),
      ]) {
        const controller = new AbortController();
        if (early) controller.abort();
        const pending = outcome(call(controller.signal));
        controller.abort();
        expect(await pending).toEqual({ thrown: "AbortError" });
      }
    }
  });
});
