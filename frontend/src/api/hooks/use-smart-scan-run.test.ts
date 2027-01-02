import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { smartRun } from "../../test/smart-scan-run";
import { renderHookWithQuery } from "../../test/utils";
import { ACTIVE_SCAN_POLL_MS } from "./use-scans";
import {
  useSmartScanRun,
  useSmartScanRunRefresh,
  useStartSmartScanRun,
  useStopSmartScanRun,
} from "./use-smart-scan-run";

vi.mock("../client", () => import("../../test/api"));

import { api } from "../../test/api";

const URL = "/smart-scan/hosts/host-1/run";
const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() });
const noRun = () => Promise.resolve({ data: undefined, error: undefined, response: new Response(null, { status: 204 }) });
const fail = (status: number, message = "error") =>
  Promise.resolve({ data: undefined, error: { message }, response: new Response(null, { status }) });
const refuse = (reason: string, message: string) =>
  Promise.resolve({ data: undefined, error: { message, reason }, response: new Response(null, { status: 409 }) });
const ended = smartRun({ state: "done", finished_at: "2027-01-01T14:00:07Z" });

beforeEach(() => vi.resetAllMocks());
afterEach(() => vi.useRealTimers());

describe("useSmartScanRun", () => {
  it("is loading, then returns the run", async () => {
    api.GET.mockReturnValue(ok(ended));
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1"));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.state).toBe("done"));
    expect(api.GET).toHaveBeenCalledWith(URL);
  });

  it("returns null for a host that never had a run", async () => {
    api.GET.mockReturnValue(noRun());
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeNull();
  });

  it("reads the given run, apart from the latest one", async () => {
    api.GET.mockImplementation((_, options) => ok({ ...ended, id: options ? "older" : "newest" }));
    const { result } = renderHookWithQuery(() => ({ one: useSmartScanRun("host-1", "older"), latest: useSmartScanRun("host-1") }));
    await waitFor(() => expect(result.current.one.data?.id).toBe("older"));
    await waitFor(() => expect(result.current.latest.data?.id).toBe("newest"));
    expect(api.GET).toHaveBeenCalledWith(URL, { params: { run_id: "older" } });
  });

  it("returns null for a given run whose report is gone", async () => {
    api.GET.mockReturnValue(fail(404, "not found"));
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1", "older"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeNull();
  });

  it("reports an unknown host without a given run", async () => {
    api.GET.mockReturnValue(fail(404, "host not found"));
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1"));
    await waitFor(() => expect(result.current.error?.message).toBe("host not found"));
  });

  it("reports other errors", async () => {
    api.GET.mockReturnValue(fail(500, "db down"));
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1"));
    await waitFor(() => expect(result.current.error?.message).toBe("db down"));
  });

  it("polls while the run is active and stops when it ends", async () => {
    vi.useFakeTimers();
    api.GET.mockReturnValue(ok(smartRun()));
    const { result } = renderHookWithQuery(() => useSmartScanRun("host-1"));
    await act(() => vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS + 100));
    expect(api.GET).toHaveBeenCalledTimes(2);

    api.GET.mockReturnValue(ok(ended));
    await act(() => vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS));
    expect(result.current.data?.state).toBe("done");
    expect(api.GET).toHaveBeenCalledTimes(3);
    await act(() => vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS * 5));
    expect(api.GET).toHaveBeenCalledTimes(3);
  });
});

describe("useSmartScanRun opened again", () => {
  it("fetches the latest run although the last one is still fresh, and follows it", async () => {
    vi.useFakeTimers();
    const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client: queryClient }, children);
    const open = () => renderHook(() => useSmartScanRun("host-1"), { wrapper });
    api.GET.mockReturnValue(ok(ended));
    const first = open();
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(first.result.current.data?.state).toBe("done");
    first.unmount();

    api.GET.mockReturnValue(ok(smartRun({ id: "newer" })));
    const second = open();
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(second.result.current.data?.id).toBe("newer");
    await act(() => vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS));
    expect(api.GET).toHaveBeenCalledTimes(3);
  });
});

describe("useStartSmartScanRun", () => {
  const start = () => renderHookWithQuery(() => ({ run: useSmartScanRun("host-1"), start: useStartSmartScanRun() }));

  it("starts a run and shows it without another request", async () => {
    api.GET.mockReturnValue(noRun());
    api.POST.mockReturnValue(ok(smartRun()));
    const { result } = start();
    await waitFor(() => expect(result.current.run.isSuccess).toBe(true));
    await act(async () => { await result.current.start.mutateAsync("host-1"); });
    expect(api.POST).toHaveBeenCalledWith(URL);
    await waitFor(() => expect(result.current.run.data?.id).toBe("run-1"));
    expect(api.GET).toHaveBeenCalledTimes(1);
  });

  it.each(["running", "done"] as const)("resolves to the active run on a conflict, %s by then", async (state) => {
    api.GET.mockReturnValue(ok(smartRun({ id: "active", state })));
    api.POST.mockReturnValue(refuse("run_active", "A run is already active."));
    const { result } = start();
    await act(async () => {
      await expect(result.current.start.mutateAsync("host-1")).resolves.toMatchObject({ id: "active" });
    });
  });

  it("opens the active run even when it cannot be read at once", async () => {
    api.GET.mockReturnValue(fail(500, "db down"));
    api.POST.mockReturnValue(refuse("run_active", "A run is already active."));
    const { result } = renderHookWithQuery(() => useStartSmartScanRun());
    await act(async () => {
      await expect(result.current.mutateAsync("host-1")).resolves.toBeNull();
    });
  });

  it.each(["host_unavailable", "run_limit"])("reports a refusal for %s without looking for a run", async (reason) => {
    api.GET.mockReturnValue(ok(smartRun()));
    api.POST.mockReturnValue(refuse(reason, "A network exclusion covers this address."));
    const { result } = renderHookWithQuery(() => useStartSmartScanRun());
    await act(async () => {
      await expect(result.current.mutateAsync("host-1")).rejects.toThrow("A network exclusion covers this address.");
    });
    expect(api.GET).not.toHaveBeenCalled();
  });

  it("does not look for a run on another error", async () => {
    api.POST.mockReturnValue(fail(500, "db down"));
    const { result } = renderHookWithQuery(() => useStartSmartScanRun());
    await act(async () => {
      await expect(result.current.mutateAsync("host-1")).rejects.toThrow("db down");
    });
    expect(api.GET).not.toHaveBeenCalled();
  });
});

describe("useStopSmartScanRun", () => {
  it("stops the run and shows the report it returns", async () => {
    api.GET.mockReturnValue(ok(smartRun()));
    api.DELETE.mockReturnValue(ok(smartRun({ state: "stopped" })));
    const { result } = renderHookWithQuery(() => ({ run: useSmartScanRun("host-1"), stop: useStopSmartScanRun() }));
    await waitFor(() => expect(result.current.run.data?.state).toBe("running"));
    await act(async () => { await result.current.stop.mutateAsync({ hostId: "host-1", runId: "run-1" }); });
    expect(api.DELETE).toHaveBeenCalledWith(URL, { params: { run_id: "run-1" } });
    await waitFor(() => expect(result.current.run.data?.state).toBe("stopped"));
  });

  it("shows the result also where the run was opened by its id", async () => {
    api.GET.mockReturnValue(ok(smartRun()));
    api.DELETE.mockReturnValue(ok(smartRun({ state: "stopped" })));
    const { result } = renderHookWithQuery(() => ({ run: useSmartScanRun("host-1", "run-1"), stop: useStopSmartScanRun() }));
    await waitFor(() => expect(result.current.run.data?.state).toBe("running"));
    await act(async () => { await result.current.stop.mutateAsync({ hostId: "host-1", runId: "run-1" }); });
    await waitFor(() => expect(result.current.run.data?.state).toBe("stopped"));
  });

  it("shows the newer run when the API refuses to stop one that was replaced", async () => {
    api.GET.mockReturnValue(ok(smartRun()));
    api.DELETE.mockReturnValue(refuse("run_replaced", "That run has already ended."));
    const { result } = renderHookWithQuery(() => ({ run: useSmartScanRun("host-1"), stop: useStopSmartScanRun() }));
    await waitFor(() => expect(result.current.run.data?.id).toBe("run-1"));
    api.GET.mockReturnValue(ok(smartRun({ id: "newer" })));
    await act(async () => {
      await expect(result.current.stop.mutateAsync({ hostId: "host-1", runId: "run-1" })).rejects.toThrow("already ended");
    });
    await waitFor(() => expect(result.current.run.data?.id).toBe("newer"));
  });

  it("reports an error", async () => {
    api.DELETE.mockReturnValue(fail(500, "db down"));
    const { result } = renderHookWithQuery(() => useStopSmartScanRun());
    await act(async () => {
      await expect(result.current.mutateAsync({ hostId: "host-1", runId: "run-1" })).rejects.toThrow("db down");
    });
  });
});

describe("useSmartScanRunRefresh", () => {
  function follow(first: ReturnType<typeof smartRun> | null) {
    let run = first;
    const view = renderHookWithQuery(() => useSmartScanRunRefresh(run));
    const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");
    return { invalidate, show: (next: typeof run) => { run = next; view.rerender(); } };
  }

  it("refetches the host, the list and scans once when a followed run ends", () => {
    const { invalidate, show } = follow(smartRun());
    show(ended);
    show({ ...ended });
    expect(invalidate.mock.calls.map(([filter]) => filter?.queryKey)).toEqual([["hosts", "host-1"], ["hosts"], ["scans"]]);
  });

  it("does nothing for a run that had already ended", () => {
    const { invalidate, show } = follow(null);
    show(ended);
    expect(invalidate).not.toHaveBeenCalled();
  });
});
