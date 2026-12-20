import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useHostIdentityMatches } from "./use-host-identity-matches";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const mockGet = vi.mocked(api.GET);
const ok = (data: unknown) =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(),
  }) as ReturnType<typeof mockGet>;
const fail = (message: string) =>
  Promise.resolve({
    data: undefined,
    error: { message },
    response: new Response(null, { status: 404 }),
  }) as ReturnType<typeof mockGet>;

describe("useHostIdentityMatches", () => {
  beforeEach(() => vi.resetAllMocks());

  it("requests five addresses per page and keeps the comparison details", async () => {
    const match = {
      host_id: "peer",
      shared: [{ kind: "name", values: ["printer.local"] }],
      differences: [{ kind: "mac", values: ["aa"], other_values: ["bb"] }],
    };
    mockGet.mockReturnValue(ok({ data: [match], pagination: { total_pages: 3 } }));
    const { result } = renderHookWithQuery(() => useHostIdentityMatches("a", 2));

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/hosts/{hostId}/identity-matches", {
      params: { path: { hostId: "a" }, query: { page: 2, page_size: 5 } },
      signal: expect.any(AbortSignal),
    });
    expect(result.current.data?.data).toEqual([match]);
    expect(result.current.data?.pagination?.total_pages).toBe(3);
  });

  it("does not carry comparisons across pages or hosts", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ host_id: "c" }] }))
      .mockReturnValueOnce(ok({ data: [{ host_id: "d" }] }))
      .mockReturnValueOnce(ok({ data: [] }));
    let host = "a";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() =>
      useHostIdentityMatches(host, page),
    );
    await waitFor(() => expect(result.current.data?.data?.[0].host_id).toBe("c"));
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data?.[0].host_id).toBe("d"));
    host = "b";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
  });

  it("surfaces a missing host as an error", async () => {
    mockGet.mockReturnValue(fail("Host not found"));
    const { result } = renderHookWithQuery(() => useHostIdentityMatches("a", 1));
    await waitFor(() =>
      expect(result.current.error).toMatchObject({ status: 404, message: "Host not found" }),
    );
  });

  it("skips an empty host ID", () => {
    const { result } = renderHookWithQuery(() => useHostIdentityMatches("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });
});
