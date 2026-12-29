import { describe, it, expect, vi, beforeEach } from "vitest";
import { waitFor, act } from "@testing-library/react";
import { renderHookWithQuery } from "../../test/utils";
import {
  useHostDecisionPreview,
  useHostIPHistory,
  useHostMACConflicts,
  useResolveHostMACConflict,
  useHostDuplicates,
  useMergeHosts,
  useDismissHostDuplicate,
} from "./use-host-dhcp-identity";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
    POST: vi.fn(),
  },
}));

import { api } from "../client";

const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);

const ok = (data: unknown) =>
  Promise.resolve({ data, error: undefined, response: new Response(null, { status: 200 }) });
const fail = (msg = "error", status = 500) =>
  Promise.resolve({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status }),
  });

beforeEach(() => {
  vi.clearAllMocks();
});

describe("useHostDecisionPreview", () => {
  const request = { action: "merge", source_host_id: "other" } as const;
  it("previews without posting to the merge endpoint", async () => {
    const preview = { result: { ip_address: "192.0.2.11" } };
    mockPost.mockReturnValueOnce(ok(preview) as never);
    const { result } = renderHookWithQuery(() => useHostDecisionPreview("host", request));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual(preview));
    expect(mockPost).toHaveBeenCalledWith("/hosts/{id}/identity-preview", expect.objectContaining({
      params: { path: { id: "host" } }, body: request,
    }));
  });

  it("surfaces refused decisions", async () => {
    mockPost.mockReturnValueOnce(fail("already owned", 409) as never);
    const { result } = renderHookWithQuery(() => useHostDecisionPreview("host", request));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

describe("useHostIPHistory", () => {
  it("fetches IP history entries for a host", async () => {
    const entries = [
      { id: "1", host_id: "h1", ip_address: "192.168.1.50", is_current: true },
    ];
    mockGet.mockReturnValueOnce(ok(entries) as never);

    const { result } = renderHookWithQuery(() => useHostIPHistory("h1"));
    expect(result.current.isLoading).toBe(true);

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(entries);
    expect(mockGet).toHaveBeenCalledWith("/hosts/{id}/ip-history", {
      params: { path: { id: "h1" } },
    });
  });

  it("surfaces errors", async () => {
    mockGet.mockReturnValueOnce(fail("boom", 500) as never);
    const { result } = renderHookWithQuery(() => useHostIPHistory("h1"));
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

describe("useHostMACConflicts & useResolveHostMACConflict", () => {
  it("fetches MAC conflicts and resolves them", async () => {
    const conflicts = [
      { host_id: "h1", reported_mac: "11:22:33:44:55:66", vendor: "Dell" },
    ];
    mockGet.mockReturnValueOnce(ok(conflicts) as never);
    mockPost.mockReturnValueOnce(
      ok({ action: "same_host", host_id: "h1" }) as never,
    );

    const { result } = renderHookWithQuery(() => useHostMACConflicts("h1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(conflicts);

    const { result: mut } = renderHookWithQuery(() => useResolveHostMACConflict());
    await act(async () => {
      const res = await mut.current.mutateAsync({
        hostId: "h1",
        mac: "11:22:33:44:55:66",
        action: "same_host",
      });
      expect(res?.action).toBe("same_host");
    });
    expect(mockPost).toHaveBeenCalledWith(
      "/hosts/{id}/mac-conflicts/{mac}/resolve",
      {
        params: { path: { id: "h1", mac: "11:22:33:44:55:66" } },
        body: { action: "same_host" },
      },
    );
  });
});

describe("useHostDuplicates, useMergeHosts & useDismissHostDuplicate", () => {
  it("fetches duplicates, merges, and dismisses", async () => {
    const dups = [
      {
        host_id: "h2",
        ip_address: "192.168.1.99",
        status: "up",
        signals: [{ kind: "ssh_key", values: ["SHA256:abc"] }],
      },
    ];
    mockGet.mockReturnValueOnce(ok(dups) as never);
    mockPost.mockReturnValueOnce(
      ok({ target_host_id: "h1", source_host_id: "h2" }) as never,
    );
    mockPost.mockReturnValueOnce(
      Promise.resolve({ data: undefined, error: undefined, response: new Response(null, { status: 204 }) }) as never,
    );

    const { result } = renderHookWithQuery(() => useHostDuplicates("h1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(dups);

    const { result: merge, queryClient } = renderHookWithQuery(() => useMergeHosts());
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await act(async () => {
      await merge.current.mutateAsync({ targetHostId: "h1", sourceHostId: "h2" });
    });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["stats"] });
    expect(mockPost).toHaveBeenCalledWith("/hosts/{id}/merge", {
      params: { path: { id: "h1" } },
      body: { source_host_id: "h2" },
    });

    const { result: dismiss } = renderHookWithQuery(() => useDismissHostDuplicate());
    await act(async () => {
      await dismiss.current.mutateAsync({ hostId: "h1", otherId: "h2" });
    });
    expect(mockPost).toHaveBeenCalledWith(
      "/hosts/{id}/duplicates/{otherId}/dismiss",
      { params: { path: { id: "h1", otherId: "h2" } } },
    );
  });
});
