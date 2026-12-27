import { useState } from "react";
import { type BulkHostScope } from "../../api/hooks/use-hosts";
import { useTriggerSmartScanFiltered } from "../../api/hooks/use-smart-scan";
import { getErrorMessage } from "../../api/errors";
import { Button } from "../../components/button";
import { smartBatchMessage } from "../../components/scan-how";
import { useToast } from "../../components/toast-provider";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { Dialog, ScopeNote } from "./bulk-classify";
import type { SmartStage } from "./coverage-filter";
import { hostCount } from "./host-count";

const STAGE_LABELS: Record<SmartStage, string> = {
  os_detection: "OS detection",
  port_expansion: "Port discovery",
  service_scan: "Service detection",
  identity_enrichment: "Identity probes (name)",
  device_identification: "Device identification",
  refresh: "Scan common ports",
};

/** Queues a smart scan of the selected hosts, or of every host the filter matches. */
export function BulkSmartScanDialog({
  scope,
  count,
  defaultStage,
  onClose,
  onDone,
}: {
  scope: BulkHostScope;
  count: number;
  /** The stage that fills the gap the list is filtered by. */
  defaultStage?: SmartStage;
  onClose: () => void;
  onDone: () => void;
}) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useTriggerSmartScanFiltered();
  // "" lets each host get the stage it needs next.
  const [stage, setStage] = useState<SmartStage | "">(defaultStage ?? "");

  async function start() {
    try {
      const result = await mutateAsync({ scope, stage: stage || undefined });
      const message = smartBatchMessage(result);
      if (!result.queued && result.failed) toast.error(message);
      else toast.success(message);
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to queue the smart scan."));
      return;
    }
    onDone();
  }

  return (
    <Dialog title="Smart scan" onClose={onClose}>
      <ScopeNote scope={scope} count={count} />
      <label className="flex items-center gap-2">
        <span className="text-text-muted w-20 shrink-0">Scan</span>
        <select
          value={stage}
          onChange={(e) => setStage(e.target.value as SmartStage | "")}
          className={cn(controlStyles.field, "flex-1")}
        >
          <option value="">The next step each host needs</option>
          {Object.entries(STAGE_LABELS).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
      </label>
      <p className="text-text-muted">
        Queues at most one scan for each host. Hosts that are not up, excluded or ignored by
        scanning are skipped.
        {stage === "device_identification" &&
          " Only hosts whose device type is unknown or uncertain are probed."}
      </p>
      <div className="flex justify-end gap-2">
        <Button variant="secondary" type="button" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" loading={isPending} disabled={count === 0} onClick={() => void start()}>
          Queue scans for {hostCount(count)}
        </Button>
      </div>
    </Dialog>
  );
}
