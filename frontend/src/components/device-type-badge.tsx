import { cn } from "../lib/utils";
import {
  DEVICE_TYPE_META,
  deviceTypeProvenance,
  toDeviceType,
} from "../lib/device-types";

interface DeviceTypeBadgeProps {
  /** Device type from the API; missing or unrecognised values show as Unknown. */
  type?: string | null;
  /** "inferred", "confirmed" or "manual"; drives the tooltip and the manual marker. */
  source?: string | null;
  /** Classifier confidence 0-100 for inferred types. */
  confidence?: number | null;
  className?: string;
}

/** A device type label with its icon. */
export function DeviceTypeBadge({
  type,
  source,
  confidence,
  className,
}: DeviceTypeBadgeProps) {
  const t = toDeviceType(type);
  const { label, icon: Icon } = DEVICE_TYPE_META[t];
  const unknown = t === "unknown";
  const manual = source === "manual";

  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-xs font-medium whitespace-nowrap",
        unknown
          ? "text-text-muted"
          : "bg-surface-raised text-text-secondary border border-border/60",
        className,
      )}
      title={`${label} · ${deviceTypeProvenance(source, confidence)}`}
      data-device-type={t}
      data-source={source ?? undefined}
    >
      <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      {label}
      {manual && (
        <span className="text-[10px] text-text-muted" aria-label="set manually">
          ·&nbsp;manual
        </span>
      )}
    </span>
  );
}
