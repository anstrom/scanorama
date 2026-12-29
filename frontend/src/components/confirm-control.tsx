import { useEffect, useRef } from "react";
import { Button } from "./button";

interface ConfirmControlProps {
  /** What is confirmed, e.g. "OS"; names the control for screen readers. */
  what: string;
  confirmed: boolean;
  disabled: boolean;
  onConfirm: () => void;
  /** Hands a confirmed value back to detection. */
  onClear: () => void;
}

/**
 * Lets the user confirm that a detected value is right. Until then it is a
 * button; a confirmed value shows a ticked box, and clearing it hands the value
 * back to detection.
 */
export function ConfirmControl({
  what,
  confirmed,
  disabled,
  onConfirm,
  onClear,
}: ConfirmControlProps) {
  const root = useRef<HTMLSpanElement>(null);
  /** The state the user asked for, until it is shown. */
  const requested = useRef<boolean | null>(null);

  // The button and the box replace each other, which would drop keyboard focus.
  useEffect(() => {
    if (disabled || requested.current !== confirmed) return;
    requested.current = null;
    if (document.activeElement === document.body) {
      root.current?.querySelector<HTMLElement>("button, input")?.focus();
    }
  }, [confirmed, disabled]);

  function request(next: boolean) {
    requested.current = next;
    (next ? onConfirm : onClear)();
  }

  return (
    <span ref={root} className="inline-flex">
      {confirmed ? (
        <label
          className="flex items-center gap-1 text-xs text-text-muted"
          title="Scans keep this. Clear the tick to detect it automatically again."
        >
          <input
            type="checkbox"
            aria-label={`${what} confirmed`}
            checked
            disabled={disabled}
            onChange={() => request(false)}
            className="accent-accent"
          />
          Confirmed
        </label>
      ) : (
        <Button
          type="button"
          variant="secondary"
          className="px-2 py-0.5 text-[11px]"
          aria-label={`Correct · ${what}`}
          title="Confirm that this is right. Scans then keep it."
          disabled={disabled}
          onClick={() => request(true)}
        >
          Correct
        </Button>
      )}
    </span>
  );
}
