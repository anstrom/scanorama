import { useSetDeviceType } from "../api/hooks/use-hosts";
import type { components } from "../api/types";
import { getErrorMessage } from "../api/errors";
import { cn } from "../lib/utils";
import { controlStyles } from "../lib/table-styles";
import {
  DEVICE_TYPES,
  DEVICE_TYPE_META,
  deviceTypeProvenance,
  isDeviceType,
  toDeviceType,
} from "../lib/device-types";
import { DeviceTypeBadge } from "./device-type-badge";
import { useToast } from "./toast-provider";

/** Select value meaning "no manual override; let the classifier decide". */
const AUTOMATIC = "";

/** One signal behind an inferred device type, as the API returns it. */
type DeviceTypeEvidence = components["schemas"]["handlers.DeviceTypeEvidenceResponse"];
type EvidenceSource = NonNullable<DeviceTypeEvidence["source"]>;

/** How each evidence source reads in the panel ("from OS guess: ..."). */
const EVIDENCE_LABELS: Record<EvidenceSource, string> = {
  os_guess: "OS guess",
  os_manual: "OS set manually",
  vendor: "MAC vendor",
  hostname: "hostname",
  port: "open port",
  port_category: "port category",
  mdns: "mDNS service",
  banner: "banner",
  snmp_sysdescr: "SNMP description",
  snmp_sysobjectid: "SNMP object ID",
};

interface DeviceTypeEditorProps {
  hostId: string;
  type?: string | null;
  source?: string | null;
  confidence?: number | null;
  /** Signals behind an inferred type, most points first. */
  evidence?: DeviceTypeEvidence[] | null;
}

/**
 * Shows a host's device type and lets the user override it. Choosing
 * "Automatic" clears a manual override so the classifier takes over again.
 */
export function DeviceTypeEditor({
  hostId,
  type,
  source,
  confidence,
  evidence,
}: DeviceTypeEditorProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useSetDeviceType();
  const manual = source === "manual";
  const current = manual ? toDeviceType(type) : AUTOMATIC;

  async function handleChange(value: string) {
    if (value === current) return;
    const deviceType = isDeviceType(value) ? value : null;
    try {
      await mutateAsync({ hostId, deviceType });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to update device type."));
      return;
    }
    toast.success(
      deviceType
        ? `Device type set to ${DEVICE_TYPE_META[deviceType].label}.`
        : "Device type is detected automatically again.",
    );
  }

  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-2">
        <DeviceTypeBadge type={type} source={source} confidence={confidence} />
        <label className="sr-only" htmlFor={`device-type-${hostId}`}>
          Device type
        </label>
        <select
          id={`device-type-${hostId}`}
          value={current}
          disabled={isPending}
          onChange={(e) => void handleChange(e.target.value)}
          className={cn(controlStyles.field, "ml-auto disabled:opacity-50")}
        >
          <option value={AUTOMATIC}>Automatic</option>
          {DEVICE_TYPES.map((t) => (
            <option key={t} value={t}>
              {DEVICE_TYPE_META[t].label}
            </option>
          ))}
        </select>
      </div>
      <p className="text-[11px] text-text-muted">
        {deviceTypeProvenance(source, confidence)}
      </p>
      {!manual && evidence && evidence.length > 0 && (
        <ul aria-label="Device type evidence" className="space-y-0.5 text-[11px] text-text-muted">
          {evidence.map((e, i) => (
            <li key={`${e.source}-${e.detail}-${i}`} className="flex gap-2">
              <span className="min-w-0 break-words">
                from {e.source ? EVIDENCE_LABELS[e.source] : "signal"}: {e.detail}
              </span>
              {e.points != null && (
                <span className="ml-auto shrink-0 tabular-nums">+{e.points}</span>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
