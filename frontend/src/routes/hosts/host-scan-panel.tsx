import { useEffect, useRef } from "react";
import { useScan } from "../../api/hooks/use-scans";
import { ScanDetailPanel } from "../../components";
import { useToast } from "../../components/toast-provider";

interface HostScanPanelProps {
  scanId: string;
  onClose: () => void;
  onScanAgain?: (targets: string[]) => void;
}

/**
 * The scan just started from the host details panel, shown beside it.
 * useScan polls while the scan is pending or running, so the panel follows
 * the scan to its result without leaving the host.
 */
export function HostScanPanel({
  scanId,
  onClose,
  onScanAgain,
}: HostScanPanelProps) {
  const { data: scan, isError } = useScan(scanId);
  const { toast } = useToast();
  const reportedError = useRef(false);

  // A scan that can't be loaded (deleted, server error) closes the panel
  // with a message instead of leaving nothing on screen.
  useEffect(() => {
    // onClose is a new function each render; report the failure once.
    if (!isError || reportedError.current) return;
    reportedError.current = true;
    toast.error("Could not load the scan. Find it on the Scans page.");
    onClose();
  }, [isError, onClose, toast]);

  if (!scan) return null;
  return (
    <ScanDetailPanel
      scan={scan}
      onClose={onClose}
      besideHostPanel
      onScanAgain={onScanAgain}
    />
  );
}
