import { X } from "lucide-react";
import { cn } from "../../lib/utils";
import { SIGNALS, SIGNAL_BY_ID } from "./signals";

export function SignalBadge({ signal }: { signal: string }) {
  const meta = SIGNAL_BY_ID.get(signal);
  return (
    <span
      title={meta?.description}
      className={cn(
        "inline-block rounded px-1.5 py-0.5 text-[11px] font-medium whitespace-nowrap",
        meta?.tone ?? "bg-text-muted/15 text-text-muted",
      )}
    >
      {meta?.label ?? signal}
    </span>
  );
}

/**
 * Says what each attention label means, in text rather than only a tooltip,
 * which touch and keyboard users never see.
 */
export function SignalHelp() {
  return (
    <details className="text-xs text-text-secondary">
      <summary className="cursor-pointer w-fit text-text-muted hover:text-text-primary focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded">
        What do these labels mean?
      </summary>
      <dl className="mt-1.5 space-y-1.5 rounded-lg border border-border bg-surface p-3">
        {SIGNALS.map((s) => (
          <div key={s.id} className="flex flex-wrap items-baseline gap-x-2">
            <dt>
              <SignalBadge signal={s.id} />
            </dt>
            <dd className="min-w-0 flex-1">{s.description}</dd>
          </div>
        ))}
      </dl>
    </details>
  );
}

export interface FilterChip {
  key: string;
  label: string;
  onRemove: () => void;
}

/** The filters in effect, each removable on its own. */
export function FilterChips({ chips }: { chips: FilterChip[] }) {
  if (chips.length === 0) return null;
  return (
    <ul className="flex flex-wrap items-center gap-1.5" aria-label="Active filters">
      {chips.map((c) => (
        <li
          key={c.key}
          className="inline-flex items-center gap-1 rounded-full border border-accent/30 bg-accent/15 pl-2.5 pr-1 py-0.5 text-xs text-accent"
        >
          <span className="max-w-64 truncate">{c.label}</span>
          <button
            type="button"
            onClick={c.onRemove}
            aria-label={`Remove filter ${c.label}`}
            className="rounded-full p-0.5 hover:bg-accent/20 focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
          >
            <X className="h-3 w-3" aria-hidden />
          </button>
        </li>
      ))}
    </ul>
  );
}
