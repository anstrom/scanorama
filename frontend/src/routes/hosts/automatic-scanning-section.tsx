export function AutomaticScanningSection({
  paused,
  canEdit,
  disabled,
  onChange,
}: {
  paused: boolean;
  canEdit: boolean;
  disabled: boolean;
  onChange: (paused: boolean) => void;
}) {
  if (!canEdit) {
    return (
      <p className="text-xs font-medium text-text-primary">
        {paused ? "Automatic scanning paused" : "Automatic scanning active"}
      </p>
    );
  }

  return (
    <section className="space-y-1 text-xs">
      <label className="flex items-center gap-2 font-medium text-text-primary">
        <input
          type="checkbox"
          checked={paused}
          disabled={disabled}
          className="accent-accent"
          onChange={(event) => onChange(event.target.checked)}
        />
        Pause automatic scanning
      </label>
      <p className="text-text-muted">
        Resuming automatic scanning keeps any scheduled scan exclusion in place.
      </p>
    </section>
  );
}
