import { useEffect, useCallback, useRef, useState } from "react";
import { useNavigate, useRouterState } from "@tanstack/react-router";

/** Duration in ms to wait for a second key after `g` before cancelling. */
export const G_TIMEOUT_MS = 1000;

/** Elements that take typed text; their keys are not shortcuts. */
const EDITABLE = [
  "input",
  "textarea",
  "select",
  '[contenteditable]:not([contenteditable="false"])',
  '[role="textbox"]',
  '[role="searchbox"]',
  '[role="combobox"]',
  '[role="spinbutton"]',
].join(",");

/** Where an editor with changed text marks itself, such as InlineEditText. */
const UNSAVED_DRAFT = "[data-unsaved-draft]";

/** What can block the page: a declared modal, or a dialog opened by showModal. */
const MODAL_CANDIDATES = '[aria-modal="true"], dialog';

function isEditing(): boolean {
  return document.activeElement?.closest(EDITABLE) != null;
}

/** Opening or leaving anything from here would lose what was typed. */
function isInDraft(): boolean {
  return document.activeElement?.closest(UNSAVED_DRAFT) != null;
}

/** A dialog left mounted but hidden leaves the page usable. */
function isShown(el: Element): boolean {
  if (el.closest("[hidden], [inert]")) return false;
  return el.checkVisibility?.({ checkOpacity: true, checkVisibilityCSS: true }) ?? true;
}

/**
 * The shown dialogs that block the page. A drawer that leaves the page usable
 * declares no aria-modal and does not count.
 */
function openModals(): Element[] {
  return [...document.querySelectorAll(MODAL_CANDIDATES)].filter((el) => {
    if (el instanceof HTMLDialogElement) {
      const declared = el.open && el.getAttribute("aria-modal") === "true";
      return (declared || el.matches(":modal")) && isShown(el);
    }
    return isShown(el);
  });
}

export interface UseKeyboardShortcutsResult {
  showHelp: boolean;
  setShowHelp: (v: boolean) => void;
}

/**
 * Sets up the global keyboard shortcut listener.
 *
 * Bindings:
 *   g h  → /hosts
 *   g s  → /scans
 *   g n  → /networks
 *   g d  → / (home)
 *   g a  → /admin
 *   n    → navigate to /scans or emit new-scan-requested if already there
 *   ?    → toggle help overlay
 *
 * Shortcuts are suppressed while a modal dialog is open and while focus is in
 * an editable element. Cmd/Ctrl+K still opens search from a text field, and
 * closes the search dialog, which carries data-closes-on-search-key. Inside an
 * editor holding an unsaved draft no shortcut acts, that one included. With the
 * help overlay open only `?` and Escape act. The `g` prefix has a 1-second
 * timeout — if no second key arrives within 1s the pending `g` is cancelled.
 */
export function useKeyboardShortcuts(): UseKeyboardShortcutsResult {
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const [showHelp, setShowHelp] = useState(false);
  const pendingG = useRef(false);
  const gTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

  const cancelPendingG = useCallback(() => {
    if (gTimer.current !== null) {
      clearTimeout(gTimer.current);
      gTimer.current = null;
    }
    pendingG.current = false;
  }, []);

  const handleKeyDown = useCallback(
    (e: KeyboardEvent) => {
      // Cmd+K (macOS) or Ctrl+K (Windows/Linux) opens the command palette.
      if ((e.metaKey || e.ctrlKey) && e.key === "k" && !e.altKey) {
        e.preventDefault();
        // Picking a search result navigates, which would drop an open form.
        const overForm = openModals().some((d) => !d.hasAttribute("data-closes-on-search-key"));
        if (!overForm && !isInDraft()) {
          document.dispatchEvent(new CustomEvent("search-requested"));
        }
        return;
      }

      // Ignore other modifier-key combos (Ctrl, Alt, Meta) — let the browser handle them.
      if (e.ctrlKey || e.altKey || e.metaKey) return;

      // Suppress shortcuts when typing, and on the buttons beside a draft.
      if (isEditing() || isInDraft()) {
        cancelPendingG();
        return;
      }

      const key = e.key;

      // The help overlay is itself a dialog, so its closing keys come first.
      if (showHelp) {
        cancelPendingG();
        if (key === "?" || key === "Escape") {
          e.preventDefault();
          setShowHelp(false);
        }
        return;
      }

      // A shortcut would navigate away from a dialog or open something over it.
      if (openModals().length > 0) {
        cancelPendingG();
        return;
      }

      // ── Handle pending `g` prefix ──────────────────────────────────────────
      if (pendingG.current) {
        cancelPendingG();

        switch (key) {
          case "h":
            e.preventDefault();
            void navigate({ to: "/hosts" });
            return;
          case "s":
            e.preventDefault();
            void navigate({ to: "/scans" });
            return;
          case "n":
            e.preventDefault();
            void navigate({ to: "/networks" });
            return;
          case "d":
            e.preventDefault();
            void navigate({ to: "/" });
            return;
          case "a":
            e.preventDefault();
            void navigate({ to: "/admin" });
            return;
          default:
            // Unrecognised second key — just drop the pending `g`.
            return;
        }
      }

      // ── Top-level bindings ─────────────────────────────────────────────────
      switch (key) {
        case "g":
          e.preventDefault();
          pendingG.current = true;
          gTimer.current = setTimeout(cancelPendingG, G_TIMEOUT_MS);
          return;

        case "n":
          e.preventDefault();
          if (pathname === "/scans") {
            document.dispatchEvent(new CustomEvent("new-scan-requested"));
          } else {
            void navigate({ to: "/scans" });
          }
          return;

        case "?":
          e.preventDefault();
          setShowHelp(true);
          return;
      }
    },
    [navigate, pathname, showHelp, cancelPendingG],
  );

  useEffect(() => {
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("keydown", handleKeyDown);
      cancelPendingG();
    };
  }, [handleKeyDown, cancelPendingG]);

  return { showHelp, setShowHelp };
}
