import { useEffect, useState } from "react";
import { api } from "../client";
import { formatSchedulerTime } from "../../lib/utils";

export const PREVIEW_TIMEOUT_MS = 5000;
const DEBOUNCE_MS = 300;

export type PreviewRun = { scheduler: string; local: string | null };
type Preview = {
  expression: string;
  next?: string;
  runs?: PreviewRun[];
  timezone?: string;
  error?: string;
  unavailable?: boolean;
};

export function useCronPreview(expression: string) {
  const [preview, setPreview] = useState<Preview>();
  useEffect(() => {
    if (!expression) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timedOut = false;
    let timeout: ReturnType<typeof setTimeout> | undefined;
    async function load() {
      // A hung request must not leave the form on "Checking schedule…".
      timeout = setTimeout(() => {
        timedOut = true;
        controller.abort();
      }, PREVIEW_TIMEOUT_MS);
      try {
        const { data, response } = await api.GET("/schedules/preview", {
          params: { query: { cron_expr: expression } },
          signal,
        });
        if (signal.aborted && !timedOut) return;
        if (response.status === 400) {
          setPreview({ expression, error: "Enter a valid five-field cron expression that can occur." });
          return;
        }
        const stamps = data?.next_runs?.length ? data.next_runs : data?.next_run ? [data.next_run] : [];
        if (stamps.some((s) => !Number.isFinite(new Date(s).getTime())) || stamps.length === 0) throw new Error();
        const runs = stamps.map((s) => formatSchedulerTime(s, data?.timezone));
        setPreview({ expression, next: runs[0].scheduler, runs, timezone: data?.timezone });
      } catch {
        if (!signal.aborted || timedOut) setPreview({ expression, unavailable: true });
      } finally {
        clearTimeout(timeout);
      }
    }
    const timer = setTimeout(load, DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      clearTimeout(timeout);
      controller.abort();
    };
  }, [expression]);
  if (!expression) return { expression, error: "Cron expression is required." };
  return preview?.expression === expression ? preview : undefined;
}
