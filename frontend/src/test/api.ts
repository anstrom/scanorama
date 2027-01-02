import { vi } from "vitest";
import type { RequestOptions, request as realRequest } from "../api/client";

// Stands in for src/api/client.ts, below the generated functions:
//
//   vi.mock("../client", () => import("../../test/api"));
//   import { api } from "../../test/api";
//
//   api.GET.mockReturnValue(...);
//   expect(api.GET).toHaveBeenCalledWith("/hosts/h1", { cache: "no-store" });

// Tests answer with only the parts they need, so the stubs are loosely typed.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const stub = () => vi.fn<(path: string, init?: any) => Promise<any>>();

/** One stub per method, called with the filled-in path and what else the request has. */
export const api = { GET: stub(), POST: stub(), PUT: stub(), PATCH: stub(), DELETE: stub() };

export const request = (
  { url, method, params, data }: Parameters<typeof realRequest>[0],
  options?: RequestOptions,
) => {
  const init = { ...(params && { params }), ...(data !== undefined && { body: data }), ...options };
  const send = api[method as keyof typeof api];
  return Object.keys(init).length > 0 ? send(url, init) : send(url);
};

export const apiFetch = vi.fn<typeof fetch>();

export const API_BASE_URL = "/api/v1";

export const RATE_LIMIT_MESSAGE = "The server has received too many requests. Try again shortly.";
