import { act, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import {
  useDNSZones,
  useDNSZone,
  useDNSZoneRecords,
  useCreateDNSZone,
  useUpdateDNSZone,
  useDeleteDNSZone,
  useSyncDNSZone,
} from "./use-dns-zones";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
    POST: vi.fn(),
    PUT: vi.fn(),
    DELETE: vi.fn(),
  },
}));

import { api } from "../client";
const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);
const mockPut = vi.mocked(api.PUT);
const mockDelete = vi.mocked(api.DELETE);

type Res = Awaited<ReturnType<typeof mockGet>>;
const ok = (data: unknown, status = 200) =>
  ({ data, error: undefined, response: new Response(null, { status }) }) as Res;
const fail = (message = "something went wrong", status = 500) =>
  ({
    data: undefined,
    error: { message },
    response: new Response(null, { status }),
  }) as Res;

const zone = {
  id: "zone-1",
  name: "Lab",
  zone_name: "lab.local",
  provider: "axfr",
  config: { server: "10.0.0.53" },
  has_secret: false,
  enabled: true,
  sync_interval_minutes: 60,
  last_record_count: 12,
  last_matched_hosts: 4,
};

const body = {
  name: "Lab",
  zone_name: "lab.local",
  provider: "axfr" as const,
  config: { server: "10.0.0.53" },
};

beforeEach(() => {
  vi.clearAllMocks();
});

describe("useDNSZones", () => {
  it("starts loading, then returns the zones", async () => {
    mockGet.mockResolvedValue(ok({ zones: [zone] }));
    const { result } = renderHookWithQuery(() => useDNSZones());

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data).toEqual([zone]);
    expect(mockGet).toHaveBeenCalledWith("/dns-zones", {
      params: { query: {} },
    });
  });

  it("filters by network", async () => {
    mockGet.mockResolvedValue(ok({ zones: [] }));
    const { result } = renderHookWithQuery(() => useDNSZones("net-1"));

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([]);
    expect(mockGet).toHaveBeenCalledWith("/dns-zones", {
      params: { query: { network_id: "net-1" } },
    });
  });

  it("returns an empty list when the body has no zones", async () => {
    mockGet.mockResolvedValue(ok({}));
    const { result } = renderHookWithQuery(() => useDNSZones());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([]);
  });

  it("surfaces an error", async () => {
    mockGet.mockResolvedValue(fail("db down"));
    const { result } = renderHookWithQuery(() => useDNSZones());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error?.message).toBe("db down");
  });
});

describe("useDNSZone", () => {
  it("fetches one zone", async () => {
    mockGet.mockResolvedValue(ok(zone));
    const { result } = renderHookWithQuery(() => useDNSZone("zone-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.zone_name).toBe("lab.local");
    expect(mockGet).toHaveBeenCalledWith("/dns-zones/{id}", {
      params: { path: { id: "zone-1" } },
    });
  });

  it("does not fetch without an id", () => {
    renderHookWithQuery(() => useDNSZone(""));
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("surfaces a not-found", async () => {
    mockGet.mockResolvedValue(fail("dns_zone not found", 404));
    const { result } = renderHookWithQuery(() => useDNSZone("zone-x"));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

describe("useDNSZoneRecords", () => {
  it("passes the filters and page", async () => {
    const page = {
      data: [{ id: "r1", fqdn: "nas.lab.local", record_type: "A" }],
      pagination: { page: 2, page_size: 25, total_items: 26, total_pages: 2 },
    };
    mockGet.mockResolvedValue(ok(page));
    const params = {
      page: 2,
      page_size: 25,
      matched: true,
      type: "A" as const,
      search: "nas",
    };
    const { result } = renderHookWithQuery(() =>
      useDNSZoneRecords("zone-1", params),
    );

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.data?.[0]?.fqdn).toBe("nas.lab.local");
    expect(mockGet).toHaveBeenCalledWith("/dns-zones/{id}/records", {
      params: { path: { id: "zone-1" }, query: params },
    });
  });

  it("surfaces an error", async () => {
    mockGet.mockResolvedValue(fail("bad type", 400));
    const { result } = renderHookWithQuery(() => useDNSZoneRecords("zone-1"));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error?.message).toBe("bad type");
  });
});

describe("polling", () => {
  beforeEach(() => {
    resetAuthForTests();
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    resetAuthForTests();
  });

  it.each([
    ["useDNSZones", () => useDNSZones(), { zones: [zone] }],
    ["useDNSZoneRecords", () => useDNSZoneRecords("zone-1"), { data: [] }],
  ])("%s refreshes on its own, but not while signed out", async (_name, hook, data) => {
    mockGet.mockResolvedValue(ok(data));
    renderHookWithQuery<unknown>(hook);
    const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    await advance(0);
    expect(mockGet).toHaveBeenCalledTimes(1);

    await advance(30_000);
    expect(mockGet).toHaveBeenCalledTimes(2);

    act(() => markAuthRequired());
    await advance(120_000);
    expect(mockGet).toHaveBeenCalledTimes(2);

    act(() => markSignedIn());
    await advance(30_000);
    expect(mockGet).toHaveBeenCalledTimes(3);
  });

  it("does not poll records without a zone", async () => {
    renderHookWithQuery(() => useDNSZoneRecords(""));
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(mockGet).not.toHaveBeenCalled();
  });
});

describe("zone mutations", () => {
  it("creates a zone and refreshes the zone queries", async () => {
    mockPost.mockResolvedValue(ok(zone, 201));
    const { result, queryClient } = renderHookWithQuery(() =>
      useCreateDNSZone(),
    );
    const spy = vi.spyOn(queryClient, "invalidateQueries");

    const created = await result.current.mutateAsync(body);

    expect(created).toEqual(zone);
    expect(mockPost).toHaveBeenCalledWith("/dns-zones", { body });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["dns-zones"] });
  });

  it("rejects a create with the server's validation message", async () => {
    mockPost.mockResolvedValue(fail("config.server is required", 400));
    const { result } = renderHookWithQuery(() => useCreateDNSZone());
    await expect(result.current.mutateAsync(body)).rejects.toThrow(
      "config.server is required",
    );
  });

  it("updates a zone and refreshes zones and hosts", async () => {
    mockPut.mockResolvedValue(ok(zone));
    const { result, queryClient } = renderHookWithQuery(() =>
      useUpdateDNSZone(),
    );
    const spy = vi.spyOn(queryClient, "invalidateQueries");

    await result.current.mutateAsync({ id: "zone-1", body });

    expect(mockPut).toHaveBeenCalledWith("/dns-zones/{id}", {
      params: { path: { id: "zone-1" } },
      body,
    });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["dns-zones"] });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });

  it("rejects a failed update", async () => {
    mockPut.mockResolvedValue(fail("name taken", 409));
    const { result } = renderHookWithQuery(() => useUpdateDNSZone());
    await expect(
      result.current.mutateAsync({ id: "zone-1", body }),
    ).rejects.toThrow("name taken");
  });

  it("deletes a zone and refreshes zones and hosts", async () => {
    mockDelete.mockResolvedValue(ok(undefined, 204));
    const { result, queryClient } = renderHookWithQuery(() =>
      useDeleteDNSZone(),
    );
    const spy = vi.spyOn(queryClient, "invalidateQueries");

    await result.current.mutateAsync("zone-1");

    expect(mockDelete).toHaveBeenCalledWith("/dns-zones/{id}", {
      params: { path: { id: "zone-1" } },
    });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["dns-zones"] });
    expect(spy).toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });

  it("rejects a failed delete", async () => {
    mockDelete.mockResolvedValue(fail("not found", 404));
    const { result } = renderHookWithQuery(() => useDeleteDNSZone());
    await expect(result.current.mutateAsync("zone-1")).rejects.toThrow(
      "not found",
    );
  });
});

describe("useSyncDNSZone", () => {
  it("returns the summary and refreshes zones, records and hosts", async () => {
    const summary = { zone_id: "zone-1", record_count: 12, matched_hosts: 4 };
    mockPost.mockResolvedValue(ok(summary));
    const { result, queryClient } = renderHookWithQuery(() =>
      useSyncDNSZone(),
    );
    const spy = vi.spyOn(queryClient, "invalidateQueries");

    const got = await result.current.mutateAsync("zone-1");

    expect(got).toEqual(summary);
    expect(mockPost).toHaveBeenCalledWith("/dns-zones/{id}/sync", {
      params: { path: { id: "zone-1" } },
    });
    await waitFor(() =>
      expect(spy).toHaveBeenCalledWith({ queryKey: ["dns-zones"] }),
    );
    expect(spy).toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });

  it("refreshes the zone after a failed sync, which stores last_error", async () => {
    mockPost.mockResolvedValue(fail("dial tcp: connection refused", 502));
    const { result, queryClient } = renderHookWithQuery(() =>
      useSyncDNSZone(),
    );
    const spy = vi.spyOn(queryClient, "invalidateQueries");

    await expect(result.current.mutateAsync("zone-1")).rejects.toThrow(
      "connection refused",
    );
    await waitFor(() =>
      expect(spy).toHaveBeenCalledWith({ queryKey: ["dns-zones"] }),
    );
    expect(spy).not.toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });
});
