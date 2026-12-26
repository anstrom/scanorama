import { useState, useCallback, useEffect, useId } from "react";

/** What inside a table handles its own keys. */
const CONTROLS = [
  "a[href]",
  "button",
  "input",
  "select",
  "textarea",
  "summary",
  '[contenteditable]:not([contenteditable="false"])',
  '[role="button"]',
  '[role="menu"]',
  '[role="dialog"]',
].join(",");

/** Returns true when the key was pressed on a control inside the container. */
function isFromControl(e: React.KeyboardEvent): boolean {
  const control = (e.target as Element).closest(CONTROLS);
  return (
    control !== null && control !== e.currentTarget && e.currentTarget.contains(control)
  );
}

export interface UseTableKeyNavOptions<T> {
  /** The current page of items shown in the table. */
  items: T[];
  /** Called when Enter is pressed on a focused row (open detail panel). */
  onActivate: (item: T, index: number) => void;
  /** Called when Space is pressed on a focused row (optional — e.g. toggle checkbox). */
  onSelect?: (item: T, index: number) => void;
  /** Called when Escape is pressed (e.g. close detail panel). */
  onEscape?: () => void;
}

export interface UseTableKeyNavResult {
  /** Index of the currently keyboard-focused row (-1 = none). */
  focusedIndex: number;
  setFocusedIndex: (index: number) => void;
  /** Spread onto the keyboard-navigable container, which also needs a name. */
  containerProps: {
    /** A group may name its active descendant; a region may not. */
    role: "group";
    "aria-activedescendant": string | undefined;
    tabIndex: 0;
    onKeyDown: (e: React.KeyboardEvent) => void;
    onBlur: (e: React.FocusEvent) => void;
  };
  /** Returns true if the given row index is currently focused. */
  isFocused: (index: number) => boolean;
  /** Spread onto each row, so the highlighted one can be found and announced. */
  rowProps: (index: number) => { id: string; "aria-current": true | undefined };
}

export function useTableKeyNav<T>({
  items,
  onActivate,
  onSelect,
  onEscape,
}: UseTableKeyNavOptions<T>): UseTableKeyNavResult {
  const [focusedIndex, setFocusedIndex] = useState(-1);
  const idPrefix = useId();
  const rowId = (index: number) => `${idPrefix}row-${index}`;
  const activeId =
    focusedIndex >= 0 && focusedIndex < items.length ? rowId(focusedIndex) : undefined;

  // The highlight can move past what is on screen.
  useEffect(() => {
    if (activeId === undefined) return;
    document.getElementById(activeId)?.scrollIntoView?.({ block: "nearest" });
  }, [activeId]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      // A control in a row keeps its keys; Enter on it must not also open the row.
      if (isFromControl(e)) return;

      switch (e.key) {
        case "ArrowDown":
          e.preventDefault();
          setFocusedIndex((prev) =>
            items.length === 0 ? -1 : Math.min(prev + 1, items.length - 1),
          );
          break;
        case "ArrowUp":
          e.preventDefault();
          setFocusedIndex((prev) =>
            items.length === 0 ? -1 : Math.max(prev - 1, 0),
          );
          break;
        case "Enter":
          if (focusedIndex >= 0 && focusedIndex < items.length) {
            e.preventDefault();
            onActivate(items[focusedIndex], focusedIndex);
          }
          break;
        case " ":
          if (focusedIndex >= 0 && focusedIndex < items.length && onSelect) {
            e.preventDefault();
            onSelect(items[focusedIndex], focusedIndex);
          }
          break;
        case "Escape":
          e.preventDefault();
          setFocusedIndex(-1);
          onEscape?.();
          break;
      }
    },
    [focusedIndex, items, onActivate, onSelect, onEscape],
  );

  // Clear focus when the container loses focus entirely (not just to a child)
  const handleBlur = useCallback((e: React.FocusEvent) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node)) {
      setFocusedIndex(-1);
    }
  }, []);

  return {
    focusedIndex,
    setFocusedIndex,
    containerProps: {
      role: "group",
      "aria-activedescendant": activeId,
      tabIndex: 0,
      onKeyDown: handleKeyDown,
      onBlur: handleBlur,
    },
    isFocused: (index: number) => index === focusedIndex,
    rowProps: (index: number) => ({
      id: rowId(index),
      "aria-current": index === focusedIndex || undefined,
    }),
  };
}
