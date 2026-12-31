import createClient, { type Middleware } from "openapi-fetch";
import type { HandlersErrorResponse } from "./generated";
import type { paths } from "./types";
import { authGeneration, markAuthRequired } from "../lib/auth";

export const API_BASE_URL: string =
  import.meta.env.VITE_API_BASE_URL ?? "/api/v1";

const HTTP_UNAUTHORIZED = 401;

// Sign-in generation each in-flight typed-client request started in.
const startedIn = new Map<string, number>();

/**
 * Opens the sign-in prompt on 401. Authentication itself rides on the
 * HttpOnly session cookie, which the browser attaches on its own.
 */
export const authMiddleware: Middleware = {
  onRequest({ id }) {
    startedIn.set(id, authGeneration());
  },
  onResponse({ id, response }) {
    const gen = startedIn.get(id);
    startedIn.delete(id);
    if (response.status === HTTP_UNAUTHORIZED) markAuthRequired(gen);
    return response;
  },
  onError({ id }) {
    startedIn.delete(id);
  },
};

export const api = createClient<paths>({ baseUrl: API_BASE_URL });
api.use(authMiddleware);

/** fetch() for endpoints not covered by the typed client; same 401 handling. */
export async function apiFetch(
  input: string,
  init?: RequestInit,
): Promise<Response> {
  const gen = authGeneration();
  const res = init === undefined ? await fetch(input) : await fetch(input, init);
  if (res.status === HTTP_UNAUTHORIZED) markAuthRequired(gen);
  return res;
}

/** What the generated functions pass for an endpoint. */
interface RequestConfig {
  /** Path below the API base URL, with its parameters filled in. */
  url: string;
  method: string;
  params?: object;
  data?: unknown;
  /** Orval adds a Content-Type here; request() sets it only with a body. */
  headers?: HeadersInit;
}

/** What a caller may add to a request. */
export type RequestOptions = Pick<RequestInit, "cache" | "headers" | "signal">;

/** An HTTP answer. Only a request without an answer (network error, abort) rejects. */
export type ApiResult<T> =
  | { data: T; error?: undefined; response: Response }
  | { data?: undefined; error: HandlersErrorResponse; response: Response };

/** Leaves out undefined, null and empty lists; repeats the name for each list item. */
function queryString(params: object = {}): string {
  const pairs = Object.entries(params).flatMap(([name, value]) =>
    [value]
      .flat()
      .filter((item) => item !== undefined && item !== null)
      .map((item) => `${name}=${encodeURIComponent(item)}`),
  );
  return pairs.length > 0 ? `?${pairs.join("&")}` : "";
}

function parseError(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text; // e.g. a proxy's HTML error page
  }
}

/** Sends every request of the generated functions (the Orval mutator). */
export async function request<T>(
  { url, method, params, data }: RequestConfig,
  options: RequestOptions = {},
): Promise<ApiResult<T>> {
  const headers = new Headers(options.headers);
  if (data !== undefined) headers.set("Content-Type", "application/json");
  const response = await apiFetch(
    `${API_BASE_URL.replace(/\/$/, "")}${url}${queryString(params)}`,
    { ...options, method, headers, body: JSON.stringify(data) },
  );
  const text = await response.text();
  if (!response.ok) {
    return { error: parseError(text) as HandlersErrorResponse, response };
  }
  return { data: (text ? JSON.parse(text) : undefined) as T, response };
}
