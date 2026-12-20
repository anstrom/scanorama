import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import {
  useHostAddressCandidates,
  useHostAddressDecisions,
  useDecideHostAddressCandidate,
} from "./use-host-address-candidates";
import { useHost } from "./use-hosts";

vi.mock("../client", () => ({ api: { GET: vi.fn(), POST: vi.fn() } }));
const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);
const decided = (status = 204, error?: { message: string }) =>
  Promise.resolve({
    data: undefined,
    error,
    response: new Response(null, { status }),
  }) as ReturnType<typeof mockPost>;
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

describe("useHostAddressDecisions", () => {
  beforeEach(() => vi.resetAllMocks());

  it("requests five decisions per page under the host's key", async () => {
    const decision = {
      candidate_id: "c1",
      ip_address: "192.0.2.5",
      incumbent_device_id: "device-1",
      action: "keep_separate",
      incumbent_mac: "02:00:00:00:00:01",
      candidate_mac: "02:00:00:00:00:02",
      report: { observation_kind: "scan", observer_name: "lab-agent", observed_at: "2026-02-01T00:00:00Z" },
      actor_kind: "oidc",
      decided_at: "2026-02-02T00:00:00Z",
    };
    mockGet.mockReturnValue(ok({ data: [decision], pagination: { total_pages: 2 } }));
    const { result, queryClient } = renderHookWithQuery(() => useHostAddressDecisions("a", 2));

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/hosts/{hostId}/address-decisions", {
      params: { path: { hostId: "a" }, query: { page: 2, page_size: 5 } },
      signal: expect.any(AbortSignal),
    });
    expect(result.current.data?.data).toEqual([decision]);
    expect(result.current.data?.pagination?.total_pages).toBe(2);
    expect(
      queryClient.getQueryData(["hosts", "a", "address-decisions", { page: 2, page_size: 5 }]),
    ).toBeDefined();
  });

  it("does not carry decisions across hosts", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ candidate_id: "c" }] }))
      .mockReturnValueOnce(ok({ data: [] }));
    let host = "a";
    const { result, rerender } = renderHookWithQuery(() => useHostAddressDecisions(host, 1));
    await waitFor(() => expect(result.current.data?.data?.[0].candidate_id).toBe("c"));
    host = "b";
    rerender();
    expect(result.current.data).toBeUndefined();
    await waitFor(() => expect(result.current.data?.data).toEqual([]));
  });

  it("surfaces a missing host as an error", async () => {
    mockGet.mockReturnValue(fail("Host not found"));
    const { result } = renderHookWithQuery(() => useHostAddressDecisions("a", 1));
    await waitFor(() =>
      expect(result.current.error).toMatchObject({ status: 404, message: "Host not found" }),
    );
  });

  it("skips an empty host ID", () => {
    const { result } = renderHookWithQuery(() => useHostAddressDecisions("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("reloads after a decision", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [] }))
      .mockReturnValue(ok({ data: [{ candidate_id: "c1", action: "keep_separate" }] }));
    mockPost.mockReturnValue(decided());
    const { result, actHook } = renderHookWithQuery(() => ({
      history: useHostAddressDecisions("a", 1),
      keep: useDecideHostAddressCandidate(),
    }));
    await waitFor(() => expect(result.current.history.data?.data).toEqual([]));
    await actHook(async () => {
      await result.current.keep.mutateAsync({ hostId: "a", candidateId: "c1", action: "keep_separate", evidenceVersion: "v1" });
    });
    await waitFor(() => expect(result.current.history.data?.data).toHaveLength(1));
  });
});

describe("useDecideHostAddressCandidate", () => {
  const path = "/hosts/{hostId}/address-candidates/{candidateId}/decision";
  const decision = { hostId: "a", candidateId: "c1", action: "keep_separate" as const, evidenceVersion: "ab".repeat(32) };
  beforeEach(() => vi.resetAllMocks());

  it("posts keep_separate with the reviewed version and refreshes host data", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDecideHostAddressCandidate());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => {
      await result.current.mutateAsync(decision);
    });
    expect(mockPost).toHaveBeenCalledExactlyOnceWith(path, {
      params: { path: { hostId: "a", candidateId: "c1" } },
      body: { action: "keep_separate", evidence_version: "ab".repeat(32) },
    });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["hosts"] });
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: ["devices"] });
  });

  it("posts merge with the reviewed version and refreshes hosts, devices and inventory", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDecideHostAddressCandidate());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => {
      await result.current.mutateAsync({ ...decision, action: "merge" });
    });
    expect(mockPost).toHaveBeenCalledExactlyOnceWith(path, {
      params: { path: { hostId: "a", candidateId: "c1" } },
      body: { action: "merge", evidence_version: "ab".repeat(32) },
    });
    for (const key of ["hosts", "devices", "discovery", "stats"]) {
      expect(invalidate).toHaveBeenCalledWith({ queryKey: [key] });
    }
  });

  it("refreshes devices after a refused merge", async () => {
    mockPost.mockReturnValue(decided(409, { message: "comparison changed" }));
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDecideHostAddressCandidate());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    let caught: unknown;
    await actHook(async () => {
      await result.current.mutateAsync({ ...decision, action: "merge" }).catch((error: unknown) => {
        caught = error;
      });
    });
    expect(caught).toMatchObject({ status: 409, message: "comparison changed" });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["hosts"] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["devices"] });
  });

  const inventories = [
    "hosts", "devices", "discovery", "stats", "groups", "networks",
    "ports", "services", "tags", "search", "smart-scan", "certificates",
  ];

  it("posts replace with the reviewed version and the exact confirmed MAC", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDecideHostAddressCandidate());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => {
      await result.current.mutateAsync({ ...decision, action: "replace", confirmedMac: "02:00:00:00:00:0a" });
    });
    expect(mockPost).toHaveBeenCalledExactlyOnceWith(path, {
      params: { path: { hostId: "a", candidateId: "c1" } },
      body: { action: "replace", evidence_version: "ab".repeat(32), confirmed_mac: "02:00:00:00:00:0a" },
    });
    for (const key of inventories) {
      expect(invalidate).toHaveBeenCalledWith({ queryKey: [key] });
    }
  });

  it("does not send a confirmed MAC with other actions", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook } = renderHookWithQuery(() => useDecideHostAddressCandidate());
    await actHook(async () => {
      await result.current.mutateAsync({ ...decision, action: "merge" });
    });
    expect(JSON.stringify(mockPost.mock.calls[0])).not.toContain("confirmed_mac");
  });

  it.each(["replace", "merge", "keep_separate"] as const)(
    "refreshes current inventories when %s loses to a replacement",
    async (action) => {
      mockPost.mockReturnValue(decided(409, { message: "comparison changed" }));
      const { result, actHook, queryClient } = renderHookWithQuery(() => useDecideHostAddressCandidate());
      const invalidate = vi.spyOn(queryClient, "invalidateQueries");
      let caught: unknown;
      await actHook(async () => {
        await result.current
          .mutateAsync(action === "replace"
            ? { ...decision, action, confirmedMac: "02:00:00:00:00:0a" }
            : { ...decision, action })
          .catch((error: unknown) => { caught = error; });
      });
      expect(caught).toMatchObject({ status: 409 });
      for (const key of inventories) {
        expect(invalidate).toHaveBeenCalledWith({ queryKey: [key] });
      }
    },
  );

  it("reloads the host detail after a replace so it shows as historical", async () => {
    mockGet
      .mockReturnValueOnce(ok({ id: "a", ip_address: "192.0.2.5" }))
      .mockReturnValue(ok({ id: "a", ip_address: "192.0.2.5", retired_at: "2026-12-01T00:00:00Z", current_host_id: "b" }));
    mockPost.mockReturnValue(decided());
    const { result, actHook } = renderHookWithQuery(() => ({
      host: useHost("a"),
      decide: useDecideHostAddressCandidate(),
    }));
    await waitFor(() => expect(result.current.host.data?.id).toBe("a"));
    expect(result.current.host.data?.retired_at).toBeUndefined();
    await actHook(async () => {
      await result.current.decide.mutateAsync({ ...decision, action: "replace", confirmedMac: "02:00:00:00:00:0a" });
    });
    await waitFor(() => expect(result.current.host.data?.retired_at).toBe("2026-12-01T00:00:00Z"));
    expect(result.current.host.data?.current_host_id).toBe("b");
  });

  it.each([409, 404])("surfaces a %i and still reloads the candidates", async (status) => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ id: "c1" }] }))
      .mockReturnValue(ok({ data: [] }));
    mockPost.mockReturnValue(decided(status, { message: "comparison changed" }));
    const { result, actHook } = renderHookWithQuery(() => ({
      list: useHostAddressCandidates("a", 1),
      keep: useDecideHostAddressCandidate(),
    }));
    await waitFor(() => expect(result.current.list.data?.data).toHaveLength(1));
    let caught: unknown;
    await actHook(async () => {
      await result.current.keep.mutateAsync(decision).catch((error: unknown) => { caught = error; });
    });
    expect(caught).toMatchObject({ status, message: "comparison changed" });
    await waitFor(() => expect(result.current.list.data?.data).toEqual([]));
    expect(mockGet).toHaveBeenCalledTimes(2);
  });
});
