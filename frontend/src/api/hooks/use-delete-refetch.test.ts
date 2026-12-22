import { act, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { useProfiles, useProfile, useProfileStats, useDeleteProfile } from "./use-profiles";
import { useGroups, useGroupMembers, useDeleteGroup } from "./use-groups";

// Deleting from an open drawer must refresh the list without asking for the
// deleted item again, which would 404.

vi.mock("../client", () => ({
  api: { GET: vi.fn(), DELETE: vi.fn() },
  apiFetch: vi.fn(),
}));

import { api, apiFetch } from "../client";

const get = vi.mocked(api.GET);
const del = vi.mocked(api.DELETE);
const fetcher = vi.mocked(apiFetch);

const fetchedUrls = () => fetcher.mock.calls.map(([url, init]) => `${init?.method ?? "GET"} ${url}`);

beforeEach(() => {
  get.mockReset().mockResolvedValue({ data: {}, response: new Response() } as never);
  del.mockReset().mockResolvedValue({ response: new Response() } as never);
  fetcher
    .mockReset()
    .mockImplementation(async (_url, init) =>
      init?.method === "DELETE"
        ? new Response(null, { status: 204 })
        : new Response(JSON.stringify({ groups: [], data: [] })),
    );
});

describe("useDeleteProfile", () => {
  it("refetches the list but nothing of the deleted profile", async () => {
    const { result } = renderHookWithQuery(() => ({
      list: useProfiles(),
      one: useProfile("p1"),
      stats: useProfileStats("p1"),
      remove: useDeleteProfile(),
    }));
    await waitFor(() => {
      expect(result.current.list.isSuccess).toBe(true);
      expect(result.current.one.isSuccess).toBe(true);
      expect(result.current.stats.isSuccess).toBe(true);
    });
    get.mockClear();
    fetcher.mockClear();

    await act(() => result.current.remove.mutateAsync("p1"));

    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    expect(get.mock.calls[0][0]).toBe("/profiles");
    expect(fetcher).not.toHaveBeenCalled();
  });
});

describe("useDeleteGroup", () => {
  it("refetches the list but not the deleted group's members", async () => {
    const { result } = renderHookWithQuery(() => ({
      list: useGroups(),
      members: useGroupMembers("g1"),
      remove: useDeleteGroup(),
    }));
    await waitFor(() => {
      expect(result.current.list.isSuccess).toBe(true);
      expect(result.current.members.isSuccess).toBe(true);
    });
    fetcher.mockClear();

    await act(() => result.current.remove.mutateAsync("g1"));

    await waitFor(() => expect(fetchedUrls()).toHaveLength(2));
    expect(fetchedUrls()).toEqual(["DELETE /api/v1/groups/g1", "GET /api/v1/groups"]);
  });
});
