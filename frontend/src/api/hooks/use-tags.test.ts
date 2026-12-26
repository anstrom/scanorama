import { act, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { apiFetch } from "../client";
import { useTags, useUpdateHostTags } from "./use-tags";

vi.mock("../client", () => ({ apiFetch: vi.fn() }));
const mockFetch = vi.mocked(apiFetch);

const refused = () =>
  Response.json({ error: "Bad Request", message: "too long" }, { status: 400 });

beforeEach(() => vi.clearAllMocks());

describe("useTags", () => {
  it("returns the tags in use", async () => {
    mockFetch.mockResolvedValue(Response.json({ tags: ["prod", "web"] }));
    const { result } = renderHookWithQuery(() => useTags());
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual(["prod", "web"]));
  });

  it("reports a failed request", async () => {
    mockFetch.mockResolvedValue(refused());
    const { result } = renderHookWithQuery(() => useTags());
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

describe("useUpdateHostTags", () => {
  function setup() {
    const view = renderHookWithQuery(() => useUpdateHostTags("h1"));
    const { queryClient } = view;
    queryClient.setDefaultOptions({ queries: { gcTime: Infinity } });
    queryClient.setQueryData(["hosts", "h1"], { id: "h1", notes: "kept", tags: ["prod"] });
    queryClient.setQueryData(["hosts", { page: 1 }], {
      data: [{ id: "h1", tags: ["prod"] }, { id: "h2", tags: ["db"] }],
      pagination: { page: 1 },
    });
    queryClient.setQueryData(["hosts", "h1", "scans", {}], { data: [{ id: "h1" }] });
    return view;
  }

  it("writes the tags the server stored to the cached host and host lists", async () => {
    mockFetch.mockResolvedValue(Response.json({ id: "h1", tags: ["prod", "web"] }));
    const { result, queryClient } = setup();
    await act(() => result.current.mutateAsync(["prod", " web "]));

    const [url, init] = mockFetch.mock.calls[0];
    expect(url).toMatch(/\/hosts\/h1\/tags$/);
    expect(init).toMatchObject({ method: "PUT", body: '{"tags":["prod"," web "]}' });
    expect(queryClient.getQueryData(["hosts", "h1"])).toEqual({
      id: "h1", notes: "kept", tags: ["prod", "web"],
    });
    expect(queryClient.getQueryData(["hosts", { page: 1 }])).toEqual({
      data: [{ id: "h1", tags: ["prod", "web"] }, { id: "h2", tags: ["db"] }],
      pagination: { page: 1 },
    });
    expect(queryClient.getQueryData(["hosts", "h1", "scans", {}])).toEqual({
      data: [{ id: "h1" }],
    });
    expect(queryClient.getQueryState(["hosts", "h1"])?.isInvalidated).toBe(true);
  });

  it("clears the cached tags when the server leaves an empty list out", async () => {
    mockFetch.mockResolvedValue(Response.json({ id: "h1" }));
    const { result, queryClient } = setup();
    await act(() => result.current.mutateAsync([]));
    expect(queryClient.getQueryData(["hosts", "h1"])).toMatchObject({ tags: [] });
  });

  it("drops a host request that was sent before the save", async () => {
    mockFetch.mockResolvedValue(Response.json({ id: "h1", tags: ["prod", "web"] }));
    const { result, queryClient } = setup();
    let answer!: (host: unknown) => void;
    const stale = queryClient
      .fetchQuery({
        queryKey: ["hosts", "h1"],
        queryFn: () => new Promise((resolve) => { answer = resolve; }),
      })
      .catch(() => undefined);
    await act(() => result.current.mutateAsync(["prod", "web"]));
    answer({ id: "h1", tags: ["prod"] });
    await stale;
    expect(queryClient.getQueryData(["hosts", "h1"])).toMatchObject({ tags: ["prod", "web"] });
  });

  it("keeps the cached tags and asks for the host again when the save fails", async () => {
    mockFetch.mockResolvedValue(refused());
    const { result, queryClient } = setup();
    await act(() =>
      expect(result.current.mutateAsync(["prod", "bad"])).rejects.toMatchObject({
        name: "ApiError",
        status: 400,
        message: "too long",
      }),
    );
    expect(queryClient.getQueryData(["hosts", "h1"])).toMatchObject({ tags: ["prod"] });
    // An error may also mean the save went through and only the answer failed.
    expect(queryClient.getQueryState(["hosts", "h1"])?.isInvalidated).toBe(true);
  });

  it("exposes the tags being saved to every component on the host", async () => {
    let answer!: (res: Response) => void;
    mockFetch.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
    const { result } = renderHookWithQuery(() => ({
      update: useUpdateHostTags("h1"),
      same: useUpdateHostTags("h1"),
      other: useUpdateHostTags("h2"),
    }));
    let save!: Promise<unknown>;
    act(() => { save = result.current.update.mutateAsync(["web"]); });
    await waitFor(() => expect(result.current.same.savingTags).toEqual(["web"]));
    expect(result.current.other.savingTags).toBeUndefined();

    await act(async () => { answer(Response.json({ id: "h1", tags: ["web"] })); await save; });
    await waitFor(() => expect(result.current.same.savingTags).toBeUndefined());
  });
});
