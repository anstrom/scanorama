import type { HandlersErrorResponse } from "./generated";
import { authGeneration, markAuthRequired } from "../lib/auth";

export const API_BASE_URL: string =
  import.meta.env.VITE_API_BASE_URL ?? "/api/v1";

const HTTP_BAD_REQUEST = 400; // the lowest error status
const HTTP_UNAUTHORIZED = 401;
const HTTP_TOO_MANY_REQUESTS = 429;

/** What the user reads when the server's rate limit refuses a request. */
export const RATE_LIMIT_MESSAGE =
  "The server has received too many requests. Try again shortly.";

/**
 * Puts RATE_LIMIT_MESSAGE in an answer of the server's rate limit, which
 * otherwise quotes its settings. Only the limiter sends `retry_after`; other
 * 429 answers keep their own message.
 */
async function explainRateLimit(res: Response): Promise<Response> {
  const body: unknown = await res.clone().json().catch(() => null);
  if (typeof (body as { retry_after?: unknown } | null)?.retry_after !== "number") return res;
  const { status, statusText, headers } = res;
  return new Response(
    JSON.stringify({ ...(body as object), message: RATE_LIMIT_MESSAGE }),
    { status, statusText, headers },
  );
}

/**
 * fetch() that opens the sign-in prompt on 401 and words the rate limit's 429
 * for the user. Authentication itself rides on
 * the HttpOnly session cookie, which the browser attaches on its own. The
 * generated functions use it through request(); a few hooks call it directly.
 */
export async function apiFetch(
  input: string,
  init?: RequestInit,
): Promise<Response> {
  const gen = authGeneration();
  const res = init === undefined ? await fetch(input) : await fetch(input, init);
  if (res.status === HTTP_UNAUTHORIZED) markAuthRequired(gen);
  if (res.status === HTTP_TOO_MANY_REQUESTS) return explainRateLimit(res);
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

/**
 * An HTTP answer, whatever its status. A request rejects only when it gets no
 * answer (network error, abort) or a successful one that isn't JSON.
 */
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
    let error = parseError(text);
    // Callers check `if (error)`: a failure without a body must not pass as success.
    // It gets no message, because the server sent none; ApiError names the status.
    if (!error && response.status >= HTTP_BAD_REQUEST) error = {};
    return { error: error as HandlersErrorResponse, response };
  }
  return { data: (text ? JSON.parse(text) : undefined) as T, response };
}
