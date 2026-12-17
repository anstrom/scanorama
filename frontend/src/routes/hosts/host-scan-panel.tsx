import { useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useScan } from "../../api/hooks/use-scans";
import { ScanDetailPanel } from "../../components";
import { useToast } from "../../components/toast-provider";

interface HostScanPanelProps {
  scanId: string;
  onClose: () => void;
  onScanAgain?: (targets: string[]) => void;
}

const isActive = (status?: string) =>
  status === "pending" || status === "running";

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
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const status = scan?.status;
  const wasActive = useRef(false);
  const reportedError = useRef(false);

  // The results query stops polling as soon as the scan reports a terminal
  // status, possibly before it fetched the final rows: refetch them once.
  useEffect(() => {
    if (isActive(status)) {
      wasActive.current = true;
    } else if (status && wasActive.current) {
      wasActive.current = false;
      void queryClient.invalidateQueries({
        queryKey: ["scans", "results", scanId],
      });
    }
  }, [status, scanId, queryClient]);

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
