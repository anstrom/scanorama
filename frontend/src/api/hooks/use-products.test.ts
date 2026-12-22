import { waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import {
  useClearHostProduct,
  useHostProducts,
  useProducts,
  useSetHostProduct,
} from "./use-products";

vi.mock("../client", () => ({
  api: { GET: vi.fn(), PUT: vi.fn(), DELETE: vi.fn() },
}));
const get = vi.mocked(api.GET);
const put = vi.mocked(api.PUT);
const del = vi.mocked(api.DELETE);
const ok = (data: unknown) =>
  Promise.resolve({ data, error: undefined, response: new Response() });
const fail = () =>
  Promise.resolve({
    data: undefined,
    error: { message: "Unavailable" },
    response: new Response(null, { status: 503 }),
  });

describe("product queries", () => {
  it("loads the catalog", async () => {
    get.mockReturnValueOnce(ok({ products: [], schema_version: 1 }));
    const { result } = renderHookWithQuery(useProducts);
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.schema_version).toBe(1));
    expect(get).toHaveBeenCalledWith("/products");
  });

  it("requests evidence for only the selected host", async () => {
    get.mockReturnValueOnce(ok({ product_id: "device" }));
    const { result } = renderHookWithQuery(() => useHostProducts("one"));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.product_id).toBe("device"));
    expect(get).toHaveBeenCalledWith("/hosts/{id}/products", {
      params: { path: { id: "one" } },
    });
  });

  it("reports catalog and evidence failures", async () => {
    get.mockReturnValueOnce(fail()).mockReturnValueOnce(fail());
    const catalog = renderHookWithQuery(useProducts);
    const host = renderHookWithQuery(() => useHostProducts("one"));
    await waitFor(() =>
      expect(catalog.result.current.error?.message).toBe("Unavailable"),
    );
    await waitFor(() =>
      expect(host.result.current.error?.message).toBe("Unavailable"),
    );
  });
});

describe("host product answers", () => {
  const key = ["hosts", "one", "products"];
  const answer = { status: "confirmed" as const, product_id: "device" };

  it("saves an answer and refreshes that host's match", async () => {
    put.mockReturnValueOnce(ok({ status: "confirmed" }) as never);
    const { result, queryClient } = renderHookWithQuery(useSetHostProduct);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    const saved = await result.current.mutateAsync({ hostId: "one", answer });
    expect(saved).toEqual({ status: "confirmed" });
    expect(put).toHaveBeenCalledWith("/hosts/{id}/product", {
      params: { path: { id: "one" } },
      body: answer,
    });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: key });
  });

  it("clears an answer and refreshes that host's match", async () => {
    del.mockReturnValueOnce(ok(undefined) as never);
    const { result, queryClient } = renderHookWithQuery(useClearHostProduct);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await result.current.mutateAsync("one");
    expect(del).toHaveBeenCalledWith("/hosts/{id}/product", {
      params: { path: { id: "one" } },
    });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: key });
  });

  it("reports failures", async () => {
    put.mockReturnValueOnce(fail() as never);
    del.mockReturnValueOnce(fail() as never);
    const set = renderHookWithQuery(useSetHostProduct);
    const clear = renderHookWithQuery(useClearHostProduct);
    await expect(
      set.result.current.mutateAsync({ hostId: "one", answer }),
    ).rejects.toThrow("Unavailable");
    await expect(clear.result.current.mutateAsync("one")).rejects.toThrow(
      "Unavailable",
    );
  });
});
