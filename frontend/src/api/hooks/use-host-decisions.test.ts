import { waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import fixtures from "../../../../test/fixtures/identity/requests.json";
import { useDecideIdentity, useHostDecisions, type DecisionRequest } from "./use-host-decisions";

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock("../client", () => ({ api: { GET: get, POST: post } }));
const path = "/hosts/{hostId}/identity/decisions";
const params = { path: { hostId: "device" } };
const example = (name: string) => fixtures.requests.find((item) => item.name === name)!;
function reply(name: string) {
  const { status, body } = example(name).response;
  return { response: new Response(null, { status }), ...(status === 200 ? { data: body } : { error: body }) };
}

beforeEach(() => vi.resetAllMocks());

it("reads one page of the shared history without browser caching", async () => {
  get.mockResolvedValue(reply("decision-history"));
  const { result } = renderHookWithQuery(() => useHostDecisions("device", 1));
  expect(result.current.isLoading).toBe(true);
  await waitFor(() => expect(result.current.isSuccess).toBe(true));
  expect(get).toHaveBeenCalledWith(path, { params: { ...params, query: { page: 1, page_size: 50 } }, cache: "no-store" });
  expect(result.current.data?.data?.map((d) => d.state)).toEqual(["inactive", null, "revoked", "live", "superseded"]);
});

it("surfaces a history failure", async () => {
  get.mockResolvedValue(reply("decision-history-unavailable"));
  const { result } = renderHookWithQuery(() => useHostDecisions("device", 2));
  await waitFor(() => expect(result.current.error).toMatchObject({ status: 503 }));
});

it.each(["select-product", "correct-software-version", "revoke-choice", "losing-concurrent-write"])(
  "sends %s once and refreshes hosts and counts", async (name) => {
    const body = example(name).body as DecisionRequest;
    post.mockResolvedValue(reply(name));
    const { result, queryClient, actHook } = renderHookWithQuery(() => useDecideIdentity("device"));
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => {
      const mutation = result.current.mutateAsync(body);
      if (example(name).response.status === 409) {
        await expect(mutation).rejects.toMatchObject({ status: 409, body: { current_decision_ids: ["d2"] } });
      } else await mutation;
    });
    expect(post).toHaveBeenCalledExactlyOnceWith(path, { params, body });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["hosts"] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["stats"] });
  },
);
