import { waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useSlowTargets } from "./use-slow-targets";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const get = vi.mocked(api.GET);
const ok = (data: unknown) =>
  ({ data, response: new Response() }) as Awaited<ReturnType<typeof get>>;
const fail = () =>
  ({ error: { message: "failed" }, response: new Response(null, { status: 500 }) }) as Awaited<ReturnType<typeof get>>;

describe("useSlowTargets", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads only the requested scope and keeps the full count", async () => {
    const hosts = [{ ip_address: "192.0.2.10", scan_duration_ms: 14000, scan_port_count: 100 }];
    get.mockResolvedValue(ok({ data: hosts, pagination: { total_items: 7 } }));
    const { result } = renderHookWithQuery(() => useSlowTargets(["192.0.2.0/24", "::1"], true));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual({ hosts, total: 7 }));
    expect(get).toHaveBeenCalledWith("/hosts", expect.objectContaining({
      params: { query: { slow_targets: "192.0.2.0/24,::1", status: "up",
        sort_by: "scan_ms_per_port", sort_order: "desc", page_size: 5 } },
    }));
  });

  it("does not query all hosts for empty input", () => {
    const { result } = renderHookWithQuery(() => useSlowTargets([]));
    expect(result.current.isLoading).toBe(false);
    expect(get).not.toHaveBeenCalled();
  });

  it("distinguishes failed lookups from no matches", async () => {
    get.mockResolvedValue(fail());
    const { result } = renderHookWithQuery(() => useSlowTargets(["::1"]));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });
});

it("checks the stored scan without re-sending its target list", async () => {
  get.mockReset().mockResolvedValue(ok({ data: [] }));
  const { result } = renderHookWithQuery(() => useSlowTargets([], false, "scan-id"));
  await waitFor(() => expect(result.current.data?.total).toBe(0));
  expect(get).toHaveBeenCalledWith("/hosts", expect.objectContaining({
    params: { query: expect.objectContaining({ slow_scan_id: "scan-id" }) },
  }));
});
