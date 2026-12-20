import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import {
  useDecideHostIdentityMatch,
  useHostIdentityDecisions,
  useHostIdentityMatches,
} from "./use-host-identity-matches";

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

describe("useHostIdentityDecisions", () => {
  const path = "/hosts/{hostId}/identity-decisions";
  beforeEach(() => vi.resetAllMocks());

  it("requests five decisions per page and keeps both addresses and the evidence", async () => {
    const decision = {
      id: "d1",
      action: "merge",
      actor_kind: "oidc",
      decided_at: "2026-03-02T10:15:00Z",
      superseded_at: "2026-04-01T00:00:00Z",
      created_device: false,
      result_device_id: "device-1",
      result_device_name: "Printer",
      selected: { host_id: "a", ip_address: "192.0.2.5" },
      other: { host_id: "b", ip_address: "192.0.2.10", device_id: "device-1", device_name: "Printer" },
      shared: [{ kind: "name", values: ["printer.local"] }],
      differences: [{ kind: "mac", values: ["aa"], other_values: ["bb"] }],
    };
    mockGet.mockReturnValue(ok({ data: [decision], pagination: { total_pages: 3 } }));
    const { result } = renderHookWithQuery(() => useHostIdentityDecisions("a", 2));

    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith(path, {
      params: { path: { hostId: "a" }, query: { page: 2, page_size: 5 } },
      signal: expect.any(AbortSignal),
    });
    expect(result.current.data?.data).toEqual([decision]);
    expect(result.current.data?.pagination?.total_pages).toBe(3);
  });

  it("does not carry decisions across pages or hosts", async () => {
    mockGet
      .mockReturnValueOnce(ok({ data: [{ id: "c" }] }))
      .mockReturnValueOnce(ok({ data: [{ id: "d" }] }))
      .mockReturnValueOnce(ok({ data: [] }));
    let host = "a";
    let page = 1;
    const { result, rerender } = renderHookWithQuery(() =>
      useHostIdentityDecisions(host, page),
    );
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
    const { result } = renderHookWithQuery(() => useHostIdentityDecisions("a", 1));
    await waitFor(() =>
      expect(result.current.error).toMatchObject({ status: 404, message: "Host not found" }),
    );
    expect(result.current.data).toBeUndefined();
  });

  it("skips an empty host ID", () => {
    const { result } = renderHookWithQuery(() => useHostIdentityDecisions("", 1));
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it.each([
    ["an accepted", 204, undefined],
    ["a refused", 409, { message: "comparison changed" }],
  ])("reloads after %s decision on a match", async (_name, status, error) => {
    mockGet
      .mockReturnValueOnce(ok({ data: [] }))
      .mockReturnValue(ok({ data: [{ id: "d1" }] }));
    mockPost.mockReturnValue(decided(status, error));
    const { result, actHook } = renderHookWithQuery(() => ({
      history: useHostIdentityDecisions("a", 1),
      decide: useDecideHostIdentityMatch(),
    }));
    await waitFor(() => expect(result.current.history.data?.data).toEqual([]));
    await actHook(async () => {
      await result.current.decide
        .mutateAsync({ hostId: "a", otherId: "b", action: "merge", evidenceVersion: "v1" })
        .catch(() => undefined);
    });
    await waitFor(() => expect(result.current.history.data?.data?.[0].id).toBe("d1"));
    expect(mockGet).toHaveBeenCalledTimes(2);
  });
});

describe("useDecideHostIdentityMatch", () => {
  const path = "/hosts/{hostId}/identity-matches/{otherId}/decision";
  const stale = ["hosts", "devices", "discovery"];
  beforeEach(() => vi.resetAllMocks());

  function setup() {
    const rendered = renderHookWithQuery(() => useDecideHostIdentityMatch());
    const invalidate = vi.spyOn(rendered.queryClient, "invalidateQueries");
    const invalidated = () => invalidate.mock.calls.map(([filters]) => filters?.queryKey?.[0]);
    return { ...rendered, invalidated };
  }

  it("stays pending until the server acknowledges the decision", async () => {
    let resolve!: (result: ReturnType<typeof decided>) => void;
    mockPost.mockReturnValue(new Promise((done) => { resolve = done; }));
    const { result, actHook } = setup();
    await actHook(async () => {
      result.current.mutate({ hostId: "a", otherId: "b", action: "keep_separate", evidenceVersion: "v1" });
    });
    await waitFor(() => expect(result.current.isPending).toBe(true));
    await actHook(async () => { resolve(decided()); });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.isPending).toBe(false);
  });

  it("posts a merge with the reviewed version and the new device name", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook, invalidated } = setup();
    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "a", otherId: "b", action: "merge", evidenceVersion: "v1", deviceName: "Printer",
      });
    });
    expect(mockPost).toHaveBeenCalledWith(path, {
      params: { path: { hostId: "a", otherId: "b" } },
      body: { action: "merge", evidence_version: "v1", device_name: "Printer" },
    });
    expect(invalidated().sort()).toEqual([...stale].sort());
  });

  it("leaves the device name out when none is given", async () => {
    mockPost.mockReturnValue(decided());
    const { result, actHook } = setup();
    await actHook(async () => {
      await result.current.mutateAsync({
        hostId: "a", otherId: "b", action: "keep_separate", evidenceVersion: "v2",
      });
    });
    expect(mockPost).toHaveBeenCalledWith(path, {
      params: { path: { hostId: "a", otherId: "b" } },
      body: { action: "keep_separate", evidence_version: "v2" },
    });
  });

  it("surfaces a changed comparison as a 409 and still refreshes", async () => {
    mockPost.mockReturnValue(decided(409, { message: "comparison changed" }));
    const { result, actHook, invalidated } = setup();
    let caught: unknown;
    await actHook(async () => {
      await result.current
        .mutateAsync({ hostId: "a", otherId: "b", action: "merge", evidenceVersion: "old" })
        .catch((error: unknown) => { caught = error; });
    });
    expect(caught).toMatchObject({ status: 409, message: "comparison changed" });
    expect(invalidated().sort()).toEqual([...stale].sort());
  });
});
