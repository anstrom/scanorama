import { useState, useCallback, useEffect, useId, useRef } from "react";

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

/**
 * A row's identity across refetches: its id, or the item itself when it is a
 * plain value. An object without an id has none, so it is followed by position.
 */
function rowKey(item: unknown): unknown {
  if (typeof item !== "object" || item === null) return item;
  return "id" in item ? item.id : undefined;
}

/**
 * The identity of each row. A row that shares its identity with another has
 * none, so that it is followed by position and the arrow keys still move.
 */
function rowKeys(items: unknown[]): unknown[] {
  const keys = items.map(rowKey);
  const count = new Map<unknown, number>();
  for (const key of keys) count.set(key, (count.get(key) ?? 0) + 1);
  return keys.map((key) => (count.get(key) === 1 ? key : undefined));
}

/** A row's DOM id: rows that differ in key, key type or position get different ones. */
function domId(prefix: string, key: unknown, index: number): string {
  if (key === undefined) return `${prefix}at-${index}`;
  // An id may not hold whitespace; "_" marks each replaced character.
  const text = String(key).replace(/[\s_]/g, (char) => `_${char.charCodeAt(0)}_`);
  return `${prefix}row-${typeof key}-${text}`;
}

/** The highlighted row: the item, and where it was last seen. */
interface Highlight {
  key: unknown;
  index: number;
}

/**
 * Where the highlight is in these rows: on its item, else on the row now in its
 * place (the last one if the list got shorter). -1 without highlight or rows.
 */
function locate(highlight: Highlight | null, keys: unknown[]): number {
  if (highlight === null || keys.length === 0) return -1;
  if (highlight.key !== undefined) {
    const found = keys.findIndex((key) => Object.is(key, highlight.key));
    if (found >= 0) return found;
  }
  return Math.min(highlight.index, keys.length - 1);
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
    /** Where a closing dialog returns focus when its row is gone. */
    "data-table-nav": true;
    tabIndex: 0;
    onKeyDown: (e: React.KeyboardEvent) => void;
    onFocus: (e: React.FocusEvent) => void;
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
  const [highlight, setHighlight] = useState<Highlight | null>(null);
  const keys = rowKeys(items);
  const focusedIndex = locate(highlight, keys);
  // Follow the item as the rows change, or take on the one now highlighted.
  if (highlight !== null && focusedIndex >= 0) {
    const key = keys[focusedIndex];
    // Object.is: a NaN id differs from itself under !==, which would never settle.
    if (!Object.is(key, highlight.key) || focusedIndex !== highlight.index) {
      setHighlight({ key, index: focusedIndex });
    }
  }
  // The row highlighted when focus last left the table, until it is restored.
  const leftRow = useRef<unknown>(undefined);

  const idPrefix = useId();
  // By item, so that the id a screen reader was given stays with its row.
  const rowId = (index: number) => domId(idPrefix, keys[index], index);
  const activeId = focusedIndex >= 0 ? rowId(focusedIndex) : undefined;

  // The highlight can move past what is on screen, by a key or a new row above.
  useEffect(() => {
    if (activeId === undefined) return;
    document.getElementById(activeId)?.scrollIntoView?.({ block: "nearest" });
  }, [activeId, focusedIndex]);

  // A page that moves or clears the highlight also drops the row to restore.
  const setFocusedIndex = useCallback((index: number) => {
    leftRow.current = undefined;
    // The item is taken on at the next render, so this stays the same function.
    setHighlight(index < 0 ? null : { key: undefined, index });
  }, []);

  /** Moves the highlight by one row, starting at the first. */
  const move = useCallback(
    (step: 1 | -1) => {
      setHighlight((previous) => {
        if (items.length === 0) return null;
        const from = locate(previous, keys);
        const index = from < 0 ? 0 : Math.min(Math.max(from + step, 0), items.length - 1);
        return { key: keys[index], index };
      });
    },
    [items, keys],
  );

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      // A control in a row keeps its keys; Enter on it must not also open the row.
      if (isFromControl(e)) return;

      switch (e.key) {
        case "ArrowDown":
          e.preventDefault();
          move(1);
          break;
        case "ArrowUp":
          e.preventDefault();
          move(-1);
          break;
        case "Enter":
          if (focusedIndex >= 0) {
            e.preventDefault();
            onActivate(items[focusedIndex], focusedIndex);
          }
          break;
        case " ":
          if (focusedIndex >= 0 && onSelect) {
            e.preventDefault();
            onSelect(items[focusedIndex], focusedIndex);
          }
          break;
        case "Escape":
          e.preventDefault();
          setHighlight(null);
          onEscape?.();
          break;
      }
    },
    [focusedIndex, items, move, onActivate, onSelect, onEscape],
  );

  // Clear focus when the container loses focus entirely (not just to a child)
  const handleBlur = useCallback(
    (e: React.FocusEvent) => {
      if (!e.currentTarget.contains(e.relatedTarget as Node)) {
        leftRow.current = focusedIndex >= 0 ? keys[focusedIndex] : undefined;
        setHighlight(null);
      }
    },
    [focusedIndex, keys],
  );

  // A closed drawer returns focus to the table: highlight the row it came from.
  // Focus coming back from a control inside the table changes nothing.
  const handleFocus = useCallback(
    (e: React.FocusEvent) => {
      const fromInside = e.currentTarget.contains(e.relatedTarget as Node);
      if (e.target !== e.currentTarget || fromInside || leftRow.current === undefined) return;
      const key = leftRow.current;
      const index = keys.findIndex((other) => Object.is(other, key));
      leftRow.current = undefined;
      if (index >= 0) setHighlight({ key, index });
    },
    [keys],
  );

  return {
    focusedIndex,
    setFocusedIndex,
    containerProps: {
      role: "group",
      "aria-activedescendant": activeId,
      "data-table-nav": true,
      tabIndex: 0,
      onKeyDown: handleKeyDown,
      onFocus: handleFocus,
      onBlur: handleBlur,
    },
    isFocused: (index: number) => index === focusedIndex,
    rowProps: (index: number) => ({
      id: rowId(index),
      "aria-current": index === focusedIndex || undefined,
    }),
  };
}
