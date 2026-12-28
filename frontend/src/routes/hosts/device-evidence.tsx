import type { deviceEvidence } from "./observations";

export function DeviceEvidence({ evidence }: { evidence: NonNullable<ReturnType<typeof deviceEvidence>> }) {
  return (
    <div className="min-w-0 wrap-anywhere">
      <div className="text-xs text-text-secondary">{evidence.value}</div>
      <div className="text-[11px] text-text-muted">{evidence.label}</div>
    </div>
  );
}
