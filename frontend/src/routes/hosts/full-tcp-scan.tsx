import { getErrorMessage } from "../../api/errors";
import { useCreateScan, useStartScan } from "../../api/hooks/use-scans";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useIsMounted } from "../../hooks/use-is-mounted";
import { useCan } from "../../lib/permissions";

/** The built-in profile for all TCP ports (db.FullTCPProfileID). */
const FULL_TCP_PROFILE_ID = "template-full-tcp";

/** What a Smart Scan run leaves out, and a button that scans it separately. */
export function FullTCPScan({ hostId, address, onStarted }: {
  hostId: string;
  address: string;
  onStarted: (scanId: string) => void;
}) {
  const { toast } = useToast();
  const mounted = useIsMounted();
  const { mutateAsync: createScan, isPending: isCreating } = useCreateScan();
  const { mutateAsync: startScan, isPending: isStarting } = useStartScan();
  const canScan = useCan("POST", "/scans");
  if (!canScan) return null;

  async function scan() {
    try {
      const created = await createScan({
        name: `All TCP ports: ${address}`,
        targets: [address],
        target_host_ids: { [address]: hostId },
        profile_id: FULL_TCP_PROFILE_ID,
      });
      const scanId = created?.id ?? "";
      await startScan(scanId);
      if (mounted.current) onStarted(scanId);
    } catch (err) {
      toast.error(getErrorMessage(err, "Could not start the scan."));
    }
  }

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
      <p className="min-w-48 flex-1 text-text-secondary">
        Not checked: all 65,535 TCP ports. That can take much longer.
      </p>
      <Button variant="secondary" loading={isCreating || isStarting} onClick={() => void scan()}>
        Scan all TCP ports
      </Button>
    </div>
  );
}
