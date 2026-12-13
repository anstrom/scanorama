import createClient, { type Middleware } from "openapi-fetch";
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
