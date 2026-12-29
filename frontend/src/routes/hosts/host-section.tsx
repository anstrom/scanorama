import { useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

// Defer queries until the section is first opened. Keep editors mounted
// after that, including their validation errors and unsaved drafts.
export function HostSection({ label, initiallyOpen = false, children }: {
  label: string;
  initiallyOpen?: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(initiallyOpen ? true : undefined);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <section className="border-t border-border">
      <h3>
        <button type="button" aria-expanded={!!open} onClick={() => setOpen(!open)}
          className="flex w-full items-center justify-between gap-2 py-3 text-left font-medium hover:text-text-primary">
          {label}
          <Chevron aria-hidden className="size-4 shrink-0 text-text-muted" />
        </button>
      </h3>
      {open !== undefined && <div hidden={!open} className="space-y-4 pb-4">{children}</div>}
    </section>
  );
}
