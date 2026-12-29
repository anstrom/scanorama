// Helpers for keeping page state in the URL search params.
//
// History policy (used by Hosts and Services): a discrete change (dropdown,
// sort, page, opening a row) pushes a history entry so Back undoes it; text
// typed into an input is committed after a pause with `replace`, so typing
// never adds an entry per keystroke. Defaults are omitted from the URL.

import { useEffect, useState } from "react";
import { PAGE_SIZES } from "./pagination";
import { z } from "./zod";

/** How long typed text rests before it is written to the URL. */
export const URL_TEXT_DEBOUNCE_MS = 300;

/**
 * A string search param. The router parses `?q=10` to the number 10, so
 * numbers and booleans are turned back into strings; blank text is dropped.
 */
export const textParam = z
  .preprocess(
    (v) => (typeof v === "number" || typeof v === "boolean" ? String(v) : v),
    z
      .string()
      .transform((s) => (s.trim() === "" ? undefined : s))
      .optional(),
  )
  .catch(undefined);

/** A positive integer search param. */
export const positiveIntParam = z.number().int().min(1).optional().catch(undefined);

export const pageSizeParam = z.number()
  .refine((n) => (PAGE_SIZES as readonly number[]).includes(n))
  .optional()
  .catch(undefined);

/** An optional enum search param; any other value falls back to the default. */
export function enumParam<const T extends readonly [string, ...string[]]>(values: T) {
  return z.enum(values).optional().catch(undefined);
}

/** Drops keys whose value is undefined, so defaults never reach the URL. */
export function compact<T extends object>(obj: T): T {
  return Object.fromEntries(
    Object.entries(obj).filter(([, v]) => v !== undefined),
  ) as T;
}

/**
 * Text for an input that is mirrored in the URL. Typing updates the input
 * at once and calls onCommit once the text has rested. A change of the URL
 * value that is not the text this hook committed (Back, Forward, a link)
 * replaces the text, which also cancels an edit still waiting to be written.
 */
export function useUrlText(
  value: string,
  onCommit: (text: string) => void,
  delay = URL_TEXT_DEBOUNCE_MS,
) {
  const [text, setText] = useState(value);
  const [seen, setSeen] = useState(value);
  // The text last handed to onCommit, until the URL value has followed it.
  const [committed, setCommitted] = useState<string | null>(null);
  if (seen !== value) {
    setSeen(value);
    setCommitted(null);
    if (value !== committed) setText(value);
  }
  useEffect(() => {
    if (text === value) return;
    const timer = setTimeout(() => {
      setCommitted(text);
      onCommit(text);
    }, delay);
    return () => clearTimeout(timer);
  }, [text, value, delay, onCommit]);
  return [text, setText] as const;
}
