import { cn } from "../lib/utils";
import { controlStyles } from "../lib/table-styles";
import { LengthError } from "./length-error";

/** The API's limit for the reason of a manual device type or OS. */
export const MAX_OVERRIDE_REASON = 500;

/** The reason a manual value was set with, as readers see it. */
export function ManualReason({ reason }: { reason: string }) {
  return (
    <p className="text-[11px] text-text-muted whitespace-pre-wrap break-words">Reason: {reason}</p>
  );
}

interface ReasonFieldProps {
  value: string;
  onChange: (value: string) => void;
  autoFocus?: boolean;
}

/** The optional reason of a manual value. Multiline, so a stored reason is not flattened. */
export function ReasonField({ value, onChange, autoFocus }: ReasonFieldProps) {
  return (
    <>
      <label className="flex items-start gap-2 text-xs">
        <span className="text-text-muted w-28 shrink-0">Reason (optional)</span>
        <textarea
          rows={2}
          autoFocus={autoFocus}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className={cn(controlStyles.field, "flex-1 h-auto py-1")}
        />
      </label>
      <LengthError label="Reason" value={value} max={MAX_OVERRIDE_REASON} />
    </>
  );
}
