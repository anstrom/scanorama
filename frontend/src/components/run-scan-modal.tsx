import { useSlowTargets } from "../api/hooks/use-slow-targets";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { useState, useId } from "react";
import { X, Loader2, Network } from "lucide-react";
import { Button } from "./button";
import { PaginationBar } from "./pagination-bar";
import { useNetworks } from "../api/hooks/use-networks";
import { useCreateScan, useStartScan } from "../api/hooks/use-scans";
import {
  useSmartScanSuggestions,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";
import { useToast } from "./toast-provider";
import { cidrTooLargeToScan, cn } from "../lib/utils";
import {
  selectedOwners,
  smartBatchMessage,
  smartBlocker,
  smartScopeFor,
  useScanHow,
} from "./scan-how";
import { ScanHowFields, SmartPanel } from "./scan-how-fields";

type Source = "manual" | "network";

/** Splits free-text targets on commas and whitespace. */
function parseTargets(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((t) => t.trim())
    .filter(Boolean);
}

/** The most targets one scan accepts. */
export const MAX_SCAN_TARGETS = 100;

export interface RunScanModalProps {
  /** Pre-fill the target field (e.g. a host IP from the Hosts page). */
  initialTarget?: string;
  targetHostIDs?: Record<string, string>;
  /**
   * Pre-set targets for bulk scanning (e.g. IPs from a multi-host selection).
   * When provided the target source section is hidden and these IPs are used
   * directly as scan targets.
   */
  initialTargets?: string[];
  onClose: () => void;
  /**
   * Called after the scan is submitted, with the new scan ID. started is
   * false when the scan was created but could not be started, so it stays
   * pending.
   */
  onSubmitted?: (scanId?: string, started?: boolean) => void;
}

export function RunScanModal({
  initialTarget = "",
  initialTargets,
  targetHostIDs,
  onClose,
  onSubmitted,
}: RunScanModalProps) {
  const id = useId();
  const dismissProps = useDialogDismiss(onClose);

  // When initialTargets is provided the source UI is locked to those IPs.
  const lockedTargets =
    initialTargets && initialTargets.length > 0 ? initialTargets : null;

  // Source: manual free-text entry vs. picking a registered network
  const [source, setSource] = useState<Source>("manual");
  const [selectedNetworkId, setSelectedNetworkId] = useState("");

  // Manual target text
  const [target, setTarget] = useState(initialTarget);

  // How the scan runs: Smart, a profile with overrides, or custom settings.
  const scanHow = useScanHow();
  const [error, setError] = useState<string | null>(null);
  const { toast } = useToast();

  const [networkPage, setNetworkPage] = useState(1);
  const {
    data: networksData,
    isLoading: networksLoading,
    isError: networksError,
  } = useNetworks({
    page: networkPage,
    page_size: 100,
  });
  const totalNetworkPages = Math.max(networkPage, networksData?.pagination?.total_pages ?? 1);
  function changeNetworkPage(page: number) {
    setSelectedNetworkId("");
    setNetworkPage(page);
    setError(null);
  }
  const networks = networksData?.data ?? [];
  const selectedNetwork =
    networks.find((n) => n.id === selectedNetworkId) ?? null;

  const previewTargets =
    lockedTargets ??
    (source === "network"
      ? selectedNetwork?.cidr
        ? [selectedNetwork.cidr]
        : []
      : parseTargets(target));
  const smartScope = smartScopeFor(previewTargets);
  const slowTargets = useSlowTargets(previewTargets, scanHow.how === "smart");
  const smartCidr = "cidr" in smartScope ? smartScope.cidr : undefined;
  const checkingSlowTargets = scanHow.manyPorts && !scanHow.excludeSlow && slowTargets.isLoading;
  const smartQuery = useSmartScanSuggestions(
    scanHow.how === "smart" && !!smartCidr,
    smartCidr,
  );

  // Mutations
  const { mutateAsync: createScan, isPending: isCreating } = useCreateScan();
  const { mutateAsync: startScan, isPending: isStarting } = useStartScan();
  const { mutateAsync: triggerBatch, isPending: isTriggering } =
    useTriggerSmartScanBatch();
  const isPending = isCreating || isStarting || isTriggering;

  function handleSourceChange(s: Source) {
    setSource(s);
    setError(null);
    if (s === "manual") {
      setSelectedNetworkId("");
    }
  }

  async function handleSmartSubmit() {
    const blocker = smartBlocker(smartScope, smartQuery.data);
    if (blocker || !smartCidr) {
      setError(blocker);
      return;
    }
    try {
      const result = await triggerBatch({
        ...(targetHostIDs?.[smartCidr]
          ? { host_ids: [targetHostIDs[smartCidr]] }
          : { network_cidr: smartCidr }),
        ...(scanHow.excludeSlow && { exclude_slow: true }),
      });
      toast.success(smartBatchMessage(result));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to queue Smart scan.");
      return;
    }
    onSubmitted?.();
    onClose();
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (checkingSlowTargets) return;
    setError(null);

    if (scanHow.how === "smart") {
      await handleSmartSubmit();
      return;
    }

    // Resolve targets and auto-generated name based on source mode
    let effectiveTargets: string[];
    let scanName: string;

    if (lockedTargets) {
      effectiveTargets = lockedTargets;
      scanName =
        "Ad-hoc scan: " +
        effectiveTargets[0] +
        (effectiveTargets.length > 1
          ? " +" + (effectiveTargets.length - 1)
          : "");
    } else if (source === "network") {
      if (!selectedNetwork) {
        setError("Please select a network.");
        return;
      }
      if (!selectedNetwork.cidr) {
        setError("The selected network has no CIDR configured.");
        return;
      }
      if (cidrTooLargeToScan(selectedNetwork.cidr)) {
        setError(
          selectedNetwork.cidr +
            " covers more than 65,536 addresses, the most one scan can " +
            "target. Use Smart scan, or scan a smaller range.",
        );
        return;
      }
      effectiveTargets = [selectedNetwork.cidr];
      const label = selectedNetwork.name
        ? selectedNetwork.name + " (" + selectedNetwork.cidr + ")"
        : selectedNetwork.cidr;
      scanName = "Scan: " + label;
    } else {
      const trimmedTarget = target.trim();
      if (!trimmedTarget) {
        setError("Please enter at least one target.");
        return;
      }
      effectiveTargets = parseTargets(trimmedTarget);
      if (effectiveTargets.length > MAX_SCAN_TARGETS) {
        setError(
          "Too many targets (" + effectiveTargets.length + "). Maximum is " +
            MAX_SCAN_TARGETS +
            ".",
        );
        return;
      }
      scanName =
        "Ad-hoc scan: " +
        effectiveTargets[0] +
        (effectiveTargets.length > 1
          ? " +" + (effectiveTargets.length - 1)
          : "");
    }

    const settingsError = scanHow.validate();
    if (settingsError) {
      setError(settingsError);
      return;
    }

    let result: Awaited<ReturnType<typeof createScan>> | undefined;
    try {
      // An editable host target may have been replaced or joined by plain addresses.
      const bindings = selectedOwners(effectiveTargets, targetHostIDs);
      result = await createScan({
        ...(bindings && { target_host_ids: bindings }),
        name: scanName,
        targets: effectiveTargets,
        ...scanHow.settings(),
        ...(scanHow.excludeSlow && { exclude_slow: true }),
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create scan.");
      return;
    }

    const scanId = result?.id;
    if (scanId) {
      try {
        await startScan(scanId);
      } catch {
        // Scan was created but start failed — it sits as pending.
        setError(
          'Scan was created but could not be started. It will appear as "pending" in the Scans page.',
        );
        onSubmitted?.(scanId?.toString(), false);
        return;
      }
    }

    onSubmitted?.(scanId ?? undefined, true);
    onClose();
  }

  return (
    <>
      {/* Backdrop */}
      <div
        // z-50 like the dialog: opened from a host panel (also z-50), the
        // backdrop must cover that panel too.
        className="fixed inset-0 bg-black/50 z-50"
        onClick={onClose}
        aria-hidden="true"
      />

      {/* Dialog */}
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
        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b border-border sticky top-0 bg-surface z-10">
          <h2
            id={`${id}-title`}
            className="text-sm font-semibold text-text-primary"
          >
            Run Scan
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

        {/* Body */}
        <form onSubmit={handleSubmit} className="px-5 py-4 space-y-5">
          {/* Locked targets (bulk scan from host selection) */}
          {lockedTargets ? (
            <div className="space-y-1.5">
              <span className="block text-xs font-medium text-text-primary">
                Targets
                <span className="ml-1.5 text-text-muted font-normal">
                  ({lockedTargets.length} host
                  {lockedTargets.length !== 1 ? "s" : ""})
                </span>
              </span>
              <div
                className={cn(
                  "px-3 py-2 rounded border border-border bg-surface-raised",
                  "max-h-28 overflow-y-auto",
                )}
              >
                <p className="font-mono text-xs text-text-secondary leading-5">
                  {lockedTargets.join(", ")}
                </p>
              </div>
            </div>
          ) : (
            <>
              {/* Target source toggle */}
              <div className="space-y-1.5">
                <span className="block text-xs font-medium text-text-primary">
                  Target source
                </span>
                <div
                  role="radiogroup"
                  aria-label="Target source"
                  className="flex rounded border border-border overflow-hidden text-xs"
                >
                  {(["manual", "network"] as Source[]).map((s) => (
                    <button
                      key={s}
                      type="button"
                      role="radio"
                      aria-checked={source === s}
                      onClick={() => handleSourceChange(s)}
                      className={cn(
                        "flex-1 py-1.5 text-center transition-colors",
                        source === s
                          ? "bg-action text-on-action font-medium"
                          : "text-text-secondary hover:bg-surface-raised",
                      )}
                    >
                      {s === "manual" ? "Manual" : "Network"}
                    </button>
                  ))}
                </div>
              </div>

              {/* Manual: free-text target */}
              {source === "manual" && (
                <div className="space-y-1.5">
                  <label
                    htmlFor={`${id}-target`}
                    className="block text-xs font-medium text-text-primary"
                  >
                    Target
                  </label>
                  <input
                    id={`${id}-target`}
                    type="text"
                    value={target}
                    onChange={(e) => setTarget(e.target.value)}
                    placeholder={
                      scanHow.how === "smart"
                        ? "192.168.1.1 or 10.0.0.0/24"
                        : "192.168.1.1, 10.0.0.0/24, myserver.local…"
                    }
                    autoFocus
                    className={cn(
                      "w-full px-3 py-1.5 text-xs rounded border border-border font-mono",
                      "bg-surface text-text-primary placeholder:text-text-muted",
                      "focus:outline-none focus:ring-1 focus:ring-border",
                    )}
                  />
                  <p className="text-xs text-text-muted">
                    {scanHow.how === "smart"
                      ? "One IP or CIDR range."
                      : "Comma-separated IPs, CIDR ranges, or hostnames."}
                  </p>
                </div>
              )}

              {/* Network: registered network picker */}
              {source === "network" && (
                <div className="space-y-2">
                  <label
                    htmlFor={`${id}-network`}
                    className="block text-xs font-medium text-text-primary"
                  >
                    Network
                  </label>

                  {networksLoading ? (
                    <div className="flex items-center gap-2 text-xs text-text-muted py-1">
                      <Loader2 className="h-3 w-3 animate-spin" />
                      Loading networks…
                    </div>
                  ) : networksError && networks.length === 0 ? (
                    <p className="text-xs text-danger py-1">Failed to load networks.</p>
                  ) : networks.length === 0 ? (
                    <p className="text-xs text-text-muted py-1">
                      No networks found. Add one on the Networks page first.
                    </p>
                  ) : (
                    <select
                      id={`${id}-network`}
                      value={selectedNetworkId}
                      onChange={(e) => setSelectedNetworkId(e.target.value)}
                      aria-label="Select network"
                      className={cn(
                        "w-full px-3 py-1.5 text-xs rounded border border-border",
                        "bg-surface text-text-primary",
                        "focus:outline-none focus:ring-1 focus:ring-border",
                      )}
                    >
                      <option value="">— Select a network —</option>
                      {networks.map((n) => (
                        <option key={n.id} value={n.id ?? ""}>
                          {n.name
                            ? n.name + (n.cidr ? " — " + n.cidr : "")
                            : (n.cidr ?? "")}
                        </option>
                      ))}
                    </select>
                  )}

                  {totalNetworkPages > 1 && (
                    <PaginationBar
                      page={networkPage}
                      totalPages={totalNetworkPages}
                      onPrev={() => changeNetworkPage(networkPage - 1)}
                      onNext={() => changeNetworkPage(networkPage + 1)}
                      className="border-0 pt-0"
                    />
                  )}
                  {/* Selected network info pill */}
                  {selectedNetwork && (
                    <div className="flex items-center gap-2 px-3 py-2 rounded bg-surface-raised border border-border/50 text-xs">
                      <Network className="h-3.5 w-3.5 text-text-muted shrink-0" />
                      <div className="min-w-0 flex-1">
                        <span className="font-mono text-text-primary">
                          {selectedNetwork.cidr}
                        </span>
                        {selectedNetwork.active_host_count != null && (
                          <span className="ml-2 text-text-muted">
                            {selectedNetwork.active_host_count}
                            {" active host"}
                            {selectedNetwork.active_host_count !== 1 ? "s" : ""}
                          </span>
                        )}
                      </div>
                      <span
                        className={cn(
                          "shrink-0 px-1.5 py-0.5 rounded text-[11px] font-medium",
                          selectedNetwork.is_active
                            ? "bg-success/15 text-success"
                            : "bg-text-muted/15 text-text-muted",
                        )}
                      >
                        {selectedNetwork.is_active ? "active" : "inactive"}
                      </span>
                    </div>
                  )}

                  <p className="text-xs text-text-muted">
                    The network's full CIDR range will be used as the scan
                    target.
                  </p>
                </div>
              )}
            </>
          )}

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

          {/* Inline error */}
          {error && (
            <p role="alert" className="text-xs text-danger">
              {error}
            </p>
          )}

          {/* Footer */}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="secondary" type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              loading={isPending}
              disabled={
                checkingSlowTargets ||
                (scanHow.how === "smart" && smartBlocker(smartScope, smartQuery.data) !== null)
              }
            >
              {isPending
                ? "Starting\u2026"
                : scanHow.how === "smart"
                  ? "Run Smart scan"
                  : "Run scan"}
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
