import { useSetDeviceType } from "../api/hooks/use-hosts";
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

interface DeviceTypeEditorProps {
  hostId: string;
  type?: string | null;
  source?: string | null;
  confidence?: number | null;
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
    </div>
  );
}
