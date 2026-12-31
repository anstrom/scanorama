import { DeviceAction } from "./device-addresses";
import { useHostDecisionPreview, type HostDecision } from "../../api/hooks/use-host-dhcp-identity";
import type { components } from "../../api/types";
import { ApiError, getErrorMessage } from "../../api/errors";
import { Button } from "../../components/button";
import { Skeleton } from "../../components/skeleton";
import { AnswerSummary } from "./answer-summary";
import { hostIdentity, scopeLabel } from "./identity";

type Host = components["schemas"]["db.PreviewHost"];
type Preview = components["schemas"]["db.HostDecisionPreview"];

const confirmLabels = {
  merge: "Confirm merge",
  same_host: "Confirm MAC update",
  new_host: "Confirm new host",
};

function canConfirmWithoutPreview(error: unknown) {
  if (!(error instanceof ApiError) || error.status !== 503) return false;
  const body = error.body;
  return typeof body === "object" && body !== null && "can_confirm" in body && body.can_confirm === true;
}

const fallbackQuestions = {
  merge: "Merge into this host and delete the duplicate record?",
  same_host: "Update this host to use the reported MAC?",
  new_host: "Mark this host gone and create a new host at this IP?",
};

function RecordDetails({ title, host }: { title: string; host: Host }) {
  const identity = hostIdentity(host);
  const macSource = host.mac_source === "interface"
    ? "Read from the scanner's own network interface"
    : host.mac_source;
  return (
    <div className="min-w-0 space-y-1.5 wrap-anywhere">
      <h4 className="font-semibold text-text-primary">{title}</h4>
      <div>
        <p className="font-mono">{host.ip_address}</p>
        <p>{[host.status, host.ip_vacated && "IP vacated", host.is_vip && "VIP"].filter(Boolean).join(" · ")}</p>
      </div>
      <div>
        <p className="font-mono">{host.mac_address || "No MAC"}</p>
        <p>{host.vendor || "Unknown vendor"}{macSource && ` · ${macSource}`}</p>
      </div>
      {(host.custom_name || host.hostname) && <p>{[host.custom_name, host.hostname].filter(Boolean).join(" · ")}</p>}
      <div>
        <p className="text-text-muted">Device · {host.device_type || "unknown"}</p>
        <AnswerSummary answer={identity.hardware} device />
      </div>
      <div>
        <p className="text-text-muted">Operating system</p>
        <AnswerSummary answer={identity.os} />
      </div>
      {identity.software.length > 0 && (
        <details>
          <summary className="cursor-pointer">Software ({identity.software.length})</summary>
          {identity.software.map((answer, i) => (
            <div key={i} className="mt-1">
              <p className="text-text-muted">{scopeLabel(answer.scope)}</p>
              <AnswerSummary answer={answer} />
            </div>
          ))}
        </details>
      )}
      {host.tags?.length > 0 && <p>Tags · {host.tags.join(", ")}</p>}
      {host.notes && <details>
        <summary className="cursor-pointer">Notes</summary>
        <p className="whitespace-pre-wrap">{host.notes}</p>
      </details>}
      {host.ignore_scanning && <p>Scanning paused</p>}
      {host.exclude_scheduled_scans && <p>Excluded from scheduled scans</p>}
      <p>Pending MAC conflicts · {host.pending_mac_conflicts ?? 0}</p>
    </div>
  );
}

function Comparison({ preview }: { preview: Preview }) {
  const { current, duplicate, report, result, vacated } = preview;
  return (
    <>
      <div className="grid grid-cols-2 gap-3">
        <RecordDetails title="Current host" host={current} />
        {duplicate ? <RecordDetails title="Duplicate" host={duplicate} /> : (
          <div className="space-y-1.5 wrap-anywhere">
            <h4 className="font-semibold text-text-primary">Reported at this IP</h4>
            <p className="font-mono">{current.ip_address}</p>
            <p className="font-mono">{report?.reported_mac}</p>
            <p>{report?.vendor || "Unknown vendor"}</p>
            {report?.last_seen && <p>Last seen {new Date(report.last_seen).toLocaleString()}</p>}
          </div>
        )}
      </div>
      <div className="space-y-2 border-t border-border pt-2">
        <p className="font-medium text-text-primary">
          {duplicate ? "Keep this host and delete the duplicate." : vacated
            ? "Mark the current host gone and create a new host at this IP."
            : "Update this host and keep its MAC history."}
        </p>
        <div className={vacated ? "grid grid-cols-2 gap-3" : undefined}>
          {vacated && <RecordDetails title="Previous host" host={vacated} />}
          <RecordDetails title={vacated ? "New host" : "After confirmation"} host={result} />
        </div>
      </div>
    </>
  );
}

export function DecisionPreview({ hostId, decision, saving, onConfirm, onCancel }: {
  hostId: string;
  decision: HostDecision;
  saving: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const { data, isLoading, isFetching, isError, error, refetch } = useHostDecisionPreview(hostId, decision);
  const loading = isLoading || isFetching;
  const ready = !loading && !isError && data;
  const fallback = !loading && isError && canConfirmWithoutPreview(error);
  return (
    <section aria-label="Review changes" className="space-y-3 border-t border-border/60 pt-2 text-text-secondary">
      {decision.action === "merge" && (
        <p>Join keeps both addresses and their history, while Merge removes the duplicate record.</p>
      )}
      {loading ? <Skeleton className="h-28 w-full" /> : ready ? <Comparison preview={ready} /> : (
        <div role="alert" className="space-y-1">
          <p className="text-danger">{getErrorMessage(error, "Could not preview this change.")}</p>
          {fallback && <p>The result could not be previewed. {fallbackQuestions[decision.action]}</p>}
          <Button variant="secondary" size="sm" disabled={saving} onClick={() => void refetch()}>Retry</Button>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        {ready && decision.action === "merge" && decision.source_host_id && ready.duplicate &&
          !ready.current.ip_vacated && !ready.duplicate.ip_vacated && !ready.current.is_vip && !ready.duplicate.is_vip && (
            <DeviceAction edit={{ ids: [hostId, decision.source_host_id] }} done={onCancel} />
          )}
        {(ready || fallback) && (
          <Button variant="danger" size="sm" loading={saving} onClick={onConfirm}>
            {confirmLabels[decision.action]}
          </Button>
        )}
        <Button variant="secondary" size="sm" disabled={saving} onClick={onCancel}>Cancel</Button>
      </div>
    </section>
  );
}
