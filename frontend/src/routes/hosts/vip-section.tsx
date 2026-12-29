import type { HostWithDetails } from "./types";

export function VIPSection({
  host,
  canEdit,
  disabled,
  onChange,
}: {
  host: HostWithDetails;
  canEdit: boolean;
  disabled: boolean;
  onChange: (isVIP: boolean) => void;
}) {
  if (!canEdit && !host.is_vip) return null;

  return (
    <section className="space-y-1 text-xs">
      {canEdit ? (
        <label className="flex items-center gap-2 font-medium text-text-primary">
          <input
            type="checkbox"
            checked={host.is_vip ?? false}
            disabled={disabled}
            className="accent-accent"
            onChange={(event) => onChange(event.target.checked)}
          />
          Floating VIP / cluster address
        </label>
      ) : (
        <p className="font-medium text-text-primary">Floating VIP / cluster address</p>
      )}
      <p className="text-text-muted">
        {host.vip_origin === "detected" && "Detected automatically. "}
        {host.vip_origin === "user" && "Set manually. "}
        Skips MAC conflict alerts and MAC-based host matching during failover.
      </p>
      {host.is_vip && host.vip_reason && (
        <p className="whitespace-pre-wrap break-words text-text-secondary">{host.vip_reason}</p>
      )}
    </section>
  );
}
