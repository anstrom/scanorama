import { useEffect, useState } from "react";
import { api } from "../client";

type Preview = { expression: string; next?: string; error?: string; unavailable?: boolean };

export function useCronPreview(expression: string) {
  const [preview, setPreview] = useState<Preview>();
  useEffect(() => {
    if (!expression) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function load() {
      try {
        const { data, response } = await api.GET("/schedules/preview", {
          params: { query: { cron_expr: expression } },
          signal,
        });
        if (signal.aborted) return;
        if (response.status === 400) {
          setPreview({ expression, error: "Enter a valid five-field cron expression that can occur." });
          return;
        }
        if (!data?.next_run) throw new Error();
        const date = new Date(data.next_run);
        if (!Number.isFinite(date.getTime())) throw new Error();
        const next = date.toLocaleString(undefined, { timeZoneName: "short" });
        if (!signal.aborted) setPreview({ expression, next });
      } catch {
        if (!signal.aborted) setPreview({ expression, unavailable: true });
      }
    }
    const timer = setTimeout(load, 300);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [expression]);
  if (!expression) return { expression, error: "Cron expression is required." };
  return preview?.expression === expression ? preview : undefined;
}
