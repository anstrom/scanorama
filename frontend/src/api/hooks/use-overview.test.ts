import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));

import { api } from "../client";
import {
  useAddressMap,
  useFailedDiscoveries,
  useFailedScans,
  useHostChanges,
} from "./use-overview";

const mockGet = vi.mocked(api.GET);
type Result = Awaited<ReturnType<typeof mockGet>>;
const ok = (data: unknown) => ({ data, error: undefined, response: new Response() }) as Result;
const fail = (message = "error") =>
  ({ data: undefined, error: { message }, response: new Response(null, { status: 500 }) }) as Result;

beforeEach(() => vi.clearAllMocks());

describe.each([
  ["useAddressMap", useAddressMap, "/networks/address-map", { networks: [], hosts_outside: 2 }],
  ["useHostChanges", useHostChanges, "/hosts/changes", { changes: [], new_count: 3 }],
] as const)("%s", (_name, hook, path, body) => {
  it("is loading before the request resolves", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => hook());
    expect(result.current.isLoading).toBe(true);
    expect(result.current.data).toBeUndefined();
  });

  it("returns the response", async () => {
    mockGet.mockResolvedValue(ok(body));
    const { result } = renderHookWithQuery(() => hook());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith(path);
    expect(result.current.data).toEqual(body);
  });

  it("reports an error", async () => {
    mockGet.mockResolvedValue(fail("boom"));
    const { result } = renderHookWithQuery(() => hook());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error?.message).toContain("boom");
  });
});

describe.each([
  ["useFailedScans", useFailedScans, "/scans"],
  ["useFailedDiscoveries", useFailedDiscoveries, "/discovery"],
] as const)("%s", (_name, hook, path) => {
  it("is loading before the request resolves", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => hook());
    expect(result.current.isLoading).toBe(true);
  });

  it("asks for the unresolved failures", async () => {
    mockGet.mockResolvedValue(ok({ data: [{ id: "f" }] }));
    const { result } = renderHookWithQuery(() => hook());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([{ id: "f" }]);
    expect(mockGet).toHaveBeenCalledWith(path, {
      params: { query: { unresolved: true, page: 1, page_size: 100 } },
    });
  });

  it("reports an error", async () => {
    mockGet.mockResolvedValue(fail("boom"));
    const { result } = renderHookWithQuery(() => hook());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error?.message).toContain("boom");
  });
});
