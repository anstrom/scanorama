import { act, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { useRefresh, type RefreshStatus } from "./use-refresh";

const api = vi.hoisted(() => ({ GET: vi.fn(), POST: vi.fn(), DELETE: vi.fn() }));
vi.mock("../client", () => ({ api }));

const ok = (data: RefreshStatus, status = 200) =>
  ({ data, error: undefined, response: new Response(null, { status }) });
const fail = (status = 500) =>
  ({ data: undefined, error: { message: "failed" }, response: new Response(null, { status }) });
const networkId = "00000000-0000-4000-8000-000000000001";
const idle = {
  state: "idle", network_id: null, started_at: null, finished_at: null,
  networks_total: 0, networks_done: 0, networks_failed: 0,
  scans_queued: 0, scans_done: 0, scans_failed: 0, error: "",
} satisfies Required<RefreshStatus>;
const active = {
  ...idle, state: "discovering", started_at: "2026-12-01T12:00:00Z", networks_total: 3, networks_done: 1,
} satisfies RefreshStatus;

beforeEach(() => vi.resetAllMocks());
afterEach(() => vi.useRealTimers());

describe("useRefresh", () => {
  it("checks for an existing refresh before enabling controls", async () => {
    api.GET.mockResolvedValueOnce(ok(active));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    expect(result.current.disabled).toBe(true);
    await waitFor(() => expect(result.current.status).toEqual(active));
    expect(result.current.running).toBe(true);
    expect(api.GET).toHaveBeenCalledWith("/refresh", expect.objectContaining({ cache: "no-store" }));
  });

  it("does not query without permission", () => {
    renderHookWithQuery(() => useRefresh(false));
    expect(api.GET).not.toHaveBeenCalled();
  });

  it("reports a status error", async () => {
    api.GET.mockResolvedValueOnce(fail(401));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.statusError).toBe(true));
  });

  it.each([undefined, networkId])("starts with network_id %s and uses the accepted status", async (id) => {
    const accepted = { ...active, network_id: id ?? null };
    api.GET.mockResolvedValueOnce(ok(idle));
    api.POST.mockResolvedValueOnce(ok(accepted, 202));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.status).toEqual(idle));
    act(() => result.current.start(id));
    await waitFor(() => expect(result.current.status).toEqual(accepted));
    expect(api.POST).toHaveBeenCalledWith("/refresh", { body: id ? { network_id: id } : {} });
    expect(result.current.disabled).toBe(true);
  });

  it("follows the refresh already in progress on 409", async () => {
    api.GET.mockResolvedValueOnce(ok(idle)).mockResolvedValueOnce(ok(active));
    api.POST.mockResolvedValueOnce(fail(409));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.disabled).toBe(false));
    act(() => result.current.start());
    await waitFor(() => expect(result.current.status).toEqual(active));
    expect(result.current.failedAction).toBeUndefined();
    expect(api.GET).toHaveBeenCalledTimes(2);
  });

  it("reports a failed status check after a 409 without blaming the start", async () => {
    api.GET.mockResolvedValueOnce(ok(idle)).mockResolvedValueOnce(fail());
    api.POST.mockResolvedValueOnce(fail(409));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.disabled).toBe(false));
    act(() => result.current.start());
    await waitFor(() => expect(result.current.statusError).toBe(true));
    expect(result.current.failedAction).toBeUndefined();
  });

  it("uses the status returned by Stop without waiting for queued scans or another read", async () => {
    const stopped = {
      ...active, state: "stopped", finished_at: "2026-12-01T12:30:00Z",
      scans_queued: 3, scans_done: 1, scans_failed: 1,
    } satisfies RefreshStatus;
    api.GET.mockResolvedValueOnce(ok(active));
    api.DELETE.mockResolvedValueOnce(ok(stopped));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.running).toBe(true));
    act(() => result.current.stop());
    await waitFor(() => expect(result.current.status).toEqual(stopped));
    expect(api.DELETE).toHaveBeenCalledWith("/refresh");
    expect(api.GET).toHaveBeenCalledOnce();
    expect(result.current.disabled).toBe(false);
  });

  it.each([
    ["start", 400], ["start", 403], ["start", 404], ["start", 500], ["stop", 403],
  ] as const)("keeps the previous status when %s returns %i", async (action, status) => {
    const previous = action === "start" ? idle : active;
    api.GET.mockResolvedValueOnce(ok(previous));
    const request = action === "start" ? api.POST : api.DELETE;
    request.mockResolvedValueOnce(fail(status));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    await waitFor(() => expect(result.current.status).toEqual(previous));
    act(() => action === "start" ? result.current.start(networkId) : result.current.stop());
    await waitFor(() => expect(result.current.failedAction).toBe(action));
    expect(result.current.failureStatus).toBe(status);
    expect(result.current.status).toEqual(previous);
    expect(api.GET).toHaveBeenCalledOnce();
  });

  it("polls quickly only while running, including when the scan total grows", async () => {
    vi.useFakeTimers();
    api.GET.mockResolvedValueOnce(ok(active))
      .mockResolvedValueOnce(ok({ state: "scanning", scans_queued: 2 }))
      .mockResolvedValueOnce(ok({ state: "scanning", scans_queued: 6 }))
      .mockResolvedValueOnce(ok({ state: "done" }));
    const { result } = renderHookWithQuery(() => useRefresh(true));
    const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await advance(2100);
    expect(result.current.status?.scans_queued).toBe(2);
    await advance(2100);
    expect(result.current.status?.scans_queued).toBe(6);
    await advance(2100);
    expect(result.current.status?.state).toBe("done");
    await advance(10_000);
    expect(api.GET).toHaveBeenCalledTimes(4);
  });
});
