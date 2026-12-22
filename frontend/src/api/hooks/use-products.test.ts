import { waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useHostProducts, useProducts } from "./use-products";

vi.mock("../client", () => ({ api: { GET: vi.fn() } }));
const get = vi.mocked(api.GET);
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
