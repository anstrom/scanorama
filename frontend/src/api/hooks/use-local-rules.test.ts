import { waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import list from "../../../../test/fixtures/localrules/list.json";
import preview from "../../../../test/fixtures/localrules/preview.json";
import lookup from "../../../../test/fixtures/localrules/lookup.json";
import { renderHookWithQuery } from "../../test/utils";
import { api } from "../client";
import { useConfirmRules, useHostRules, useLocalRules, usePreviewRules, type RuleRequest } from "./use-local-rules";

vi.mock("../client", () => ({ api: { GET: vi.fn(), POST: vi.fn() } }));
const get = vi.mocked(api.GET);
const post = vi.mocked(api.POST);
const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() });
const fail = (status = 503) => Promise.resolve({
  data: undefined, error: { message: "Unavailable" }, response: new Response(null, { status }),
});
const { revision } = list;
const target_host = preview.target.host_id;
const rule_id = list.rules[0].id;

it("reads the active rules and looks up just the selected host", async () => {
  get.mockReturnValueOnce(ok(list)).mockReturnValueOnce(ok(lookup[5]));
  const { result } = renderHookWithQuery(() => ({
    list: useLocalRules(), host: useHostRules(target_host, revision),
  }));
  expect(result.current.list.isLoading).toBe(true);
  expect(result.current.host.isLoading).toBe(true);
  await waitFor(() => expect(result.current.list.data).toEqual(list));
  await waitFor(() => expect(result.current.host.data).toEqual(lookup[5]));
  expect(get).toHaveBeenCalledWith("/local-rules", { cache: "no-store" });
  expect(get).toHaveBeenCalledWith("/local-rules/hosts/{id}", {
    params: { path: { id: target_host } }, cache: "no-store",
  });
});

it.each(["earlier", revision])("refreshes a cached catalog after reloading rules (revision %s)", async (catalogRevision) => {
  get.mockReturnValueOnce(ok(list)).mockReturnValueOnce(ok(list));
  const { result, queryClient } = renderHookWithQuery(useLocalRules);
  await waitFor(() => expect(result.current.isSuccess).toBe(true));
  queryClient.setQueryDefaults(["catalog"], { gcTime: Infinity });
  queryClient.setQueryData(["catalog"], { revision: catalogRevision });
  const hostKey = ["local-rule-host", target_host, revision];
  queryClient.setQueryDefaults(hostKey, { gcTime: Infinity });
  queryClient.setQueryData(hostKey, lookup[5]);
  await result.current.refetch();
  expect(queryClient.getQueryState(hostKey)?.isInvalidated).toBe(true);
  expect(queryClient.getQueryState(["catalog"])?.isInvalidated).toBe(true);
});

it("propagates read failures", async () => {
  get.mockReturnValueOnce(fail()).mockReturnValueOnce(fail(404));
  const { result } = renderHookWithQuery(() => ({
    list: useLocalRules(), host: useHostRules(target_host, revision),
  }));
  await waitFor(() => expect(result.current.list.error).toMatchObject({ status: 503 }));
  await waitFor(() => expect(result.current.host.error).toMatchObject({ status: 404 }));
});

const actions: RuleRequest[] = [
  { revision, action: "upsert", rule: preview.changes[0].after, target_host },
  { revision, action: "upsert", rule: list.rules[0] },
  { revision, action: "enable", rule_id },
  { revision, action: "disable", rule_id },
  { revision, action: "disable-all" },
  { revision, action: "rollback" },
];

it.each(actions)("sends only the preview fields for $action", async (body) => {
  post.mockReturnValueOnce(ok(preview));
  const { result } = renderHookWithQuery(usePreviewRules);
  expect(await result.current.mutateAsync(body)).toEqual(preview);
  expect(post).toHaveBeenLastCalledWith("/local-rules/preview", { body });
});

it("measures preview time remaining against the server Date header", async () => {
  const serverTime = new Date(Date.now() - 10 * 60_000);
  const expires_at = new Date(serverTime.getTime() + 5 * 60_000).toISOString();
  post.mockReturnValueOnce(Promise.resolve({
    data: { ...preview, expires_at }, error: undefined,
    response: new Response(null, { headers: { Date: serverTime.toUTCString() } }),
  }));
  const { result } = renderHookWithQuery(usePreviewRules);
  const before = performance.now();
  const proposal = await result.current.mutateAsync(actions[0]);
  expect(proposal).toMatchObject({ expires_at, deadline: expect.any(Number) });
  expect(Number(proposal.deadline) - before).toBeGreaterThanOrEqual(300_000);
  expect(Number(proposal.deadline) - performance.now()).toBeLessThan(301_000);
});

it("confirms just the handle and refreshes affected views", async () => {
  post.mockReturnValueOnce(ok({ revision }));
  const { result, queryClient } = renderHookWithQuery(useConfirmRules);
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");
  expect(await result.current.mutateAsync(preview.handle)).toEqual({ revision });
  expect(post).toHaveBeenLastCalledWith("/local-rules/confirm", { body: { handle: preview.handle } });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["local-rules"], exact: true });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["catalog"] });
  expect(invalidate).toHaveBeenCalledWith(expect.objectContaining({ queryKey: ["hosts"] }));
});

it("returns status codes for refused previews and stale confirmations", async () => {
  post.mockReturnValueOnce(fail(429)).mockReturnValueOnce(fail(409));
  const { result } = renderHookWithQuery(() => ({ preview: usePreviewRules(), confirm: useConfirmRules() }));
  await expect(result.current.preview.mutateAsync(actions[0])).rejects.toMatchObject({ status: 429 });
  await expect(result.current.confirm.mutateAsync(preview.handle)).rejects.toMatchObject({ status: 409 });
});
