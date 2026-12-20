import { Link } from "@tanstack/react-router";
import { History } from "lucide-react";
import { formatAbsoluteTime, formatRelativeTime } from "../../lib/utils";

/** Opens another host in this panel, keeping the list filters. */
function OpenHostLink({ hostId, children }: { hostId: string; children: string }) {
  return (
    <Link
      from="/hosts"
      to="/hosts"
      search={(prev) => ({ ...prev, hostId, certPort: undefined })}
      resetScroll={false}
      className="inline-flex items-center gap-1 font-medium text-accent hover:underline"
    >
      {children}
    </Link>
  );
}

function PreviousHostLink({ hostId }: { hostId: string }) {
  return <OpenHostLink hostId={hostId}>← Open previous host</OpenHostLink>;
}

/** Show when the host retired and link to the current occupant, if known. */
export function HistoricalNotice({
  retiredAt,
  currentHostId,
  previousHostId,
}: {
  retiredAt: string;
  currentHostId?: string;
  previousHostId?: string;
}) {
  const retired = new Date(retiredAt);
  const valid = !Number.isNaN(retired.getTime());
  return (
    <div
      role="note"
      aria-label="Historical record"
      className="px-5 py-3 border-b border-warning/30 bg-warning/10 text-xs space-y-1.5 shrink-0"
    >
      <p className="font-medium text-warning flex items-center gap-1.5">
        <History className="h-3.5 w-3.5" aria-hidden="true" />
        Historical record — read-only
      </p>
      <p className="text-text-secondary">
        Retired{" "}
        <time dateTime={retiredAt} className="font-medium text-text-primary">
          {valid ? formatAbsoluteTime(retired) : retiredAt}
        </time>
        {valid && ` (${formatRelativeTime(retiredAt)})`}. These details belong
        to the former occupant of this address.
      </p>
      <div className="flex flex-wrap gap-x-4 gap-y-1">
        {currentHostId ? (
          <OpenHostLink hostId={currentHostId}>Open current host →</OpenHostLink>
        ) : (
          <p className="text-text-muted">No current host at this address.</p>
        )}
        {previousHostId && <PreviousHostLink hostId={previousHostId} />}
      </div>
    </div>
  );
}

/** A current host that replaced an earlier one at its address. */
export function PredecessorNotice({ previousHostId }: { previousHostId: string }) {
  return (
    <div
      role="note"
      aria-label="Previous host"
      className="px-5 py-2 border-b border-border text-xs text-text-secondary flex flex-wrap gap-x-2 shrink-0"
    >
      <span>This host replaced an earlier host at this address.</span>
      <PreviousHostLink hostId={previousHostId} />
    </div>
  );
}
