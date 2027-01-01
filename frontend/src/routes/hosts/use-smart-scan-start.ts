import { getErrorMessage } from "../../api/errors";
import { useStartSmartScanRun } from "../../api/hooks/use-smart-scan-run";
import { useToast } from "../../components/toast-provider";
import { useIsMounted } from "../../hooks/use-is-mounted";

/**
 * Starts a full Smart Scan of a host. onShown is called once there is a run to
 * show, new or already active, unless the caller has left the page by then; a
 * refusal shows the reason the API gives.
 */
export function useSmartScanStart(hostId: string, onShown?: () => void) {
  const { toast } = useToast();
  const mounted = useIsMounted();
  const { mutateAsync, isPending } = useStartSmartScanRun();

  async function start() {
    if (!hostId || isPending) return;
    try {
      await mutateAsync(hostId);
      if (mounted.current) onShown?.();
    } catch (err) {
      toast.error(getErrorMessage(err, "Could not start the Smart Scan."));
    }
  }

  return { start, isPending };
}
