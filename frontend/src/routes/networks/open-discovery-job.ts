import { useCallback } from "react";
import { useNavigate } from "@tanstack/react-router";
import type { DiscoveryJobResponse } from "./constants";

// Opens a discovery job's detail view (diff, progress) on the Discovery page.
export function useOpenDiscoveryJob() {
  const navigate = useNavigate();
  return useCallback(
    (jobId: string | undefined) => {
      if (!jobId) return;
      void navigate({ to: "/discovery", search: { job: jobId } });
    },
    [navigate],
  );
}

export function discoveryJobLabel(job: DiscoveryJobResponse): string {
  return job.name || job.networks?.join(", ") || job.id || "discovery job";
}
