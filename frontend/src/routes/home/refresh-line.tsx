import type { RefreshStatus, useRefresh } from "../../api/hooks/use-refresh";
import { Button } from "../../components/button";
import { useNow } from "../../lib/certificate-urgency";
import { formatRelativeTime } from "../../lib/utils";
import { LoadError } from "./parts";
import { plural } from "./text";

function Finished({ at }: { at: string }) {
  const now = useNow();
  const minutes = Math.floor((now - Date.parse(at)) / 60_000);
  const when = minutes > 0 && minutes < 60 ? `${plural(minutes, "minute")} ago` : formatRelativeTime(at);
  return <time dateTime={at}>Refreshed {when}</time>;
}

function failures(status: RefreshStatus) {
  const networks = status.networks_failed ?? 0;
  const scans = status.scans_failed ?? 0;
  const discovery = networks ? `Discovery failed on ${plural(networks, "network")}` : "";
  const scanning = scans ? `${plural(scans, "scan")} failed` : "";
  const summary = [discovery, scanning].filter(Boolean).join(" and ");
  return summary ? ` ${summary}.` : "";
}

function settledScans(status: RefreshStatus) {
  return (status.scans_done ?? 0) + (status.scans_failed ?? 0);
}

function outcome(status?: RefreshStatus) {
  switch (status?.state) {
    case "done":
      return "Refresh finished.";
    case "failed":
      return "The refresh failed.";
    case "stopped":
      return settledScans(status) < (status.scans_queued ?? 0)
        ? "The refresh was stopped. Scans already queued can still finish."
        : "The refresh was stopped.";
  }
}

function progress(status?: RefreshStatus) {
  if (status?.state === "discovering") {
    const checked = (status.networks_done ?? 0) + (status.networks_failed ?? 0);
    return status.networks_total
      ? `Looking for hosts: ${checked} of ${plural(status.networks_total, "network")}`
      : "Looking for hosts…";
  }
  if (status?.state === "scanning") {
    return status.scans_queued
      ? `Scanning hosts: ${settledScans(status)} of ${plural(status.scans_queued, "scan")} done`
      : "Checking which hosts need a scan.";
  }
}

function commandError({ failedAction, failureStatus, running }: ReturnType<typeof useRefresh>) {
  if (failedAction !== (running ? "stop" : "start")) return;
  if (failureStatus === 403) return `You don’t have permission to ${failedAction} a refresh.`;
  if (failureStatus === 404) return "The selected network no longer exists.";
  if (failureStatus === 400) return "Could not start the refresh. Choose an active network.";
  return `Could not ${failedAction} the refresh.`;
}

export function RefreshLine({ refresh }: { refresh: ReturnType<typeof useRefresh> }) {
  const { status, running, stopping, stop, statusError, retry } = refresh;
  const error = commandError(refresh);
  const result = outcome(status);
  const detail = result && status ? failures(status) : "";
  const finishedAt = status?.state === "done" && status.finished_at;
  const waiting = status?.state === "scanning" && (status.scans_queued ?? 0) > 0
    && settledScans(status) >= (status.scans_queued ?? 0);
  return (
    <div className="text-[13px] text-text-secondary">
      <div className="flex items-center gap-2">
        <span role="status" aria-live="polite" aria-atomic="true" className={waiting || (result && !finishedAt) ? "mt-1" : "sr-only"}>
          {waiting ? "Waiting for other scans to finish." :
            status?.state === "discovering" ? "Looking for hosts." :
            status?.state === "scanning" ? "Scanning hosts." : result}
          {detail}
        </span>
        {running && (
          <>
            {!waiting && <span className="mt-1 tabular-nums">{progress(status)}</span>}
            <Button variant="secondary" disabled={stopping} onClick={stop}>Stop</Button>
          </>
        )}
        {finishedAt && (
          <span className="mt-1">
            <Finished at={finishedAt} />{detail && <span aria-hidden="true">.{detail}</span>}
          </span>
        )}
      </div>
      {statusError && (
        <LoadError className="px-0" message="Could not check the refresh." onRetry={() => void retry()} />
      )}
      {error && <LoadError className="px-0" message={error} />}
    </div>
  );
}
