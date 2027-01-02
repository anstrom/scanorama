import { waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { useAPIKeyActions, useAPIKeys } from "./use-api-keys";

vi.mock("../client", () => import("../../test/api"));
import { api } from "../../test/api";

const ok = (data?: unknown) => ({ data, error: undefined, response: new Response() });
const fail = () => ({ data: undefined, error: { message: "Unavailable" }, response: new Response(null, { status: 503 }) });

beforeEach(() => vi.resetAllMocks());

describe("useAPIKeys", () => {
  it("loads metadata without using the browser cache", async () => {
    const data = { keys: [{ id: "fixture-id", name: "Example dashboard", role: "readonly" }], config_key_count: 2 };
    api.GET.mockResolvedValue(ok(data));
    const { result } = renderHookWithQuery(useAPIKeys);
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data).toEqual(data));
    expect(api.GET).toHaveBeenCalledWith("/apikeys", expect.objectContaining({ cache: "no-store" }));
  });

  it("reports request failures", async () => {
    api.GET.mockResolvedValue(fail());
    const { result } = renderHookWithQuery(useAPIKeys);
    await waitFor(() => expect(result.current.error?.message).toBe("Unavailable"));
  });
});

it("returns the new key without retaining it in the query client", async () => {
  const body = { name: "Example dashboard", role: "readonly" } as const;
  api.POST.mockResolvedValue(ok({ key: "fake-key-from-create" }));
  const { result, queryClient } = renderHookWithQuery(useAPIKeyActions);
  await expect(result.current.create(body)).resolves.toBe("fake-key-from-create");
  expect(api.POST).toHaveBeenCalledWith("/apikeys", { body, cache: "no-store" });
  expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
  expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
});
