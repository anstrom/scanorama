interface ConfirmedCheckboxProps {
  /** What is confirmed, e.g. "OS"; names the checkbox for screen readers. */
  what: string;
  confirmed: boolean;
  disabled: boolean;
  onChange: (confirmed: boolean) => void;
}

/**
 * Says whether a user confirmed a detected value. Ticking it confirms that the
 * scanner was right; clearing it hands the value back to detection.
 */
export function ConfirmedCheckbox({ what, confirmed, disabled, onChange }: ConfirmedCheckboxProps) {
  return (
    <label
      className="flex items-center gap-1 text-xs text-text-muted"
      title="Tick when this is right. Scans then keep it."
    >
      <input
        type="checkbox"
        aria-label={`${what} confirmed`}
        checked={confirmed}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
        className="accent-accent"
      />
      Confirmed
    </label>
  );
}
