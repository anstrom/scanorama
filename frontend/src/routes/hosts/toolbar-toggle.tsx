import type { ElementType, ReactNode } from "react";
import { cn } from "../../lib/utils";

interface ToolbarToggleProps {
  /** Accessible name. */
  name: string;
  /** Visible text; phones show only the icon. */
  label: string;
  icon: ElementType;
  pressed: boolean;
  /** Highlights the button; follows `pressed` when omitted. */
  active?: boolean;
  title?: string;
  onClick: () => void;
  children?: ReactNode;
}

/** A toolbar button that shows or hides a panel above the hosts table. */
export function ToolbarToggle({
  name, label, icon: Icon, pressed, active = pressed, title, onClick, children,
}: ToolbarToggleProps) {
  return (
    <button
      type="button"
      aria-label={name}
      aria-pressed={pressed}
      title={title}
      onClick={onClick}
      className={cn(
        "flex items-center gap-1 h-7 px-2 rounded border text-xs transition-colors",
        active
          ? "border-accent text-accent bg-accent/10"
          : "border-border text-text-muted hover:text-text-primary hover:bg-surface-raised",
      )}
    >
      <Icon className="h-3.5 w-3.5" />
      <span className="hidden sm:inline">{label}</span>
      {children}
    </button>
  );
}
