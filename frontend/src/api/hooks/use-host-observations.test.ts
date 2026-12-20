import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useHostObservations } from "./use-host-observations";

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
    response: new Response(null, { status: 500 }),
  }) as ReturnType<typeof mockGet>;

describe("useHostObservations", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads the requested page and keeps the host-wide summaries", async () => {
    const observation = {
      observer_name: "Branch",
      observation_kind: "discovery",
    };
    mockGet.mockReturnValue(
      ok({
        first_discovered_by: observation,
        last_observed_by: { observer_name: "HQ" },
        last_enriched_by: { observer_name: "Lab", observed_mac: "AA:BB" },
        data: [observation],
        pagination: { page: 2, total_pages: 2 },
      }),
    );

    const { result } = renderHookWithQuery(() =>
      useHostObservations("host-1", 2),
    );
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/hosts/{hostId}/observations", {
      params: { path: { hostId: "host-1" }, query: { page: 2, page_size: 5 } },
    });
    expect(result.current.data?.data).toEqual([observation]);
    expect(result.current.data?.first_discovered_by).toEqual(observation);
    expect(result.current.data?.last_observed_by?.observer_name).toBe("HQ");
    expect(result.current.data?.last_enriched_by).toEqual({
      observer_name: "Lab",
      observed_mac: "AA:BB",
    });
  });

  it("isolates cached results by host and page", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ observer_name: "Lab" }] }))
      .mockReturnValueOnce(ok({ data: [{ observer_name: "Office" }] }))
      .mockReturnValueOnce(ok({ data: [] }));
    let hostId = "a";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() =>
      useHostObservations(hostId, page),
    );
    await waitFor(() =>
      expect(result.current.data?.data?.[0].observer_name).toBe("Lab"),
    );
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() =>
      expect(result.current.data?.data?.[0].observer_name).toBe("Office"),
    );
    hostId = "b";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
  });

  it("surfaces API errors", async () => {
    mockGet.mockReturnValue(fail("Observation history unavailable"));
    const { result } = renderHookWithQuery(() =>
      useHostObservations("host-1", 1),
    );
    await waitFor(() =>
      expect(result.current.error).toMatchObject({
        status: 500,
        message: "Observation history unavailable",
      }),
    );
  });

  it("skips an empty host ID", () => {
    const { result } = renderHookWithQuery(() => useHostObservations("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });
});
