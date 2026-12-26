import { charCount, overLimit } from "../lib/utils";

/**
 * Says that a field's text is over its limit. The field keeps what was typed;
 * the caller blocks saving while overLimit is true.
 */
export function LengthError({ label, value, max }: { label: string; value: string; max: number }) {
  if (!overLimit(value, max)) return null;
  return (
    <p role="alert" className="text-xs text-danger">
      {label}: {charCount(value.trim())} of {max} characters. Shorten it to save.
    </p>
  );
}
