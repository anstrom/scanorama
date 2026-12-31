import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { PREVIEW_TIMEOUT_MS, useCronPreview } from "./use-cron-preview";
import { api } from "../../test/api";

vi.mock("../client", () => import("../../test/api"));
const { GET: get } = api;

beforeEach(() => {
  vi.useFakeTimers();
  get.mockReset();
});
afterEach(() => { vi.useRealTimers(); });

it("debounces edits and sends only the latest expression to the preview API", async () => {
  get.mockResolvedValue({ data: { next_run: "2030-01-01T00:00:00Z" }, response: { status: 200 } });
  const { result, rerender } = renderHook((expr: string) => useCronPreview(expr), { initialProps: "0" });
  rerender("0 0 * * *");
  expect(get).not.toHaveBeenCalled();
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(get).toHaveBeenCalledTimes(1);
  expect(get).toHaveBeenCalledWith("/schedules/preview", expect.objectContaining({
    params: { cron_expr: "0 0 * * *" },
  }));
  expect(result.current?.next).toBeTruthy();
});

it("distinguishes invalid expressions from an unavailable preview service", async () => {
  get.mockResolvedValueOnce({ response: { status: 400 } }).mockRejectedValueOnce(new Error("offline"));
  const { result, rerender } = renderHook((expr: string) => useCronPreview(expr), { initialProps: "invalid" });
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.error).toMatch(/valid five-field/);
  rerender("0 0 * * *");
  expect(result.current).toBeUndefined();
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.unavailable).toBe(true);
});

it("shows the hour in the scheduler zone whatever the browser zone", async () => {
  get.mockResolvedValue({
    data: { next_run: "2030-07-01T00:00:00Z", next_runs: ["2030-07-01T00:00:00Z", "2030-07-02T00:00:00Z"], timezone: "Asia/Tokyo" },
    response: { status: 200 },
  });
  const { result } = renderHook(() => useCronPreview("0 9 * * *"));
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.timezone).toBe("Asia/Tokyo");
  expect(result.current?.runs).toHaveLength(2);
  expect(result.current?.next).toMatch(/9:00:00\s?AM|09:00:00/);
  expect(result.current?.next).toMatch(/GMT\+9|JST/);
});

it("returns the required-expression error for an empty expression without calling the API", () => {
  const { result } = renderHook(() => useCronPreview(""));
  expect(result.current?.error).toBe("Cron expression is required.");
  expect(get).not.toHaveBeenCalled();
});

it("falls back to the single next_run when the response has no run list", async () => {
  get.mockResolvedValue({ data: { next_run: "2030-01-01T00:00:00Z" }, response: { status: 200 } });
  const { result } = renderHook(() => useCronPreview("0 0 * * *"));
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.runs).toHaveLength(1);
});

it.each([
  ["a response without a time", { data: {}, response: { status: 200 } }],
  ["an unparseable time", { data: { next_run: "not a date" }, response: { status: 200 } }],
])("reports the preview unavailable for %s", async (_name, reply) => {
  get.mockResolvedValue(reply);
  const { result } = renderHook(() => useCronPreview("0 0 * * *"));
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.unavailable).toBe(true);
});

it("gives up on a hung request after the timeout", async () => {
  get.mockImplementation((_path: string, opts: { signal: AbortSignal }) =>
    new Promise((_resolve, reject) => {
      opts.signal.addEventListener("abort", () => reject(new Error("aborted")));
    }));
  const { result } = renderHook(() => useCronPreview("0 0 * * *"));
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current).toBeUndefined();
  await act(async () => { await vi.advanceTimersByTimeAsync(PREVIEW_TIMEOUT_MS); });
  expect(result.current?.unavailable).toBe(true);
});

it("shows UTC rather than failing when the API names an unknown zone", async () => {
  get.mockResolvedValue({
    data: { next_run: "2030-01-01T00:00:00Z", next_runs: ["2030-01-01T00:00:00Z"], timezone: "CEST" },
    response: { status: 200 },
  });
  const { result } = renderHook(() => useCronPreview("0 0 * * *"));
  await act(async () => { await vi.advanceTimersByTimeAsync(300); });
  expect(result.current?.unavailable).toBeUndefined();
  expect(result.current?.next).toMatch(/UTC/);
});
