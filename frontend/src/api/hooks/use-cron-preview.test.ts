import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useCronPreview } from "./use-cron-preview";

const get = vi.hoisted(() => vi.fn());
vi.mock("../client", () => ({ api: { GET: get } }));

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
    params: { query: { cron_expr: "0 0 * * *" } },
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
