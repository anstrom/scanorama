import { waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import {
  useSessions,
  useRevokeSession,
  useRevokeUserSessions,
  type WebSession,
} from "./use-sessions";

vi.mock("../client", () => ({
  api: { GET: vi.fn(), DELETE: vi.fn() },
}));

import { api } from "../client";
import { ApiError } from "../errors";
const mockGet = vi.mocked(api.GET);
const mockDelete = vi.mocked(api.DELETE);

const ok = (data: unknown, status = 200) =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(null, { status }),
  }) as never;

const fail = (msg = "error", status = 500) =>
  Promise.resolve({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status }),
  }) as never;

const session: WebSession = {
  id: "s-1",
  auth_method: "oidc",
  display_name: "Ada Lovelace",
  preferred_username: "ada@example.com",
  oidc_subject: "sub-ada",
  role: "operator",
  created_at: "2026-12-18T10:00:00Z",
  expires_at: "2026-12-18T22:00:00Z",
};

beforeEach(() => {
  vi.clearAllMocks();
});

describe("useSessions", () => {
  it("is loading before the response arrives", () => {
    mockGet.mockReturnValue(new Promise(() => {}) as never);
    const { result } = renderHookWithQuery(() => useSessions());
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the sessions", async () => {
    mockGet.mockReturnValue(ok({ sessions: [session] }));
    const { result } = renderHookWithQuery(() => useSessions());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/auth/sessions");
    expect(result.current.data).toEqual([session]);
  });

  it("returns an empty list when the server omits sessions", async () => {
    mockGet.mockReturnValue(ok({}));
    const { result } = renderHookWithQuery(() => useSessions());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([]);
  });

  it("surfaces an error with its status", async () => {
    mockGet.mockReturnValue(fail("forbidden", 403));
    const { result } = renderHookWithQuery(() => useSessions());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error).toBeInstanceOf(ApiError);
    expect((result.current.error as ApiError).status).toBe(403);
  });
});

describe("useRevokeSession", () => {
  it("deletes the session and refetches the list", async () => {
    mockGet.mockReturnValue(ok({ sessions: [session] }));
    mockDelete.mockReturnValue(ok(undefined, 204));
    const { result } = renderHookWithQuery(() => ({
      list: useSessions(),
      revoke: useRevokeSession(),
    }));
    await waitFor(() => expect(result.current.list.isSuccess).toBe(true));

    await result.current.revoke.mutateAsync("s-1");
    expect(mockDelete).toHaveBeenCalledWith("/auth/sessions/{id}", {
      params: { path: { id: "s-1" } },
    });
    await waitFor(() => expect(mockGet).toHaveBeenCalledTimes(2));
  });

  it("rejects when the server fails", async () => {
    mockDelete.mockReturnValue(fail("not found", 404));
    const { result } = renderHookWithQuery(() => useRevokeSession());
    await expect(result.current.mutateAsync("s-x")).rejects.toThrow(
      "not found",
    );
  });
});

describe("useRevokeUserSessions", () => {
  it("deletes by subject and returns the count", async () => {
    mockDelete.mockReturnValue(ok({ revoked: 3 }));
    const { result } = renderHookWithQuery(() => useRevokeUserSessions());
    await expect(result.current.mutateAsync("sub-ada")).resolves.toBe(3);
    expect(mockDelete).toHaveBeenCalledWith("/auth/sessions", {
      params: { query: { subject: "sub-ada" } },
    });
  });

  it("rejects when the server fails", async () => {
    mockDelete.mockReturnValue(fail("boom"));
    const { result } = renderHookWithQuery(() => useRevokeUserSessions());
    await expect(result.current.mutateAsync("sub-ada")).rejects.toThrow("boom");
  });
});
