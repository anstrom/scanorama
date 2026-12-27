import { useSlowTargets } from "../api/hooks/use-slow-targets";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { useId, useState } from "react";
import { X, Loader2 } from "lucide-react";
import { Button } from "./button";
import { useStartNetworkScan } from "../api/hooks/use-networks";
import { useStartScan } from "../api/hooks/use-scans";
import { useHosts } from "../api/hooks/use-hosts";
import {
  useSmartScanSuggestions,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";
import { useToast } from "./toast-provider";
import { cn } from "../lib/utils";
import {
  smartBatchMessage,
  smartBlocker,
  useScanHow,
  type SmartScope,
} from "./scan-how";
import { ScanHowFields, SmartPanel } from "./scan-how-fields";
import type { components } from "../api/types";

type NetworkResponse = components["schemas"]["db.Network"];

/** The server's default ports for a network scan without a profile. */
const DEFAULT_NETWORK_PORTS = "1-1024";

export interface ScanNetworkModalProps {
  network: NetworkResponse;
  onClose: () => void;
  onSubmitted?: () => void;
}

export function ScanNetworkModal({
  network,
  onClose,
  onSubmitted,
}: ScanNetworkModalProps) {
  const id = useId();
  const dismissProps = useDialogDismiss(onClose);
  const { toast } = useToast();
  // Custom with the server's defaults keeps the one-click "scan these hosts".
  const scanHow = useScanHow({
    defaultHow: "custom",
    defaultCustomPorts: DEFAULT_NETWORK_PORTS,
  });
  const [error, setError] = useState<string | null>(null);

  // Pre-fetch the network's active host count, without the hosts the server
  // leaves out because another host holds their address.
  const {
    data: hostsData,
    isLoading: hostsLoading,
    isError: hostsError,
  } = useHosts({
    network: network.cidr ?? "",
    status: "up",
    exclude_vacated: true,
    page: 1,
    page_size: 1,
  });
  const activeHostCount = hostsData?.pagination?.total_items ?? 0;

  const smartScope: SmartScope = network.cidr
    ? { cidr: network.cidr }
    : { problem: "This network has no CIDR configured." };
  const slowTargets = useSlowTargets(network.cidr ? [network.cidr] : [], true);
  const checkingSlowTargets = scanHow.manyPorts && !scanHow.excludeSlow && slowTargets.isLoading;
  const smartQuery = useSmartScanSuggestions(
    scanHow.how === "smart" && !!network.cidr,
    network.cidr ?? undefined,
  );
  const smartBlocked = smartBlocker(smartScope, smartQuery.data);

  const { mutateAsync: createNetworkScan, isPending: isCreating } =
    useStartNetworkScan();
  const { mutateAsync: startScan, isPending: isStarting } = useStartScan();
  const { mutateAsync: triggerBatch, isPending: isTriggering } =
    useTriggerSmartScanBatch();
  const isPending = isCreating || isStarting || isTriggering;

  async function submitSmart() {
    if (smartBlocked || !network.cidr) {
      setError(smartBlocked);
      return;
    }
    const result = await triggerBatch({
      network_cidr: network.cidr,
      ...(scanHow.excludeSlow && { exclude_slow: true }),
    });
    toast.success(smartBatchMessage(result));
    onSubmitted?.();
    onClose();
  }

  async function submitScan() {
    if (activeHostCount === 0) {
      setError("No active hosts found in this network.");
      return;
    }
    const settingsError = scanHow.validate();
    if (settingsError) {
      setError(settingsError);
      return;
    }
    const s = scanHow.settings();
    const scan = await createNetworkScan({
      networkId: network.id ?? "",
      profileId: s.profile_id,
      scanType: s.scan_type,
      ports: s.ports,
      osDetection: s.os_detection,
      ...(scanHow.excludeSlow && { excludeSlow: true }),
    });
    if (scan?.id) {
      await startScan(scan.id);
    }
    // The server leaves excluded hosts out, so count the scan's own targets.
    const targetCount = scan?.targets?.length ?? activeHostCount;
    toast.success(
      `Scan queued for ${targetCount} active host${targetCount !== 1 ? "s" : ""}`,
    );
    onSubmitted?.();
    onClose();
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (checkingSlowTargets) return;
    setError(null);
    try {
      if (scanHow.how === "smart") await submitSmart();
      else await submitScan();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Failed to start scan.";
      setError(msg);
      toast.error(msg);
    }
  }

  const submitDisabled =
    scanHow.how === "smart"
      ? smartBlocked !== null
      : checkingSlowTargets || hostsLoading || activeHostCount === 0;
  const submitLabel = isPending
    ? "Starting…"
    : scanHow.how === "smart"
      ? "Run Smart scan"
      : scanHow.excludeSlow
        ? "Scan remaining hosts"
        : `Scan ${activeHostCount > 0 ? activeHostCount + " " : ""}host${activeHostCount !== 1 ? "s" : ""}`;

  return (
    <>
      <div
        className="fixed inset-0 bg-black/50 z-40"
        onClick={onClose}
        aria-hidden="true"
      />
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        className={cn(
          "fixed z-50 inset-0 m-auto",
          "w-full max-w-md h-fit max-h-[90vh] overflow-y-auto",
          "bg-surface border border-border rounded-lg shadow-xl",
          "flex flex-col",
        )}
      >
        <div className="flex items-center justify-between px-5 py-4 border-b border-border">
          <h2
            id={`${id}-title`}
            className="text-sm font-semibold text-text-primary"
          >
            Scan Active Hosts
          </h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close dialog"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="px-5 py-4 space-y-5">
          <div className="rounded bg-surface-raised border border-border p-3 space-y-1">
            <p className="text-xs font-medium text-text-primary">
              {network.name}
            </p>
            <p className="text-xs font-mono text-text-muted">{network.cidr}</p>
            {hostsLoading ? (
              <div className="flex items-center gap-1.5 text-xs text-text-muted">
                <Loader2 className="h-3 w-3 animate-spin" />
                Checking active hosts…
              </div>
            ) : hostsError && !hostsData ? (
              <p className="text-xs text-danger">Failed to load hosts.</p>
            ) : (
              <p className="text-xs text-text-secondary">
                <span
                  className={cn(
                    "font-medium",
                    activeHostCount > 0 ? "text-success" : "text-text-muted",
                  )}
                >
                  {activeHostCount}
                </span>{" "}
                active host{activeHostCount !== 1 ? "s" : ""}
                {(scanHow.how === "smart" || scanHow.excludeSlow) ? " in this network" : " will be scanned"}
              </p>
            )}
          </div>

          <ScanHowFields
            id={id}
            state={scanHow}
            slowTargets={slowTargets}
            smartPanel={
              <SmartPanel
                scope={smartScope}
                summary={smartQuery.data}
                isLoading={smartQuery.isLoading}
                error={smartQuery.error}
                onNavigate={onClose}
              />
            }
          />

          {error && (
            <p role="alert" className="text-xs text-danger">
              {error}
            </p>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <Button variant="secondary" type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" loading={isPending} disabled={submitDisabled}>
              {submitLabel}
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
