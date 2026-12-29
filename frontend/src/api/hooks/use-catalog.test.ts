import { waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { markSignedIn } from "../../lib/auth";
import { deferred, renderHookWithQuery } from "../../test/utils";
import { list, details } from "../../test/fixtures/catalog.json";
import { api } from "../client";
import { useCatalog, useCatalogProduct, useProductCounts } from "./use-catalog";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const get = vi.mocked(api.GET);
const ok = (data: unknown) => Promise.resolve({
  data, error: undefined, response: new Response(null, { headers: { ETag: '"tag"' } }),
});
const fail = (status: number) => Promise.resolve({
  error: { message: "Unavailable" }, data: undefined, response: new Response(null, { status }),
});

it("reuses the list only when the server validates its ETag", async () => {
  get.mockReturnValueOnce(ok(list)).mockReturnValueOnce(fail(304));
  const { result } = renderHookWithQuery(useCatalog);
  expect(result.current.isLoading).toBe(true);
  await waitFor(() => expect(result.current.data?.products).toEqual(list.products));
  const refreshed = await result.current.refetch();
  expect(get).toHaveBeenLastCalledWith("/catalog/products", {
    cache: "no-store", headers: { "If-None-Match": '"tag"' },
  });
  expect(refreshed.data?.revision).toBe(list.revision);
});

it("loads the canonical product and both sets of public rules", async () => {
  get.mockReturnValueOnce(ok(details[1]));
  const { result } = renderHookWithQuery(() => useCatalogProduct("synology-dsm"));
  expect(result.current.isLoading).toBe(true);
  await waitFor(() => expect(result.current.data).toEqual(details[1]));
  expect(get).toHaveBeenLastCalledWith("/catalog/products/{id}", {
    params: { path: { id: "synology-dsm" } }, cache: "no-store",
  });
});

it("keeps list failures distinct from missing entries", async () => {
  get.mockReturnValueOnce(fail(503)).mockReturnValueOnce(fail(404));
  const list = renderHookWithQuery(useCatalog);
  const detail = renderHookWithQuery(() => useCatalogProduct("retired"));
  await waitFor(() => expect(list.result.current.error).toMatchObject({ status: 503 }));
  await waitFor(() => expect(detail.result.current.error).toMatchObject({ status: 404 }));
});

it.each([200, 304])("ignores a late %i from the previous session", async (status) => {
  markSignedIn();
  const pending = deferred<Awaited<ReturnType<typeof ok> | ReturnType<typeof fail>>>();
  get.mockReturnValueOnce(ok(list)).mockReturnValueOnce(pending.promise);
  const { result, queryClient } = renderHookWithQuery(useCatalog);
  await waitFor(() => expect(result.current.isSuccess).toBe(true));
  const request = result.current.refetch();
  markSignedIn();
  const next = { products: [], revision: "next", etag: null };
  queryClient.setQueryData(["catalog"], next);
  pending.resolve(await (status === 304 ? fail(304) : ok(list)));
  await request;
  expect(queryClient.getQueryData(["catalog"])).toEqual(next);
});

it("loads inventory counts independently of the product list validator", async () => {
  get.mockReturnValueOnce(ok({ gitlab: 3 }));
  const { result } = renderHookWithQuery(useProductCounts);
  expect(result.current.isLoading).toBe(true);
  await waitFor(() => expect(result.current.data).toEqual({ gitlab: 3 }));
  expect(get).toHaveBeenCalledWith("/catalog/product-counts", { cache: "no-store", signal: expect.anything() });
});

it("reports a failed count request", async () => {
  get.mockReturnValueOnce(fail(503));
  const { result } = renderHookWithQuery(useProductCounts);
  await waitFor(() => expect(result.current.error).toMatchObject({ status: 503 }));
});
