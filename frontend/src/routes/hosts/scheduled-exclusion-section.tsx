import type { HostWithDetails } from "./types";

export function ScheduledExclusionSection({
  host,
  canEdit,
  disabled,
  onChange,
}: {
  host: HostWithDetails;
  canEdit: boolean;
  disabled: boolean;
  onChange: (excluded: boolean) => void;
}) {
  if (!canEdit && !host.exclude_scheduled_scans) return null;

  return (
    <section className="space-y-1 text-xs">
      {canEdit ? (
        <label className="flex items-center gap-2 font-medium text-text-primary">
          <input
            type="checkbox"
            checked={host.exclude_scheduled_scans ?? false}
            disabled={disabled}
            className="accent-accent"
            onChange={(event) => onChange(event.target.checked)}
          />
          Exclude from scheduled scans
        </label>
      ) : (
        <p className="font-medium text-text-primary">Excluded from scheduled scans</p>
      )}
      <p className="text-text-muted">
        Includes scheduled Smart scans. Manual scans and discovery are unchanged.
      </p>
    </section>
  );
}
