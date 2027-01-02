import { useEffect, useState } from "react";
import { Loader2, Square, X, Zap } from "lucide-react";
import { getErrorMessage } from "../../api/errors";
import { useHost } from "../../api/hooks/use-hosts";
import { useSmartScanRun, useStopSmartScanRun, type SmartScanRun } from "../../api/hooks/use-smart-scan-run";
import { Button } from "../../components/button";
import { BESIDE_HOST_PANEL_CLASS, BESIDE_HOST_PANEL_QUERY, SCAN_PANEL_CLASS } from "../../components/scan-panel-styles";
import { Skeleton } from "../../components/skeleton";
import { useToast } from "../../components/toast-provider";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { useMediaQuery } from "../../hooks/use-media-query";
import { hostDisplayName } from "../../lib/identity-sources";
import { useCan } from "../../lib/permissions";
import { cn, formatDuration, formatRelativeTime } from "../../lib/utils";
import { FullTCPScan } from "./full-tcp-scan";
import { SmartScanChanges } from "./smart-scan-changes";
import { SmartScanStage } from "./smart-scan-stage";
import type { HostResponse } from "./types";
import { useSmartScanStart } from "./use-smart-scan-start";

const SECOND_MS = 1_000;

const ENDED_LABELS: Record<string, string> = {
  done: "Finished in",
  stopped: "Stopped after",
  failed: "Ended early after",
  interrupted: "Interrupted after",
};

/** The running question, or the next one while the run is between two. */
function currentQuestion({ stages = [] }: SmartScanRun) {
  const running = stages.findIndex((s) => s.state === "running");
  const index = running >= 0 ? running : stages.findIndex((s) => s.state === "waiting");
  return index < 0 ? undefined : { position: `Question ${index + 1} of ${stages.length}`, text: stages[index].question };
}

/** Time since start in whole seconds, counting on its own between polls. */
function Elapsed({ since }: { since?: string }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), SECOND_MS);
    return () => clearInterval(timer);
  }, []);
  // The server's clock can be ahead of this one.
  const seconds = Math.max(0, Math.floor((now - Date.parse(since ?? "")) / SECOND_MS)) || 0;
  return <>{seconds < 60 ? `${seconds} s` : formatDuration(seconds * SECOND_MS)}</>;
}

function RunState({ run }: { run: SmartScanRun }) {
  if (run.state === "running") {
    const question = currentQuestion(run);
    return <p className="text-text-secondary">{question && `${question.position}, `}<Elapsed since={run.started_at} /> so far.</p>;
  }
  const took = Date.parse(run.finished_at ?? "") - Date.parse(run.started_at ?? "");
  return (
    <>
      <p className="text-text-secondary">
        {ENDED_LABELS[run.state ?? ""] ?? run.state} {formatDuration(took)}
        {run.finished_at && `, ${formatRelativeTime(run.finished_at)}`}.
      </p>
      {/* For a stopped run the line above already says it. */}
      {run.end_reason && run.state !== "stopped" && (
        <p className="text-text-secondary wrap-anywhere">{run.end_reason}</p>
      )}
    </>
  );
}

const SEGMENT_COLORS: Record<string, string> = {
  done: "bg-success",
  running: "bg-action animate-pulse motion-reduce:animate-none",
  failed: "bg-warning",
  skipped: "bg-border-strong",
  stopped: "bg-border-strong",
};

// Changes only when the run moves on, so a screen reader hears each step once
// and never the clock.
function announcement(run: SmartScanRun): string {
  if (run.state !== "running") {
    return `Smart Scan ${run.state === "done" ? "finished" : (run.state ?? "ended")}. ${run.best_answer ?? ""}`;
  }
  const question = currentQuestion(run);
  return question ? `${question.position}: ${question.text}` : "";
}

function RunReport({ run }: { run: SmartScanRun }) {
  const stages = run.stages ?? [];
  return (
    <div className="space-y-5">
      <div className="space-y-1">
        <h2 className="text-2xl leading-tight font-semibold text-balance text-text-primary wrap-anywhere">
          {run.best_answer}
        </h2>
        <RunState run={run} />
        {run.reason && <p className="text-text-secondary">{run.reason}</p>}
        <div aria-hidden="true" className="flex gap-0.75 pt-3">
          {stages.map((s) => (
            <i key={s.id} className={cn("h-1.5 flex-1 rounded-sm", SEGMENT_COLORS[s.state ?? ""] ?? "bg-surface-raised")} />
          ))}
        </div>
      </div>
      {run.state !== "running" && (
        <SmartScanChanges changes={run.changes ?? []} unchanged={run.unchanged ?? []} />
      )}
      <ol>
        {stages.map((s) => <SmartScanStage key={s.id} stage={s} />)}
      </ol>
    </div>
  );
}

/**
 * The given full Smart Scan of a host, else its current or latest one, docked
 * beside the host panel.
 * Closing it leaves the run going.
 */
export function SmartScanPanel({ host, runId, onRunStarted, onClose, onScanStarted }: {
  host: Partial<HostResponse>;
  runId?: string;
  /** Another run was started from the panel, so the latest one is to be shown. */
  onRunStarted?: () => void;
  onClose: () => void;
  /** A separate scan was started from the panel; receives its ID. */
  onScanStarted: (scanId: string) => void;
}) {
  const hostId = host.id ?? "";
  const { data: full } = useHost(hostId);
  const { data: run, isLoading, isError, error, refetch } = useSmartScanRun(hostId, runId);
  const { mutateAsync: stopRun, isPending: isStopping } = useStopSmartScanRun();
  const smartScan = useSmartScanStart(hostId, onRunStarted);
  const docked = useMediaQuery(BESIDE_HOST_PANEL_QUERY);
  const dismissProps = useDialogDismiss(onClose, { trapFocus: !docked });
  const { toast } = useToast();
  const runPath = `/smart-scan/hosts/${hostId}/run`;
  const canStop = useCan("DELETE", runPath);
  const canStart = useCan("POST", runPath);

  const h = full ?? host;
  const name = hostDisplayName(h);
  // What the report is about; the host may hold another address by now.
  const address = run?.address ?? h.ip_address;
  const running = run?.state === "running";
  const busy = isStopping || smartScan.isPending;

  async function stop() {
    if (isStopping || !run?.id) return;
    try {
      await stopRun({ hostId, runId: run.id });
    } catch (err) {
      toast.error(getErrorMessage(err, "Could not stop the Smart Scan."));
    }
  }

  return (
    <div {...dismissProps} role="dialog" aria-label="Smart Scan" className={cn(SCAN_PANEL_CLASS, BESIDE_HOST_PANEL_CLASS)}>
      <div className="flex shrink-0 items-start justify-between gap-3 border-b border-border px-5 py-4">
        <p className="min-w-0 pt-1 text-sm text-text-secondary wrap-anywhere">
          {name ? <><strong className="font-semibold text-text-primary">{name}</strong> at {address}</>
            : <strong className="font-semibold text-text-primary">{address}</strong>}
        </p>
        <div className="flex shrink-0 items-center gap-2">
          {/* One button in both states, and never disabled, so it keeps the focus. */}
          {run && (running ? canStop : canStart) && (
            <Button
              variant={running ? "secondary" : "primary"}
              icon={busy ? <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                : running ? <Square className="size-3" /> : <Zap className="size-3" />}
              aria-busy={busy}
              aria-disabled={busy}
              onClick={() => void (running ? stop() : smartScan.start())}
            >
              {isStopping ? "Stopping…" : running ? "Stop" : "Scan again"}
            </Button>
          )}
          <button
            type="button"
            onClick={onClose}
            aria-label="Close panel"
            className="rounded p-1 text-text-muted transition-colors hover:bg-surface-raised hover:text-text-primary"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>
      <p role="status" className="sr-only">{run ? announcement(run) : ""}</p>
      <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-[13px] leading-normal">
        {isError && (
          <div className="flex flex-wrap items-center justify-between gap-2 text-text-secondary">
            <p className="wrap-anywhere">
              {run ? "Could not update this Smart Scan." : "Could not load this Smart Scan."} {getErrorMessage(error)}
            </p>
            <Button variant="secondary" onClick={() => void refetch()}>Try again</Button>
          </div>
        )}
        {run ? <RunReport key={run.id} run={run} />
          : isLoading ? (
            <div role="status" aria-label="Loading Smart Scan" className="space-y-3">
              <Skeleton className="h-7 w-56" />
              <Skeleton className="h-4 w-40" />
              <Skeleton className="h-32 w-full" />
            </div>
          ) : !isError && (
            <p className="text-text-secondary">
              {runId ? "The report of this Smart Scan is no longer stored." : "This host has no Smart Scan yet."}
            </p>
          )}
        {run && !running && h.ip_address && !h.ip_vacated && (
          <FullTCPScan hostId={hostId} address={h.ip_address} onStarted={onScanStarted} />
        )}
      </div>
    </div>
  );
}
