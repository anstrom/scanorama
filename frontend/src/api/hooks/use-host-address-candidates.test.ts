import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useHostAddressCandidates } from "./use-host-address-candidates";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const mockGet = vi.mocked(api.GET);
const ok = (data: unknown) =>
  Promise.resolve({ data, error: undefined, response: new Response() }) as ReturnType<typeof mockGet>;
const fail = (message: string) =>
  Promise.resolve({
    data: undefined,
    error: { message },
    response: new Response(null, { status: 404 }),
  }) as ReturnType<typeof mockGet>;

describe("useHostAddressCandidates", () => {
  beforeEach(() => vi.resetAllMocks());

  it("requests five candidates per page under the host's key and keeps both reports", async () => {
    const candidate = {
      id: "c1",
      ip_address: "192.0.2.5",
      incumbent_mac: "02:00:00:00:00:01",
      candidate_mac: "02:00:00:00:00:02",
      incumbent_changed: true,
      report_count: 2,
      first_report: { observation_kind: "scan", observer_name: "Scanorama server", observed_at: "2026-01-01T00:00:00Z" },
      latest_report: { observation_kind: "discovery", observer_name: "lab-agent", observed_at: "2026-02-01T00:00:00Z" },
    };
    mockGet.mockReturnValue(ok({ data: [candidate], pagination: { total_pages: 3 } }));
    const { result, queryClient } = renderHookWithQuery(() => useHostAddressCandidates("a", 2));

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/hosts/{hostId}/address-candidates", {
      params: { path: { hostId: "a" }, query: { page: 2, page_size: 5 } },
      signal: expect.any(AbortSignal),
    });
    expect(result.current.data?.data).toEqual([candidate]);
    expect(result.current.data?.pagination?.total_pages).toBe(3);
    expect(
      queryClient.getQueryData(["hosts", "a", "address-candidates", { page: 2, page_size: 5 }]),
    ).toBeDefined();
  });

  it("does not carry candidates across pages or hosts", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ id: "c" }] }))
      .mockReturnValueOnce(ok({ data: [{ id: "d" }] }))
      .mockReturnValueOnce(ok({ data: [] }));
    let host = "a";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() => useHostAddressCandidates(host, page));
    await waitFor(() => expect(result.current.data?.data?.[0].id).toBe("c"));
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data?.[0].id).toBe("d"));
    host = "b";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
  });

  it("surfaces a missing host as an error", async () => {
    mockGet.mockReturnValue(fail("Host not found"));
    const { result } = renderHookWithQuery(() => useHostAddressCandidates("a", 1));
    await waitFor(() =>
      expect(result.current.error).toMatchObject({ status: 404, message: "Host not found" }),
    );
  });

  it("skips an empty host ID", () => {
    const { result } = renderHookWithQuery(() => useHostAddressCandidates("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });
});
