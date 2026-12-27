import { act, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import {
  useAddManualIdentity,
  useDecideIdentity,
  useHostIdentities,
  useIdentityCatalog,
} from "./use-identities";

vi.mock("../client", () => ({ api: { GET: vi.fn(), POST: vi.fn() } }));
const get = vi.mocked(api.GET);
const post = vi.mocked(api.POST);

const key = ["hosts", "one", "identities"];
const empty = { current: [], findings: [], decisions: [], history: [] };
const ok = (data: unknown) =>
  Promise.resolve({ data, error: undefined, response: new Response() }) as never;
const fail = (status = 503) =>
  Promise.resolve({
    data: undefined,
    error: { message: "Unavailable" },
    response: new Response(null, { status }),
  }) as never;
const path = { params: { path: { id: "one" } } };
const decision = {
  basis_observation: "obs-1",
  product: "gitlab",
  component: "application",
  field: "identity" as const,
  verdict: "confirmed" as const,
};

beforeEach(() => {
  get.mockReset();
  post.mockReset();
});

describe("identity queries", () => {
  it("loads a host's identities and turns null lists into empty ones", async () => {
    get.mockReturnValueOnce(
      ok({ current: null, findings: null, decisions: null, history: null }),
    );
    const { result } = renderHookWithQuery(() => useHostIdentities("one"));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual(empty));
    expect(get).toHaveBeenCalledWith("/hosts/{id}/identities", path);
  });

  it("does not ask without a host", () => {
    renderHookWithQuery(() => useHostIdentities(""));
    expect(get).not.toHaveBeenCalled();
  });

  it("loads the catalog's products", async () => {
    const product = { id: "gitlab", name: "GitLab", kind: "software", vendor: "GitLab" };
    get.mockReturnValueOnce(ok({ products: [product] }));
    const { result } = renderHookWithQuery(useIdentityCatalog);
    await waitFor(() => expect(result.current.data).toEqual([product]));
    expect(get).toHaveBeenCalledWith("/identity/catalog");
  });

  it("does not fetch the identity catalog when disabled", () => {
    const { result } = renderHookWithQuery(() => useIdentityCatalog(false));
    expect(result.current.fetchStatus).toBe("idle");
    expect(get).not.toHaveBeenCalled();
  });

  it("reports failures", async () => {
    get.mockImplementation(() => fail());
    const host = renderHookWithQuery(() => useHostIdentities("one"));
    const catalog = renderHookWithQuery(useIdentityCatalog);
    await waitFor(() =>
      expect(host.result.current.error?.message).toBe("Unavailable"),
    );
    await waitFor(() =>
      expect(catalog.result.current.error?.message).toBe("Unavailable"),
    );
  });
});

describe("identity writes", () => {
  const saved = { ...empty, decisions: [{ id: "decision-1" }] };

  it("sends a decision and shows the answered state without a refetch", async () => {
    post.mockReturnValueOnce(ok(saved));
    const { result, queryClient } = renderHookWithQuery(() =>
      useDecideIdentity("one"),
    );
    queryClient.setQueryDefaults(["hosts"], { gcTime: Infinity });
    queryClient.setQueryData(["hosts", {}], {});
    queryClient.setQueryData(["hosts", "one"], {});
    await act(() => result.current.mutateAsync(decision));
    expect(post).toHaveBeenCalledExactlyOnceWith(
      "/hosts/{id}/identities/decisions",
      { ...path, body: decision },
    );
    expect(queryClient.getQueryData(key)).toEqual(saved);
    expect(queryClient.getQueryState(["hosts", {}])?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(["hosts", "one"])?.isInvalidated).toBe(true);
    expect(get).not.toHaveBeenCalled();
  });

  it("sends a manual product", async () => {
    post.mockReturnValueOnce(ok(saved));
    const { result, queryClient } = renderHookWithQuery(() =>
      useAddManualIdentity("one"),
    );
    queryClient.setQueryDefaults(["hosts"], { gcTime: Infinity });
    queryClient.setQueryData(["hosts", {}], {});
    queryClient.setQueryData(["hosts", "one"], {});
    await act(() =>
      result.current.mutateAsync({ product: "gitlab", version: "17.8.2" }),
    );
    expect(post).toHaveBeenCalledExactlyOnceWith(
      "/hosts/{id}/identities/manual",
      { ...path, body: { product: "gitlab", version: "17.8.2" } },
    );
    expect(queryClient.getQueryData(key)).toEqual(saved);
    expect(queryClient.getQueryState(["hosts", {}])?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(["hosts", "one"])?.isInvalidated).toBe(true);
  });

  it("reports a refused write and refetches the host", async () => {
    post.mockImplementation(() => fail(400));
    const { result, queryClient } = renderHookWithQuery(() => ({
      decide: useDecideIdentity("one"),
      add: useAddManualIdentity("one"),
    }));
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await act(async () => {
      await expect(result.current.decide.mutateAsync(decision)).rejects.toThrow(
        "Unavailable",
      );
      await expect(
        result.current.add.mutateAsync({ product: "gitlab" }),
      ).rejects.toThrow("Unavailable");
    });
    expect(invalidate).toHaveBeenCalledTimes(2);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: key });
  });
});
