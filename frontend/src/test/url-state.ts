import { useSyncExternalStore } from "react";
import { vi } from "vitest";

type Search = Record<string, unknown>;
type NavigateOptions = {
  to?: string;
  search?: Search | ((prev: Search) => Search);
  replace?: boolean;
};

// Pages that keep state in the URL. Navigating elsewhere leaves the state alone.
const PAGES = ["/hosts", "/services", "/scans", "/networks", "/profiles", "/discovery"];

/**
 * An in-memory stand-in for the router's search params and history, for page
 * tests that mock "@tanstack/react-router": `useSearch` follows `navigate`
 * (push or replace) and `back` / `forward` move through the entries, so a
 * test can check what a page writes to the URL and how it reads it back.
 */
export function createUrlState(initial: Search = {}) {
  let entries: Search[] = [initial];
  let index = 0;
  const listeners = new Set<() => void>();
  const emit = () => listeners.forEach((l) => l());
  const subscribe = (l: () => void) => {
    listeners.add(l);
    return () => listeners.delete(l);
  };

  const navigate = vi.fn((opts: NavigateOptions) => {
    if (opts.to && !PAGES.includes(opts.to)) {
      return Promise.resolve();
    }
    const prev = entries[index]!;
    const next = typeof opts.search === "function" ? opts.search(prev) : (opts.search ?? prev);
    if (opts.replace) {
      entries[index] = next;
    } else {
      entries = [...entries.slice(0, index + 1), next];
      index = entries.length - 1;
    }
    emit();
    return Promise.resolve();
  });

  return {
    navigate,
    /** The current search params. */
    get search() {
      return entries[index]!;
    },
    /** How many history entries exist (for push vs replace checks). */
    get length() {
      return entries.length;
    },
    useSearch: () => useSyncExternalStore(subscribe, () => entries[index]!),
    useNavigate: () => navigate,
    back() {
      if (index > 0) index -= 1;
      emit();
    },
    forward() {
      if (index < entries.length - 1) index += 1;
      emit();
    },
    /** Resets to a fresh history holding one entry. */
    reset(next: Search = {}) {
      entries = [next];
      index = 0;
      navigate.mockClear();
      emit();
    },
  };
}
