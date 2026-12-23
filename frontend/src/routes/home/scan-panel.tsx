import { useScan } from "../../api/hooks/use-scans";
import { ScanDetailPanel } from "../../components/scan-detail-panel";
import type { ScanResponse } from "./scans-section";

/** The details of the scan a user chose, which follow the scan while it runs. */
export function ScanPanel({
  chosen,
  onClose,
  onScanAgain,
}: {
  /** The row that was chosen, shown until the scan itself has loaded. */
  chosen: ScanResponse;
  onClose: () => void;
  onScanAgain: (targets: string[]) => void;
}) {
  const { data } = useScan(chosen.id ?? "");
  return <ScanDetailPanel scan={data ?? chosen} onClose={onClose} onScanAgain={onScanAgain} />;
}
