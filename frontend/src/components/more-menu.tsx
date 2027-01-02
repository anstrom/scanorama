import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { ElementType, KeyboardEvent, ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { Button } from "./button";
import { cn } from "../lib/utils";

interface MoreMenuEntry {
  label: string;
  icon?: ElementType;
  title?: string;
}

/** An entry either does something, or opens a panel in place of the menu. */
export type MoreMenuItem = MoreMenuEntry &
  ({ onSelect: () => void; panel?: never } | { panel: ReactNode; onSelect?: never });

interface MoreMenuProps {
  items: MoreMenuItem[];
  label?: string;
}

/** What is open: the menu, or the panel of the entry with this label. */
type View = { menu: "first" | "last" } | { panel: string };

/**
 * A page's less used actions behind one button. Arrow keys, Home and End move
 * through the menu; Escape closes it, or the panel, and returns to the button.
 */
export function MoreMenu({ items, label = "More" }: MoreMenuProps) {
  const [view, setView] = useState<View | null>(null);
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const popup = useRef<HTMLDivElement>(null);
  const popupId = useId();

  // An entry can go while its panel is open, such as when the page changes view.
  const panelItem = view && "panel" in view
    ? items.find((item) => item.panel !== undefined && item.label === view.panel)
    : undefined;
  const menuOpen = view !== null && "menu" in view;
  const open = menuOpen || panelItem !== undefined;

  useLayoutEffect(() => {
    if (!view || !popup.current) return;
    if ("menu" in view) {
      const entries = popup.current.querySelectorAll<HTMLElement>('[role="menuitem"]');
      entries[view.menu === "first" ? 0 : entries.length - 1]?.focus();
    } else {
      const control = popup.current.querySelector<HTMLElement>(
        "input:not(:disabled), select:not(:disabled), button:not(:disabled)",
      );
      (control ?? popup.current).focus();
    }
  }, [view]);

  useEffect(() => {
    if (!open) return;
    function onMouseDown(event: MouseEvent) {
      if (!root.current?.contains(event.target as Node)) setView(null);
    }
    document.addEventListener("mousedown", onMouseDown);
    return () => document.removeEventListener("mousedown", onMouseDown);
  }, [open]);

  function close() {
    button.current?.focus();
    setView(null);
  }

  function onKeyDown(event: KeyboardEvent) {
    if (event.key === "Escape" && open) {
      event.preventDefault();
      event.stopPropagation();
      close();
    } else if (!open && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      event.preventDefault();
      setView({ menu: event.key === "ArrowDown" ? "first" : "last" });
    } else if (menuOpen && event.key === "Tab") {
      // From the button, so that Tab goes on to what follows the menu.
      close();
    } else if (menuOpen) {
      moveInMenu(event);
    }
  }

  function moveInMenu(event: KeyboardEvent) {
    const entries = [...(popup.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
    const at = entries.indexOf(document.activeElement as HTMLElement);
    const to = {
      ArrowDown: (at + 1) % entries.length,
      ArrowUp: at <= 0 ? entries.length - 1 : at - 1,
      Home: 0,
      End: entries.length - 1,
    }[event.key];
    if (to === undefined) return;
    event.preventDefault();
    entries[to]?.focus();
  }

  function select(item: MoreMenuItem) {
    if (item.onSelect) {
      // First, so that a dialog the entry opens returns focus to the button.
      close();
      item.onSelect();
    } else {
      setView({ panel: item.label });
    }
  }

  if (items.length === 0) return null;
  return (
    <div
      ref={root}
      className="relative shrink-0"
      onKeyDown={onKeyDown}
      onBlur={(event) => {
        if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) setView(null);
      }}
    >
      <Button
        ref={button}
        type="button"
        variant="secondary"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? popupId : undefined}
        onClick={() => setView(open ? null : { menu: "first" })}
        className="h-7"
      >
        {label}
        <ChevronDown className="h-3 w-3 shrink-0" aria-hidden />
      </Button>
      {open && (
        <div
          // A new element for the panel, so that it starts scrolled to the top.
          key={panelItem?.label ?? "menu"}
          ref={popup}
          id={popupId}
          role={panelItem ? "group" : "menu"}
          aria-label={panelItem?.label ?? label}
          tabIndex={-1}
          className={cn(
            "absolute right-0 top-full z-30 mt-1 min-w-48 max-h-[min(28rem,65vh)] overflow-y-auto",
            "rounded-md border border-border bg-surface py-1 text-xs shadow-lg focus:outline-none",
          )}
        >
          {panelItem ? (
            <>
              <p className="px-3 py-1.5 font-medium text-text-primary">{panelItem.label}</p>
              {panelItem.panel}
            </>
          ) : (
            items.map((item) => (
              <button
                key={item.label}
                type="button"
                role="menuitem"
                tabIndex={-1}
                title={item.title}
                onClick={() => select(item)}
                className={cn(
                  "flex w-full items-center gap-2 whitespace-nowrap px-3 py-1.5 text-left text-text-primary",
                  "hover:bg-surface-raised focus:bg-surface-raised focus:outline-none",
                )}
              >
                {item.icon && <item.icon className="h-3.5 w-3.5 shrink-0 text-text-muted" aria-hidden />}
                {item.label}
              </button>
            ))
          )}
        </div>
      )}
    </div>
  );
}
