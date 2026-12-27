import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useHostCoverage, useHostCoverageDetails } from "./use-host-coverage";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const mockGet = vi.mocked(api.GET);
type Result = Awaited<ReturnType<typeof mockGet>>;

beforeEach(() => mockGet.mockReset());

describe("useHostCoverage", () => {
  it("loads the counts for the list's filters", async () => {
    const data = { total: 120, missing: { name: 24, os: 9, device_type: 30, mac: 0 } };
    mockGet.mockResolvedValue({ data, error: undefined, response: new Response() } as Result);
    const { result } = renderHookWithQuery(() => useHostCoverage({ status: "up" }));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(data);
    expect(mockGet).toHaveBeenCalledWith("/hosts/coverage", { params: { query: { status: "up" } } });
  });

  it("reports an error", async () => {
    mockGet.mockResolvedValue({
      data: undefined, error: { message: "boom" }, response: new Response(null, { status: 500 }),
    } as Result);
    const { result } = renderHookWithQuery(() => useHostCoverage({}));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });

  it("waits until it is enabled", () => {
    renderHookWithQuery(() => useHostCoverage({}, false));
    expect(mockGet).not.toHaveBeenCalled();
  });
});

describe("useHostCoverageDetails", () => {
  it("loads the details of the listed hosts", async () => {
    const data = { hosts: [{ host_id: "a", open_ports: 3 }] };
    mockGet.mockResolvedValue({ data, error: undefined, response: new Response() } as Result);
    const { result } = renderHookWithQuery(() => useHostCoverageDetails(["a", "b"]));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(data);
    expect(mockGet).toHaveBeenCalledWith("/hosts/coverage/details", { params: { query: { ids: "a,b" } } });
  });

  it("reports an error", async () => {
    mockGet.mockResolvedValue({
      data: undefined, error: { message: "boom" }, response: new Response(null, { status: 500 }),
    } as Result);
    const { result } = renderHookWithQuery(() => useHostCoverageDetails(["a"]));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });

  it("asks nothing for no hosts", () => {
    renderHookWithQuery(() => useHostCoverageDetails([]));
    expect(mockGet).not.toHaveBeenCalled();
  });
});
