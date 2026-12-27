import { waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import {
  useHosts,
  useHost,
  useHostScans,
  useUpdateHost,
  useDeleteHost,
  useBulkDeleteHosts,
  useUpdateCustomName,
  useRefreshIdentity,
  useSetDeviceType,
  useReclassifyDeviceType,
  useBulkSetDeviceType,
  useReclassifyAllDeviceTypes,
  useSetHostOS,
  useBulkSetHostOS,
} from "./use-hosts";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
    POST: vi.fn(),
    PUT: vi.fn(),
    PATCH: vi.fn(),
    DELETE: vi.fn(),
  },
}));

import { api } from "../client";
const mockGet = vi.mocked(api.GET);
const mockPut = vi.mocked(api.PUT);
const mockDelete = vi.mocked(api.DELETE);
// PATCH is not declared on the openapi-fetch client type until the generated
// types are regenerated — cast here to keep the tests typed.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const mockPatch = vi.mocked((api as any).PATCH);
const mockPost = vi.mocked(api.POST);

const ok = (data: unknown): Awaited<ReturnType<typeof mockGet>> =>
  ({
    data,
    error: undefined,
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockGet>>;

const fail = (message = "something went wrong"): Awaited<ReturnType<typeof mockGet>> =>
  ({
    data: undefined,
    error: { message },
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockGet>>;

const okPut = (data: unknown): Awaited<ReturnType<typeof mockPut>> =>
  ({
    data,
    error: undefined,
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockPut>>;

const failPut = (message = "update failed"): Awaited<ReturnType<typeof mockPut>> =>
  ({
    data: undefined,
    error: { message },
    response: new Response(null, { status: 400 }),
  }) as Awaited<ReturnType<typeof mockPut>>;

const failDelete = (message = "delete failed"): Awaited<ReturnType<typeof mockDelete>> =>
  ({
    data: undefined,
    error: { message },
    response: new Response(null, { status: 400 }),
  }) as Awaited<ReturnType<typeof mockDelete>>;

const okDelete = (): Awaited<ReturnType<typeof mockDelete>> =>
  ({
    data: undefined,
    error: undefined,
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockDelete>>;

const mockHost = {
  id: "host-1",
  ip_address: "192.168.1.100",
  hostname: "server01.local",
  status: "up",
  mac_address: "00:1B:44:11:3A:B7",
  os_name: "Linux",
  scan_count: 3,
  open_ports: [22, 80, 443],
  first_seen: "2024-01-01T00:00:00Z",
  last_seen: "2024-06-01T12:00:00Z",
};

const mockHost2 = {
  id: "host-2",
  ip_address: "192.168.1.101",
  hostname: "desktop.local",
  status: "down",
  mac_address: undefined,
  os_name: undefined,
  scan_count: 1,
  open_ports: [],
  first_seen: "2024-02-01T00:00:00Z",
  last_seen: "2024-05-01T00:00:00Z",
};

const mockPagination = {
  page: 1,
  page_size: 20,
  total_items: 2,
  total_pages: 1,
};

// ── useHosts ──────────────────────────────────────────────────────────────────

describe("useHosts", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useHosts());
    expect(result.current.isLoading).toBe(true);
  });

  it("sends no request while disabled", () => {
    const { result } = renderHookWithQuery(() => useHosts({ enabled: false }));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("returns host list and pagination on success", async () => {
    mockGet.mockResolvedValue(
      ok({ data: [mockHost, mockHost2], pagination: mockPagination }),
    );

    const { result } = renderHookWithQuery(() => useHosts());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.data).toHaveLength(2);
    expect(result.current.data?.data?.[0].ip_address).toBe("192.168.1.100");
    expect(result.current.data?.data?.[1].ip_address).toBe("192.168.1.101");
    expect(result.current.data?.pagination?.total_items).toBe(2);
    expect(result.current.data?.pagination?.total_pages).toBe(1);
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("internal error"));

    const { result } = renderHookWithQuery(() => useHosts());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });

  it("forwards status filter as a query param", async () => {
    mockGet.mockResolvedValue(
      ok({
        data: [mockHost],
        pagination: { ...mockPagination, total_items: 1 },
      }),
    );

    const { result } = renderHookWithQuery(() => useHosts({ status: "up" }));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts",
      expect.objectContaining({ params: { query: { status: "up" } } }),
    );
  });

  it("forwards page and page_size as query params", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() =>
      useHosts({ page: 2, page_size: 10 }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts",
      expect.objectContaining({
        params: { query: { page: 2, page_size: 10 } },
      }),
    );
  });

  it("forwards search as a query param", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() =>
      useHosts({ search: "server01" }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts",
      expect.objectContaining({ params: { query: { search: "server01" } } }),
    );
  });

  it("caches the result under the ['hosts', params] query key", async () => {
    const params = { page: 1, page_size: 20 };
    mockGet.mockResolvedValue(
      ok({ data: [mockHost], pagination: mockPagination }),
    );

    const { result, queryClient } = renderHookWithQuery(() => useHosts(params));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    const cached = queryClient.getQueryData(["hosts", params]);
    expect(cached).toBeDefined();
  });
});

// ── useHost ───────────────────────────────────────────────────────────────────

describe("useHost", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state when an id is provided", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useHost("host-1"));
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the host data on success", async () => {
    mockGet.mockResolvedValue(ok(mockHost));

    const { result } = renderHookWithQuery(() => useHost("host-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.id).toBe("host-1");
    expect(result.current.data?.ip_address).toBe("192.168.1.100");
    expect(result.current.data?.hostname).toBe("server01.local");
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("not found"));

    const { result } = renderHookWithQuery(() => useHost("host-unknown"));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });

  it("is disabled and does not fetch when id is empty string", () => {
    const { result } = renderHookWithQuery(() => useHost(""));
    expect(result.current.isPending).toBe(true);
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("forwards the host id as a path param", async () => {
    mockGet.mockResolvedValue(ok(mockHost));

    const { result } = renderHookWithQuery(() => useHost("host-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts/{hostId}",
      expect.objectContaining({ params: { path: { hostId: "host-1" } } }),
    );
  });

  it("caches the result under the ['hosts', id] query key", async () => {
    mockGet.mockResolvedValue(ok(mockHost));

    const { result, queryClient } = renderHookWithQuery(() =>
      useHost("host-1"),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    const cached = queryClient.getQueryData(["hosts", "host-1"]);
    expect(cached).toBeDefined();
    expect((cached as typeof mockHost).ip_address).toBe("192.168.1.100");
  });
});

// ── useHostScans ──────────────────────────────────────────────────────────────

describe("useHostScans", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("calls GET /hosts/{hostId}/scans with the correct hostId", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() => useHostScans("host-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts/{hostId}/scans",
      expect.objectContaining({
        params: { path: { hostId: "host-1" }, query: {} },
      }),
    );
  });

  it("forwards page and page_size as query params", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() =>
      useHostScans("host-1", { page: 2, page_size: 10 }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/hosts/{hostId}/scans",
      expect.objectContaining({
        params: {
          path: { hostId: "host-1" },
          query: { page: 2, page_size: 10 },
        },
      }),
    );
  });

  it("is disabled and does not fetch when hostId is empty", () => {
    const { result } = renderHookWithQuery(() => useHostScans(""));
    expect(result.current.isPending).toBe(true);
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("throws ApiError when the GET request fails", async () => {
    mockGet.mockResolvedValue(fail("forbidden"));

    const { result, actHook } = renderHookWithQuery(() =>
      useHostScans("host-1", { page: 1, page_size: 5 }),
    );

    await actHook(async () => {
      await waitFor(() => expect(result.current.isError).toBe(true));
    });

    expect(result.current.error).toBeTruthy();
  });
});

// ── useUpdateHost ─────────────────────────────────────────────────────────────

describe("useUpdateHost", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useUpdateHost());
    expect(result.current.isPending).toBe(false);
  });

  it("calls PUT /hosts/{hostId} with the correct params and body", async () => {
    mockPut.mockResolvedValue(okPut(mockHost));

    const { result, actHook } = renderHookWithQuery(() => useUpdateHost());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        body: { hostname: "newname.local" },
      });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{hostId}",
      expect.objectContaining({
        params: { path: { hostId: "host-1" } },
        body: { hostname: "newname.local" },
      }),
    );
  });

  it("reloads the scanning flags from GET after changing active", async () => {
    const host = { id: "host-1", ignore_scanning: false, exclude_scheduled_scans: true };
    mockGet.mockResolvedValueOnce(ok(host)).mockResolvedValueOnce(ok({ ...host, ignore_scanning: true }));
    mockPut.mockResolvedValue(okPut({ id: host.id }));
    const { result, actHook } = renderHookWithQuery(() => ({
      detail: useHost(host.id), update: useUpdateHost(),
    }));
    await waitFor(() => expect(result.current.detail.data).toEqual(host));
    await actHook(async () => {
      await result.current.update.mutateAsync({ hostId: host.id, body: { active: false } });
    });
    expect(mockPut).toHaveBeenCalledExactlyOnceWith("/hosts/{hostId}", {
      params: { path: { hostId: host.id } }, body: { active: false },
    });
    await waitFor(() => expect(result.current.detail.data).toEqual({ ...host, ignore_scanning: true }));
    expect(mockGet).toHaveBeenCalledTimes(2);
  });

  it("invalidates ['hosts'] queries on success", async () => {
    mockPut.mockResolvedValue(okPut(mockHost));

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useUpdateHost(),
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        body: { hostname: "updated.local" },
      });
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
  });

  it("throws ApiError when the PUT request fails", async () => {
    mockPut.mockResolvedValue(failPut("hostname already taken"));

    const { result, actHook } = renderHookWithQuery(() => useUpdateHost());

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({
          hostId: "host-1",
          body: { hostname: "bad.local" },
        });
      }),
    ).rejects.toThrow();
  });
});

describe("useUpdateHost on a failure", () => {
  it.each([
    [409, 1],
    [400, 0],
  ])("with status %s reloads the hosts %s time(s)", async (status, reloads) => {
    mockPut.mockResolvedValue({
      ...failPut("host conflict"),
      response: new Response(null, { status }),
    } as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook, queryClient } = renderHookWithQuery(() => useUpdateHost());
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({
          hostId: "host-1",
          body: { notes: "b", expected_notes: "a" },
        });
      }),
    ).rejects.toMatchObject({ status });
    expect(invalidateSpy).toHaveBeenCalledTimes(reloads);
  });
});

// ── useDeleteHost ─────────────────────────────────────────────────────────────

describe("useDeleteHost", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useDeleteHost());
    expect(result.current.isPending).toBe(false);
  });

  it("refreshes the host totals after either form of deletion", async () => {
    mockDelete.mockResolvedValue(okDelete());
    const single = renderHookWithQuery(() => useDeleteHost());
    const bulk = renderHookWithQuery(() => useBulkDeleteHosts());
    const singleInvalidated = vi.spyOn(single.queryClient, "invalidateQueries");
    const bulkInvalidated = vi.spyOn(bulk.queryClient, "invalidateQueries");
    await single.actHook(async () => { await single.result.current.mutateAsync("host-1"); });
    await bulk.actHook(async () => { await bulk.result.current.mutateAsync(["host-1"]); });
    expect(singleInvalidated).toHaveBeenCalledWith({ queryKey: ["stats"] });
    expect(bulkInvalidated).toHaveBeenCalledWith({ queryKey: ["stats"] });
  });

  it("calls DELETE /hosts/{hostId} with the correct hostId", async () => {
    mockDelete.mockResolvedValue(okDelete());

    const { result, actHook } = renderHookWithQuery(() => useDeleteHost());

    await actHook(async () => {
      await result.current.mutateAsync("host-1");
    });

    expect(mockDelete).toHaveBeenCalledWith(
      "/hosts/{hostId}",
      expect.objectContaining({ params: { path: { hostId: "host-1" } } }),
    );
  });

  it("invalidates ['hosts'] queries on success", async () => {
    mockDelete.mockResolvedValue(okDelete());

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useDeleteHost(),
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync("host-1");
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
  });

  it("throws ApiError when the DELETE request fails", async () => {
    mockDelete.mockResolvedValue(failDelete("host not found"));

    const { result, actHook } = renderHookWithQuery(() => useDeleteHost());

    await expect(
      actHook(async () => {
        await result.current.mutateAsync("host-1");
      }),
    ).rejects.toThrow();
  });
});

// ── useUpdateCustomName ───────────────────────────────────────────────────────

describe("useUpdateCustomName", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useUpdateCustomName());
    expect(result.current.isPending).toBe(false);
  });

  it("calls PATCH /hosts/{hostId}/custom-name with the provided name", async () => {
    mockPatch.mockResolvedValue({
      data: { ...mockHost, custom_name: "office-router" },
      error: undefined,
      response: new Response(),
    });

    const { result, actHook } = renderHookWithQuery(() => useUpdateCustomName());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        customName: "office-router",
      });
    });

    expect(mockPatch).toHaveBeenCalledWith(
      "/hosts/{hostId}/custom-name",
      expect.objectContaining({
        params: { path: { hostId: "host-1" } },
        body: { custom_name: "office-router" },
      }),
    );
  });

  it("sends null in body when clearing the override", async () => {
    mockPatch.mockResolvedValue({
      data: mockHost,
      error: undefined,
      response: new Response(),
    });

    const { result, actHook } = renderHookWithQuery(() => useUpdateCustomName());

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", customName: null });
    });

    expect(mockPatch).toHaveBeenCalledWith(
      "/hosts/{hostId}/custom-name",
      expect.objectContaining({
        body: { custom_name: null },
      }),
    );
  });

  it("invalidates ['hosts'] queries on success", async () => {
    mockPatch.mockResolvedValue({
      data: mockHost,
      error: undefined,
      response: new Response(),
    });

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useUpdateCustomName(),
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", customName: "x" });
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
  });

  it("throws ApiError when the PATCH request fails", async () => {
    mockPatch.mockResolvedValue({
      data: undefined,
      error: { message: "too long" },
      response: new Response(null, { status: 400 }),
    });

    const { result, actHook } = renderHookWithQuery(() => useUpdateCustomName());

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({
          hostId: "host-1",
          customName: "nope",
        });
      }),
    ).rejects.toThrow();
  });
});

// ── useRefreshIdentity ────────────────────────────────────────────────────────

describe("useRefreshIdentity", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useRefreshIdentity());
    expect(result.current.isPending).toBe(false);
  });

  it("calls POST /smart-scan/hosts/{hostId}/refresh-identity", async () => {
    mockPost.mockResolvedValue({
      data: { host_id: "host-1", queued: true, scan_id: "scan-42" },
      error: undefined,
      response: new Response(),
    } as unknown as Awaited<ReturnType<typeof mockPost>>);

    const { result, actHook } = renderHookWithQuery(() => useRefreshIdentity());

    await actHook(async () => {
      await result.current.mutateAsync("host-1");
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/smart-scan/hosts/{id}/refresh-identity",
      expect.objectContaining({
        params: { path: { id: "host-1" } },
      }),
    );
  });

  it("invalidates ['hosts', hostId] on success so the Identity tab refetches", async () => {
    mockPost.mockResolvedValue({
      data: { host_id: "host-1", queued: true, scan_id: "scan-42" },
      error: undefined,
      response: new Response(),
    } as unknown as Awaited<ReturnType<typeof mockPost>>);

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useRefreshIdentity(),
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync("host-1");
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts", "host-1"] }),
    );
  });

  it("throws ApiError when the POST request fails", async () => {
    mockPost.mockResolvedValue({
      data: undefined,
      error: { message: "host not found" },
      response: new Response(null, { status: 404 }),
    } as unknown as Awaited<ReturnType<typeof mockPost>>);

    const { result, actHook } = renderHookWithQuery(() => useRefreshIdentity());

    await expect(
      actHook(async () => {
        await result.current.mutateAsync("host-missing");
      }),
    ).rejects.toThrow();
  });
});

// ── useSetDeviceType ─────────────────────────────────────────────────────────

// ok() is typed for GET responses; PUT mocks need their own response type.
const putOk = (data: unknown) =>
  ({ data, error: undefined, response: new Response() }) as unknown as Awaited<
    ReturnType<typeof mockPut>
  >;

describe("useSetDeviceType", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useSetDeviceType());
    expect(result.current.isPending).toBe(false);
  });

  it("confirms the inferred type", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook } = renderHookWithQuery(() => useSetDeviceType());

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", deviceType: "nas", confirm: true });
    });

    expect(mockPut).toHaveBeenCalledWith("/hosts/{id}/device-type", {
      params: { path: { id: "host-1" } },
      body: { device_type: "nas", confirm: true },
    });
  });

  it("refreshes the host when the confirmed type is no longer the stored one", async () => {
    mockPut.mockResolvedValue({
      data: undefined,
      error: { message: "its device type has changed" },
      response: new Response(null, { status: 409 }),
    } as unknown as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook, queryClient } = renderHookWithQuery(() => useSetDeviceType());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ hostId: "host-1", deviceType: "nas", confirm: true });
      }),
    ).rejects.toThrow("its device type has changed");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });

  it("sends the reason with a device type", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook } = renderHookWithQuery(() => useSetDeviceType());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        deviceType: "printer",
        reason: "SSH banner",
      });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{id}/device-type",
      expect.objectContaining({
        body: { device_type: "printer", reason: "SSH banner" },
      }),
    );
  });

  it("calls PUT /hosts/{id}/device-type with the chosen type", async () => {
    mockPut.mockResolvedValue(
      putOk({ ...mockHost, device_type: "printer", device_type_source: "manual" }),
    );
    const { result, actHook } = renderHookWithQuery(() => useSetDeviceType());

    let returned: unknown;
    await actHook(async () => {
      returned = await result.current.mutateAsync({
        hostId: "host-1",
        deviceType: "printer",
      });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{id}/device-type",
      expect.objectContaining({
        params: { path: { id: "host-1" } },
        body: { device_type: "printer" },
      }),
    );
    expect(returned).toMatchObject({ device_type: "printer", device_type_source: "manual" });
  });

  it("sends an explicit null to clear the override", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook } = renderHookWithQuery(() => useSetDeviceType());

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", deviceType: null });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{id}/device-type",
      expect.objectContaining({ body: { device_type: null } }),
    );
  });

  it("invalidates hosts, stats and devices queries on success", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useSetDeviceType(),
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", deviceType: "nas" });
    });

    for (const key of [["hosts"], ["stats"], ["devices"]]) {
      expect(invalidateSpy).toHaveBeenCalledWith(
        expect.objectContaining({ queryKey: key }),
      );
    }
  });

  it("throws ApiError when the PUT request fails", async () => {
    mockPut.mockResolvedValue({
      data: undefined,
      error: { message: "unknown device_type" },
      response: new Response(null, { status: 400 }),
    } as unknown as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook } = renderHookWithQuery(() => useSetDeviceType());

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ hostId: "host-1", deviceType: "camera" });
      }),
    ).rejects.toThrow();
  });
});

// ── Reclassification and OS overrides ───────────────────────────────────────

const postOk = (data: unknown) =>
  ({ data, error: undefined, response: new Response() }) as unknown as Awaited<
    ReturnType<typeof mockPost>
  >;
const postFail = (status: number, message: string) =>
  ({
    data: undefined,
    error: { message },
    response: new Response(null, { status }),
  }) as unknown as Awaited<ReturnType<typeof mockPost>>;

describe("useReclassifyDeviceType", () => {
  beforeEach(() => vi.clearAllMocks());

  it("starts idle", () => {
    const { result } = renderHookWithQuery(() => useReclassifyDeviceType());
    expect(result.current.isPending).toBe(false);
  });

  it("posts to the host's reclassify endpoint and returns the host", async () => {
    mockPost.mockResolvedValue(postOk({ ...mockHost, device_type: "tv_media" }));
    const { result, actHook, queryClient } = renderHookWithQuery(() => useReclassifyDeviceType());
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    let returned: unknown;
    await actHook(async () => {
      returned = await result.current.mutateAsync("host-1");
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/{id}/device-type/reclassify", {
      params: { path: { id: "host-1" } },
    });
    expect(returned).toMatchObject({ device_type: "tv_media" });
    expect(invalidateSpy).toHaveBeenCalledWith(expect.objectContaining({ queryKey: ["hosts"] }));
  });

  it("throws on a conflict", async () => {
    mockPost.mockResolvedValue(postFail(409, "manual"));
    const { result, actHook } = renderHookWithQuery(() => useReclassifyDeviceType());
    await actHook(async () => {
      await expect(result.current.mutateAsync("host-1")).rejects.toThrow("manual");
    });
  });
});

describe("useBulkSetDeviceType", () => {
  beforeEach(() => vi.clearAllMocks());

  it("sends listed host IDs", async () => {
    mockPost.mockResolvedValue(postOk({ updated: 2, device_type: "smart_home" }));
    const { result, actHook } = renderHookWithQuery(() => useBulkSetDeviceType());

    let returned: unknown;
    await actHook(async () => {
      returned = await result.current.mutateAsync({
        scope: { hostIds: ["a", "b"] },
        deviceType: "smart_home",
      });
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/bulk/device-type", {
      params: { query: {} },
      body: { host_ids: ["a", "b"], device_type: "smart_home" },
    });
    expect(returned).toEqual({ updated: 2, device_type: "smart_home" });
  });

  it("sends the list filters for every matching host", async () => {
    mockPost.mockResolvedValue(postOk({ updated: 7, device_type: "automatic" }));
    const { result, actHook } = renderHookWithQuery(() => useBulkSetDeviceType());

    await actHook(async () => {
      await result.current.mutateAsync({
        scope: { filters: { device_type: "camera", search: "heater" } },
        deviceType: "automatic",
      });
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/bulk/device-type", {
      params: { query: { device_type: "camera", search: "heater" } },
      body: { all_matching: true, device_type: "automatic" },
    });
  });

  it("throws when the request fails", async () => {
    mockPost.mockResolvedValue(postFail(400, "more than 500 hosts match"));
    const { result, actHook } = renderHookWithQuery(() => useBulkSetDeviceType());
    await actHook(async () => {
      await expect(
        result.current.mutateAsync({ scope: { filters: {} }, deviceType: "nas" }),
      ).rejects.toThrow("more than 500 hosts match");
    });
  });
});

describe("useReclassifyAllDeviceTypes", () => {
  beforeEach(() => vi.clearAllMocks());

  it("passes the filters and returns the queued count", async () => {
    mockPost.mockResolvedValue(postOk({ queued: 30 }));
    const { result, actHook } = renderHookWithQuery(() => useReclassifyAllDeviceTypes());

    let returned: unknown;
    await actHook(async () => {
      returned = await result.current.mutateAsync({ status: "up" });
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/device-type/reclassify", {
      params: { query: { status: "up" } },
    });
    expect(returned).toEqual({ queued: 30 });
  });

  it("throws when a run is already in progress", async () => {
    mockPost.mockResolvedValue(postFail(409, "a run is already in progress"));
    const { result, actHook } = renderHookWithQuery(() => useReclassifyAllDeviceTypes());
    await actHook(async () => {
      await expect(result.current.mutateAsync({})).rejects.toThrow("already in progress");
    });
  });
});

describe("useSetHostOS", () => {
  beforeEach(() => vi.clearAllMocks());

  it("puts a manual OS", async () => {
    mockPut.mockResolvedValue(putOk({ ...mockHost, os_source: "manual" }));
    const { result, actHook } = renderHookWithQuery(() => useSetHostOS());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        os: { family: "iOS", name: "Apple tvOS", version: "17" },
      });
    });

    expect(mockPut).toHaveBeenCalledWith("/hosts/{id}/os", {
      params: { path: { id: "host-1" } },
      body: { family: "iOS", name: "Apple tvOS", version: "17" },
    });
  });

  it("confirms the detected OS", async () => {
    mockPut.mockResolvedValue(putOk({ ...mockHost, os_source: "confirmed" }));
    const { result, actHook } = renderHookWithQuery(() => useSetHostOS());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        os: { confirm: true, family: "Linux", name: "Linux 5.4" },
      });
    });

    expect(mockPut).toHaveBeenCalledWith("/hosts/{id}/os", {
      params: { path: { id: "host-1" } },
      body: { confirm: true, family: "Linux", name: "Linux 5.4" },
    });
  });

  it("refreshes the host when the confirmed OS is no longer the stored one", async () => {
    mockPut.mockResolvedValue({
      data: undefined,
      error: { message: "its OS has changed" },
      response: new Response(null, { status: 409 }),
    } as unknown as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook, queryClient } = renderHookWithQuery(() => useSetHostOS());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    await expect(
      actHook(async () => {
        await result.current.mutateAsync({
          hostId: "host-1",
          os: { confirm: true, family: "Linux" },
        });
      }),
    ).rejects.toThrow("its OS has changed");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["hosts"] });
  });

  it("sends the reason with a manual OS", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook } = renderHookWithQuery(() => useSetHostOS());

    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "host-1",
        os: { family: "Linux", reason: "SSH banner" },
      });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{id}/os",
      expect.objectContaining({ body: { family: "Linux", reason: "SSH banner" } }),
    );
  });

  it("sends automatic to restore the detected OS", async () => {
    mockPut.mockResolvedValue(putOk(mockHost));
    const { result, actHook } = renderHookWithQuery(() => useSetHostOS());

    await actHook(async () => {
      await result.current.mutateAsync({ hostId: "host-1", os: "automatic" });
    });

    expect(mockPut).toHaveBeenCalledWith(
      "/hosts/{id}/os",
      expect.objectContaining({ body: { automatic: true } }),
    );
  });

  it("throws when the request fails", async () => {
    mockPut.mockResolvedValue({
      data: undefined,
      error: { message: "unknown OS family" },
      response: new Response(null, { status: 400 }),
    } as unknown as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook } = renderHookWithQuery(() => useSetHostOS());
    await actHook(async () => {
      await expect(
        result.current.mutateAsync({ hostId: "host-1", os: { family: "Linux" } }),
      ).rejects.toThrow("unknown OS family");
    });
  });
});

describe("useBulkSetHostOS", () => {
  beforeEach(() => vi.clearAllMocks());

  it("sends the OS with the listed hosts", async () => {
    mockPost.mockResolvedValue(postOk({ updated: 2 }));
    const { result, actHook } = renderHookWithQuery(() => useBulkSetHostOS());

    let returned: unknown;
    await actHook(async () => {
      returned = await result.current.mutateAsync({
        scope: { hostIds: ["a", "b"] },
        os: { family: "Embedded", name: "Shelly" },
      });
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/bulk/os", {
      params: { query: {} },
      body: { host_ids: ["a", "b"], family: "Embedded", name: "Shelly" },
    });
    expect(returned).toEqual({ updated: 2 });
  });

  it("sends automatic for every matching host", async () => {
    mockPost.mockResolvedValue(postOk({ updated: 3 }));
    const { result, actHook } = renderHookWithQuery(() => useBulkSetHostOS());

    await actHook(async () => {
      await result.current.mutateAsync({ scope: { filters: { vendor: "shelly" } }, os: "automatic" });
    });

    expect(mockPost).toHaveBeenCalledWith("/hosts/bulk/os", {
      params: { query: { vendor: "shelly" } },
      body: { all_matching: true, automatic: true },
    });
  });
});
