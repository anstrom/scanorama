import { ArrowRight } from "lucide-react";
import type { DiscoveryJobResponse } from "./constants";
import { discoveryJobLabel } from "./open-discovery-job";

// Keyboard and screen-reader entry point to a job's details; the row or card
// around it is also clickable with the mouse.
export function DiscoveryJobDetailsButton({
  job,
  onOpen,
}: {
  job: DiscoveryJobResponse;
  onOpen: (jobId: string | undefined) => void;
}) {
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        onOpen(job.id);
      }}
      aria-label={`View details for ${discoveryJobLabel(job)}`}
      className="flex items-center gap-1 text-[11px] text-text-muted hover:text-accent transition-colors whitespace-nowrap"
    >
      <ArrowRight className="h-3 w-3" />
      Details
    </button>
  );
}
