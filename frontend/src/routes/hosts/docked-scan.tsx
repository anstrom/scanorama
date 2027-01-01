import { hostOwner, selectedOwners } from "../../components/scan-how";
import { HostScanPanel } from "./host-scan-panel";
import { SmartScanPanel } from "./smart-scan-panel";
import type { HostResponse } from "./types";

/** What is docked beside a host's panel. */
export interface HostScan {
  hostId: string;
  /** Null shows the host's Smart Scan run instead of a single scan. */
  scanId: string | null;
  owners?: Record<string, string>;
}

/** The scan or Smart Scan run beside the host panel, one at a time. */
export function DockedScan({ host, scan, onChange, onScanAgain }: {
  host: Partial<HostResponse>;
  scan: HostScan;
  onChange: (scan: HostScan | null) => void;
  onScanAgain: (target: { text: string; owners?: Record<string, string> }) => void;
}) {
  if (scan.scanId === null) {
    return (
      <SmartScanPanel
        host={host}
        onClose={() => onChange(null)}
        onScanStarted={(scanId) => onChange({ ...scan, scanId, owners: hostOwner(host.ip_address, host.id) })}
      />
    );
  }
  return (
    <HostScanPanel
      key={scan.scanId}
      scanId={scan.scanId}
      onClose={() => onChange(null)}
      onScanAgain={(targets) => onScanAgain({ text: targets.join(", "), owners: selectedOwners(targets, scan.owners) })}
    />
  );
}
