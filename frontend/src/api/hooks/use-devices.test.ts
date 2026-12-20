import { waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { useHosts } from "./use-hosts";
import { renderHookWithQuery } from "../../test/utils";
import {
  useDevices,
  useAddressReviews,
  useDevice,
  useDeviceAssignments,
  useDeviceObservations,
  useDeviceServiceHistory,
  useDeviceDecisions,
  useCreateDevice,
  useUpdateDevice,
  useDeleteDevice,
  useAttachHost,
  useDetachHost,
  useAcceptSuggestion,
  useDismissSuggestion,
  useCorrectDeviceAddress,
  useIdentifyHost,
  useDeviceMergePreview,
  useMergeDevices,
} from "./use-devices";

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

// ok/fail feed mockImplementation, so they return the Promise api.GET resolves.
const ok = (data: unknown): ReturnType<typeof mockGet> =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(),
  }) as ReturnType<typeof mockGet>;

const fail = (msg = "boom"): ReturnType<typeof mockGet> =>
  Promise.resolve({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status: 500 }),
  }) as ReturnType<typeof mockGet>;

const okMut = (data: unknown) =>
  ({ data, error: undefined, response: new Response() }) as Awaited<ReturnType<typeof mockPost>>;

const failMut = (msg = "boom", status = 500) =>
  ({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status }),
  }) as Awaited<ReturnType<typeof mockPost>>;

// ── useDevices ────────────────────────────────────────────────────────────────

describe("useDevices", () => {
  beforeEach(() => vi.resetAllMocks());

  it("returns the device list on success", async () => {
    mockGet.mockImplementation(((path: string) => {
      expect(path).toBe("/devices");
      return ok({ devices: [{ id: "d1", name: "Lab Pi", mac_count: 2, host_count: 1 }] });
    }) as typeof mockGet);

    const { result } = renderHookWithQuery(() => useDevices());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toHaveLength(1);
    expect((result.current.data as { name: string }[])[0].name).toBe("Lab Pi");
  });

  it("surfaces errors", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useDevices());
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

// ── useDevice ─────────────────────────────────────────────────────────────────

describe("useDevice", () => {
  beforeEach(() => vi.resetAllMocks());

  it("returns device detail on success", async () => {
    mockGet.mockImplementation(((path: string) => {
      expect(path).toBe("/devices/{id}");
      return ok({ id: "d1", name: "Lab Pi", known_macs: [], known_names: [], hosts: [] });
    }) as typeof mockGet);

    const { result } = renderHookWithQuery(() => useDevice("d1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect((result.current.data as { name: string }).name).toBe("Lab Pi");
  });

  it("surfaces errors", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useDevice("d1"));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });

  it("is disabled when id is empty", () => {
    const { result } = renderHookWithQuery(() => useDevice(""));
    expect(result.current.fetchStatus).toBe("idle");
  });
});

describe("useDeviceDecisions", () => {
  beforeEach(() => vi.resetAllMocks());

  it("requests the selected host and page and returns historical evidence", async () => {
    const decision = { suggestion_id: "s1", action: "keep_separate", confidence_reason: "Same MAC" };
    mockGet.mockImplementation(() => ok({ data: [decision], pagination: { total_pages: 3 } }));
    const { result } = renderHookWithQuery(() => useDeviceDecisions("h1", 2));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/hosts/{hostId}/device-decisions", {
      params: { path: { hostId: "h1" }, query: { page: 2, page_size: 5 } },
    });
    expect(result.current.data?.data).toEqual([decision]);
    expect(result.current.data?.pagination?.total_pages).toBe(3);
  });

  it("reports a failure to load history", async () => {
    mockGet.mockImplementation(() => fail("history unavailable"));
    const { result } = renderHookWithQuery(() => useDeviceDecisions("h1", 1));
    await waitFor(() => expect(result.current.error).toMatchObject({
      status: 500, message: "history unavailable",
    }));
  });

  it("skips missing host IDs", () => {
    const { result } = renderHookWithQuery(() => useDeviceDecisions("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });
});

// ── useCreateDevice ───────────────────────────────────────────────────────────

describe("useCreateDevice", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls POST /devices with the provided body", async () => {
    mockPost.mockResolvedValue(okMut({ id: "d2", name: "Core Switch" }));

    const { result, actHook } = renderHookWithQuery(() => useCreateDevice());
    await actHook(async () => {
      await result.current.mutateAsync({ name: "Core Switch" });
    });

    expect(mockPost).toHaveBeenCalledWith("/devices", expect.objectContaining({
      body: { name: "Core Switch" },
    }));
  });

  it("throws on error", async () => {
    mockPost.mockResolvedValue(failMut("name required") as Awaited<ReturnType<typeof mockPost>>);

    const { result, actHook } = renderHookWithQuery(() => useCreateDevice());
    await expect(
      actHook(async () => { await result.current.mutateAsync({ name: "" }); }),
    ).rejects.toThrow();
  });
});

// ── useUpdateDevice ───────────────────────────────────────────────────────────

describe("useUpdateDevice", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls PUT /devices/{id} with the provided body", async () => {
    mockPut.mockResolvedValue(okMut({ id: "d1", name: "Updated" }) as Awaited<ReturnType<typeof mockPut>>);

    const { result, actHook } = renderHookWithQuery(() => useUpdateDevice());
    await actHook(async () => {
      await result.current.mutateAsync({ id: "d1", body: { name: "Updated" } });
    });

    expect(mockPut).toHaveBeenCalledWith("/devices/{id}", expect.objectContaining({
      params: { path: { id: "d1" } },
      body: { name: "Updated" },
    }));
  });

  it("sends a partial edit and refreshes the device and inventory", async () => {
    mockGet.mockImplementation((path) => path === "/devices" ? ok({ devices: [] }) : ok({ id: "d1" }));
    mockPut.mockResolvedValue(okMut({ id: "d1" }) as Awaited<ReturnType<typeof mockPut>>);
    const { result, actHook } = renderHookWithQuery(() => ({
      detail: useDevice("d1"), list: useDevices(), update: useUpdateDevice(),
    }));
    await waitFor(() => expect(result.current.detail.isSuccess && result.current.list.isSuccess).toBe(true));
    mockGet.mockClear();
    const body = { tags: [], manual_device_type: "unknown" as const, manual_os_family: "unset" as const };
    await actHook(async () => {
      await result.current.update.mutateAsync({ id: "d1", body });
    });
    expect(mockPut).toHaveBeenCalledWith("/devices/{id}", { params: { path: { id: "d1" } }, body });
    await waitFor(() => expect(mockGet).toHaveBeenCalledWith("/devices"));
    expect(mockGet).toHaveBeenCalledWith("/devices/{id}", { params: { path: { id: "d1" } } });
  });

  it("throws on error", async () => {
    mockPut.mockResolvedValue(failMut("not found") as Awaited<ReturnType<typeof mockPut>>);

    const { result, actHook } = renderHookWithQuery(() => useUpdateDevice());
    await expect(
      actHook(async () => { await result.current.mutateAsync({ id: "d1", body: { name: "x" } }); }),
    ).rejects.toThrow();
  });
});

// ── useDeleteDevice ───────────────────────────────────────────────────────────

describe("useDeleteDevice", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls DELETE /devices/{id}", async () => {
    mockDelete.mockResolvedValue(okMut(undefined) as Awaited<ReturnType<typeof mockDelete>>);

    mockGet.mockImplementationOnce(() => ok({ pagination: { total_items: 0 } }))
      .mockImplementationOnce(() => ok({ pagination: { total_items: 2 } }));
    const { result, actHook } = renderHookWithQuery(() => ({
      remove: useDeleteDevice(),
      hosts: useHosts({ filter: '{"field":"device_assignment","cmp":"is","value":"unassigned"}' }),
    }));
    await waitFor(() => expect(result.current.hosts.data?.pagination?.total_items).toBe(0));
    await actHook(async () => { await result.current.remove.mutateAsync("d1"); });
    await waitFor(() => expect(result.current.hosts.data?.pagination?.total_items).toBe(2));

    expect(mockDelete).toHaveBeenCalledWith("/devices/{id}", expect.objectContaining({
      params: { path: { id: "d1" } },
    }));
  });

  it("throws on error", async () => {
    mockDelete.mockResolvedValue(failMut("not found") as Awaited<ReturnType<typeof mockDelete>>);

    const { result, actHook } = renderHookWithQuery(() => useDeleteDevice());
    await expect(
      actHook(async () => { await result.current.mutateAsync("d1"); }),
    ).rejects.toThrow();
  });
});

// ── useAttachHost ─────────────────────────────────────────────────────────────

describe("useAttachHost", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls POST /devices/{id}/hosts/{host_id}", async () => {
    mockPost.mockResolvedValue(okMut(undefined));

    const { result, actHook } = renderHookWithQuery(() => useAttachHost());
    await actHook(async () => {
      await result.current.mutateAsync({ deviceId: "d1", hostId: "h1" });
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/devices/{id}/hosts/{host_id}",
      expect.objectContaining({ params: { path: { id: "d1", host_id: "h1" } } }),
    );
  });

  it("throws on error", async () => {
    mockPost.mockResolvedValue(failMut("conflict"));

    const { result, actHook } = renderHookWithQuery(() => useAttachHost());
    await expect(
      actHook(async () => { await result.current.mutateAsync({ deviceId: "d1", hostId: "h1" }); }),
    ).rejects.toThrow();
  });
});

// ── useDetachHost ─────────────────────────────────────────────────────────────

describe("useDetachHost", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls DELETE /devices/{id}/hosts/{host_id}", async () => {
    mockDelete.mockResolvedValue(okMut(undefined) as Awaited<ReturnType<typeof mockDelete>>);

    const { result, actHook } = renderHookWithQuery(() => useDetachHost());
    await actHook(async () => {
      await result.current.mutateAsync({ deviceId: "d1", hostId: "h1" });
    });

    expect(mockDelete).toHaveBeenCalledWith(
      "/devices/{id}/hosts/{host_id}",
      expect.objectContaining({ params: { path: { id: "d1", host_id: "h1" } } }),
    );
  });

  it("throws on error", async () => {
    mockDelete.mockResolvedValue(failMut("not found") as Awaited<ReturnType<typeof mockDelete>>);

    const { result, actHook } = renderHookWithQuery(() => useDetachHost());
    await expect(
      actHook(async () => { await result.current.mutateAsync({ deviceId: "d1", hostId: "h1" }); }),
    ).rejects.toThrow();
  });
});

// ── useAcceptSuggestion ───────────────────────────────────────────────────────

describe("useAcceptSuggestion", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls POST /devices/suggestions/{id}/accept", async () => {
    mockPost.mockResolvedValue(okMut(undefined));

    const { result, actHook } = renderHookWithQuery(() => useAcceptSuggestion());
    await actHook(async () => { await result.current.mutateAsync("s1"); });

    expect(mockPost).toHaveBeenCalledWith(
      "/devices/suggestions/{id}/accept",
      expect.objectContaining({ params: { path: { id: "s1" } } }),
    );
  });

  it("throws on error", async () => {
    mockPost.mockResolvedValue(failMut("not found"));

    const { result, actHook } = renderHookWithQuery(() => useAcceptSuggestion());
    await expect(
      actHook(async () => { await result.current.mutateAsync("s1"); }),
    ).rejects.toThrow();
  });
});

// ── useDismissSuggestion ──────────────────────────────────────────────────────

describe("useDismissSuggestion", () => {
  beforeEach(() => vi.resetAllMocks());

  it("calls POST /devices/suggestions/{id}/dismiss", async () => {
    mockPost.mockResolvedValue(okMut(undefined));

    const { result, actHook, queryClient } = renderHookWithQuery(() => useDismissSuggestion());
    const history = ["hosts", "h1", "device-decisions", { page: 1, page_size: 5 }];
    // The test client otherwise evicts unobserved entries before the mutation settles.
    queryClient.setQueryDefaults(history, { gcTime: Infinity });
    queryClient.setQueryData(history, { data: [] });
    await actHook(async () => { await result.current.mutateAsync("s1"); });

    expect(queryClient.getQueryState(history)?.isInvalidated).toBe(true);
    expect(mockPost).toHaveBeenCalledWith(
      "/devices/suggestions/{id}/dismiss",
      expect.objectContaining({ params: { path: { id: "s1" } } }),
    );
  });

  it("throws on error", async () => {
    mockPost.mockResolvedValue(failMut("not found"));

    const { result, actHook } = renderHookWithQuery(() => useDismissSuggestion());
    await expect(
      actHook(async () => { await result.current.mutateAsync("s1"); }),
    ).rejects.toThrow();
  });
});

describe("stale device suggestions", () => {
  beforeEach(() => vi.resetAllMocks());

  it.each([
    ["accept", useAcceptSuggestion, 409],
    ["dismiss", useDismissSuggestion, 404],
  ] as const)("refreshes the discovery diff when %s fails with stale data", async (_, useDecision, status) => {
    mockPost.mockResolvedValue(failMut("stale suggestion", status));
    const { result, actHook, queryClient } = renderHookWithQuery(useDecision);
    const key = ["discovery", "job-1", "diff"];
    const history = ["hosts", "h1", "device-decisions", { page: 1, page_size: 5 }];
    // The test client otherwise evicts unobserved entries before the mutation settles.
    queryClient.setQueryDefaults(history, { gcTime: Infinity });
    queryClient.setQueryData(history, { data: [] });
    queryClient.setQueryDefaults(key, { gcTime: Infinity });
    queryClient.setQueryData(key, { suggestions: [{ id: "s1" }] });
    await expect(
      actHook(async () => { await result.current.mutateAsync("s1"); }),
    ).rejects.toMatchObject({ status });
    expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(history)?.isInvalidated).toBe(true);
  });
});

describe("useDeviceAssignments", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads each device and page independently", async () => {
    const row = {
      id: "assignment", ip_address: "192.0.2.5",
      automatic_link: { reason: "discovery_mac_match", prior_report: { observed_ip: "192.0.2.4" } },
    };
    mockGet.mockImplementationOnce(() => ok({ data: [row], pagination: { total_pages: 2 } }));
    mockGet.mockImplementation(() => ok({ data: [] }));
    let id = "d1";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() => useDeviceAssignments(id, page));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data).toEqual([row]));
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
    id = "d2";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenLastCalledWith("/devices/{id}/address-assignments", {
      params: { path: { id: "d2" }, query: { page: 2, page_size: 5 } },
    });
  });

  it("surfaces an error and skips missing IDs", async () => {
    mockGet.mockImplementation(() => fail("history unavailable"));
    const { result } = renderHookWithQuery(() => useDeviceAssignments("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
    const active = renderHookWithQuery(() => useDeviceAssignments("d1", 1));
    await waitFor(() => expect(active.result.current.error).toMatchObject({ status: 500, message: "history unavailable" }));
  });
});

describe("useDeviceObservations", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads each device and page independently", async () => {
    const row = {
      host_id: "old", observed_ip: "192.0.2.5", observed_mac: null,
      observation_kind: "scan", observer_name: "Office", run_id: "scan1",
    };
    mockGet.mockImplementationOnce(() => ok({ data: [row], pagination: { total_pages: 2 } }));
    mockGet.mockImplementation(() => ok({ data: [] }));
    let id = "d1";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() => useDeviceObservations(id, page));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data).toEqual([row]));
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
    id = "d2";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenLastCalledWith("/devices/{id}/observations", {
      params: { path: { id: "d2" }, query: { page: 2, page_size: 5 } },
    });
  });

  it("surfaces an error and skips missing IDs", async () => {
    mockGet.mockImplementation(() => fail("history unavailable"));
    const { result } = renderHookWithQuery(() => useDeviceObservations("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
    const active = renderHookWithQuery(() => useDeviceObservations("d1", 1));
    await waitFor(() => expect(active.result.current.error).toMatchObject({ status: 500, message: "history unavailable" }));
  });
});

describe("useDeviceServiceHistory", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads each device and page independently", async () => {
    const row = {
      host_id: "old", run_id: "scan1", observed_ip: "192.0.2.5", observed_at: "2026-02-01T10:00:00Z",
      observer_name: "Office", observer_kind: "agent", port: 443, protocol: "tcp", service_name: "https",
    };
    mockGet.mockImplementationOnce(() => ok({ data: [row], pagination: { total_pages: 2 } }));
    mockGet.mockImplementation(() => ok({ data: [] }));
    let id = "d1";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() => useDeviceServiceHistory(id, page));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data).toEqual([row]));
    expect(mockGet).toHaveBeenLastCalledWith("/devices/{id}/service-history", {
      params: { path: { id: "d1" }, query: { page: 1, page_size: 5 } },
    });
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
    id = "d2";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenLastCalledWith("/devices/{id}/service-history", {
      params: { path: { id: "d2" }, query: { page: 2, page_size: 5 } },
    });
  });

  it("surfaces an error and skips missing IDs", async () => {
    mockGet.mockImplementation(() => fail("history unavailable"));
    const { result } = renderHookWithQuery(() => useDeviceServiceHistory("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
    const active = renderHookWithQuery(() => useDeviceServiceHistory("d1", 1));
    await waitFor(() => expect(active.result.current.error).toMatchObject({ status: 500, message: "history unavailable" }));
  });
});

describe("useAddressReviews", () => {
  beforeEach(() => vi.resetAllMocks());

  it("requests groups of five addresses without carrying records across pages", async () => {
    const group = { ip_address: "192.0.2.1", records: [{ host_id: "h1", stored_ip: "192.0.2.1/24" }] };
    mockGet.mockImplementationOnce(() => ok({ data: [group], pagination: { total_items: 6 } }));
    mockGet.mockImplementation(() => ok({ data: [] }));
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() => useAddressReviews(page));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data).toEqual([group]));
    expect(result.current.data?.pagination?.total_items).toBe(6);
    page = 2;
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
    expect(mockGet).toHaveBeenLastCalledWith("/devices/reviews/address-prefixes", {
      params: { query: { page: 2, page_size: 5 } },
    });
  });

  it("preserves the error when reviews are unavailable", async () => {
    mockGet.mockImplementation(() => fail("reviews unavailable"));
    const { result } = renderHookWithQuery(() => useAddressReviews(1));
    await waitFor(() => expect(result.current.error).toMatchObject({ status: 500, message: "reviews unavailable" }));
  });
});

// ── useCorrectDeviceAddress ───────────────────────────────────────────────────

describe("useCorrectDeviceAddress", () => {
  beforeEach(() => vi.resetAllMocks());

  const body = {
    assignment_id: "a1",
    identity_revision: 0,
    reason: "wrong link",
    target_device_id: "d2",
  };
  const keys = [["devices", "d1"], ["hosts", "h1"], ["discovery", "suggestions"]];

  function setup() {
    const hook = renderHookWithQuery(() => useCorrectDeviceAddress());
    for (const key of keys) {
      hook.queryClient.setQueryDefaults(key, { gcTime: Infinity });
      hook.queryClient.setQueryData(key, {});
    }
    const invalidated = () =>
      keys.map((key) => hook.queryClient.getQueryState(key)?.isInvalidated);
    return { ...hook, invalidated };
  }

  it("posts the reviewed assignment and refreshes caches", async () => {
    mockPost.mockResolvedValue(okMut({ device_id: "d2" }));
    const { result, actHook, invalidated } = setup();
    let data: unknown;
    await actHook(async () => {
      data = await result.current.mutateAsync({ deviceId: "d1", hostId: "h1", body });
    });
    expect(data).toEqual({ device_id: "d2" });
    expect(mockPost).toHaveBeenCalledWith("/devices/{id}/hosts/{host_id}/correct", {
      params: { path: { id: "d1", host_id: "h1" } },
      body,
    });
    expect(invalidated()).toEqual([true, true, true]);
  });

  it("refreshes caches when the review is stale", async () => {
    mockPost.mockResolvedValue(failMut("changed", 409));
    const { result, actHook, invalidated } = setup();
    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ deviceId: "d1", hostId: "h1", body });
      }),
    ).rejects.toMatchObject({ status: 409 });
    expect(invalidated()).toEqual([true, true, true]);
  });

  it("leaves caches alone on other errors", async () => {
    mockPost.mockResolvedValue(failMut("boom", 500));
    const { result, actHook, invalidated } = setup();
    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ deviceId: "d1", hostId: "h1", body });
      }),
    ).rejects.toThrow("boom");
    expect(invalidated()).toEqual([false, false, false]);
  });
});

describe("useIdentifyHost", () => {
  beforeEach(() => vi.resetAllMocks());

  const body = { identity_revision: 0, reason: "fresh install", new_device_name: "Laptop" };
  const keys = [["devices"], ["hosts", "h1"], ["discovery", "suggestions"]];

  function setup() {
    const hook = renderHookWithQuery(() => useIdentifyHost());
    for (const key of keys) {
      hook.queryClient.setQueryDefaults(key, { gcTime: Infinity });
      hook.queryClient.setQueryData(key, {});
    }
    const invalidated = () =>
      keys.map((key) => hook.queryClient.getQueryState(key)?.isInvalidated);
    return { ...hook, invalidated };
  }

  it("posts the reviewed revision and refreshes hosts, devices and discovery", async () => {
    mockPost.mockResolvedValue(okMut({ device_id: "d9" }));
    const { result, actHook, invalidated } = setup();
    let data: unknown;
    await actHook(async () => {
      data = await result.current.mutateAsync({ hostId: "h1", body });
    });
    expect(data).toEqual({ device_id: "d9" });
    expect(mockPost).toHaveBeenCalledWith("/hosts/{hostId}/identify", {
      params: { path: { hostId: "h1" } },
      body,
    });
    expect(invalidated()).toEqual([true, true, true]);
  });

  it.each([409, 404])("refreshes caches when the review is stale (%i)", async (status) => {
    mockPost.mockResolvedValue(failMut("changed", status));
    const { result, actHook, invalidated } = setup();
    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ hostId: "h1", body });
      }),
    ).rejects.toMatchObject({ status });
    expect(invalidated()).toEqual([true, true, true]);
  });

  it("leaves caches alone on other errors", async () => {
    mockPost.mockResolvedValue(failMut("boom", 500));
    const { result, actHook, invalidated } = setup();
    await expect(
      actHook(async () => {
        await result.current.mutateAsync({ hostId: "h1", body });
      }),
    ).rejects.toThrow("boom");
    expect(invalidated()).toEqual([false, false, false]);
  });
});

describe("duplicate device review", () => {
  beforeEach(() => vi.resetAllMocks());
  const path = "/devices/{id}/merge/{target_id}";
  const params = { path: { id: "a", target_id: "b" } };

  it("requires two distinct devices", () => {
    for (const target of ["", "a"]) {
      renderHookWithQuery(() => useDeviceMergePreview("a", target));
    }
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("loads a directional preview and keeps the reviewed version", async () => {
    const preview = { evidence_version: "version", addresses: [], shared_macs: [] };
    mockGet.mockImplementation(() => ok(preview));
    const { result, queryClient } = renderHookWithQuery(() => useDeviceMergePreview("a", "b"));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual(preview));
    expect(mockGet).toHaveBeenCalledWith(path, { params });
    expect(queryClient.getQueryData(["devices", "b", "merge", "a"])).toBeUndefined();
  });

  it("reports preview errors", async () => {
    mockGet.mockImplementation(() => fail("preview failed"));
    const { result } = renderHookWithQuery(() => useDeviceMergePreview("a", "b"));
    await waitFor(() => expect(result.current.error?.message).toContain("preview failed"));
  });

  it.each([204, 409, 500])("submits the reviewed pair and refreshes inventory on %i", async (status) => {
    mockPost.mockResolvedValue(status === 204 ? okMut(undefined) : failMut("failed", status));
    const { result, queryClient, actHook } = renderHookWithQuery(() => useMergeDevices());
    const keys = [["devices", "a"], ["devices", "b"], ["hosts"], ["discovery"]];
    for (const key of keys) {
      queryClient.setQueryDefaults(key, { gcTime: Infinity });
      queryClient.setQueryData(key, {});
    }
    await actHook(async () => {
      const request = result.current.mutateAsync({
        sourceId: "a", targetId: "b", evidenceVersion: "reviewed", reason: "same laptop",
      });
      if (status === 204) await expect(request).resolves.toBeUndefined();
      else await expect(request).rejects.toMatchObject({ status });
    });
    expect(mockPost).toHaveBeenCalledWith(path, {
      params, body: { evidence_version: "reviewed", reason: "same laptop" },
    });
    for (const key of keys) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  });
});
