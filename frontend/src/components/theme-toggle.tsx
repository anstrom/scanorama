import { useState, useRef, useEffect, type FocusEvent, type KeyboardEvent } from "react";
import { Sun, Moon, SquareTerminal, Check } from "lucide-react";
import { THEMES, useTheme, type Theme } from "../hooks/use-theme";
import { cn } from "../lib/utils";

const THEME_META: Record<Theme, { label: string; icon: typeof Sun }> = {
  light: { label: "Light", icon: Sun },
  dark: { label: "Dark", icon: Moon },
  terminal: { label: "Terminal", icon: SquareTerminal },
};

/** A button showing the current theme that opens a menu of all of them. */
export function ThemeToggle() {
  const { theme, setTheme } = useTheme();
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const { label, icon: CurrentIcon } = THEME_META[theme];

  useEffect(() => {
    if (!open) return;
    function handleOutside(e: MouseEvent) {
      if (!containerRef.current?.contains(e.target as Node)) setOpen(false);
    }
    document.addEventListener("mousedown", handleOutside);
    return () => document.removeEventListener("mousedown", handleOutside);
  }, [open]);

  function close() {
    setOpen(false);
    buttonRef.current?.focus();
  }

  function choose(next: Theme) {
    setTheme(next);
    close();
  }

  function onKeyDown(e: KeyboardEvent) {
    if (open && e.key === "Escape") {
      e.stopPropagation();
      close();
    }
  }

  // Close when focus moves elsewhere. A blur without a target is left alone:
  // Safari gives a clicked button no focus, and closing then would drop the click.
  function onBlur(e: FocusEvent) {
    if (e.relatedTarget && !containerRef.current?.contains(e.relatedTarget)) setOpen(false);
  }

  return (
    <div
      ref={containerRef}
      className="relative inline-flex"
      onKeyDown={onKeyDown}
      onBlur={onBlur}
    >
      <button
        ref={buttonRef}
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-label={`Theme: ${label}`}
        aria-expanded={open}
        title="Theme"
        className="p-1.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
      >
        <CurrentIcon className="h-4 w-4" aria-hidden="true" />
      </button>

      {open && (
        <div
          role="group"
          aria-label="Theme"
          className="absolute right-0 top-full mt-1 z-30 w-36 bg-surface border border-border rounded-md shadow-lg py-1"
        >
          {THEMES.map((option) => {
            const { label: optionLabel, icon: Icon } = THEME_META[option];
            const checked = option === theme;
            return (
              <button
                key={option}
                type="button"
                aria-pressed={checked}
                onClick={() => choose(option)}
                className={cn(
                  "w-full flex items-center gap-2 text-left px-3 py-1.5 text-xs hover:bg-surface-raised",
                  checked ? "text-text-primary font-medium" : "text-text-secondary",
                )}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span className="flex-1">{optionLabel}</span>
                {checked && <Check className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
