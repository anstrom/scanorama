import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";

const FOCUSABLE =
  'a[href], button, input:not([type="hidden"]), select, textarea, [tabindex]';

type KeyEvent = Pick<
  globalThis.KeyboardEvent,
  "key" | "shiftKey" | "preventDefault" | "stopPropagation"
>;

function focusableIn(dialog: HTMLElement): HTMLElement[] {
  return [...dialog.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
    (el) =>
      el.tabIndex >= 0 && !el.matches(":disabled") && (el.checkVisibility?.() ?? true),
  );
}

/** Wraps Tab and Shift+Tab at the dialog's ends; in between the browser moves focus. */
function trapTab(dialog: HTMLElement, event: KeyEvent) {
  const items = focusableIn(dialog);
  const first = items[0] ?? dialog;
  const last = items[items.length - 1] ?? dialog;
  const active = document.activeElement;
  const wraps = event.shiftKey
    ? active === first || active === dialog || !dialog.contains(active)
    : active === last || items.length === 0 || !dialog.contains(active);
  if (!wraps) return;
  event.preventDefault();
  (event.shiftKey ? last : first).focus();
}

function handleKey(
  dialog: HTMLElement,
  event: KeyEvent,
  onClose: () => void,
  trapFocus: boolean,
) {
  if (event.key === "Tab") {
    if (trapFocus) trapTab(dialog, event);
  } else if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    onClose();
  }
}

/**
 * Bind to a mounted modal dialog: moves focus into it, keeps Tab inside,
 * closes it on Escape and returns focus to what opened it. Nested controls
 * can consume a key first.
 *
 * Detail drawers pass trapFocus: false, so Tab still reaches what is beside
 * them, such as a scan drawer docked next to the host drawer.
 */
export function useDialogDismiss(
  onClose: () => void,
  { trapFocus = true }: { trapFocus?: boolean } = {},
) {
  // Capture the trigger before React commits any autoFocus input.
  const [trigger] = useState(() => document.activeElement);
  const ref = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (!dialog.contains(document.activeElement)) dialog.focus();
    return () => {
      // Wait for removal, including any replacement dialog taking focus.
      queueMicrotask(() => {
        if (!dialog.isConnected && document.activeElement === document.body &&
            trigger instanceof HTMLElement && trigger.isConnected) {
          trigger.focus();
        }
      });
    };
  }, [trigger]);

  // Focus falls to the body when the focused control is removed or disabled,
  // such as a delete button replaced by its confirmation. The topmost dialog
  // still answers the keyboard then.
  useEffect(() => {
    function onLostFocusKey(event: globalThis.KeyboardEvent) {
      if (event.target !== document.body || event.defaultPrevented || event.isComposing) return;
      const dialogs = document.querySelectorAll('[role="dialog"]');
      const dialog = ref.current;
      if (!dialog || dialogs[dialogs.length - 1] !== dialog) return;
      handleKey(dialog, event, onClose, trapFocus);
    }
    document.addEventListener("keydown", onLostFocusKey);
    return () => document.removeEventListener("keydown", onLostFocusKey);
  }, [onClose, trapFocus]);

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.defaultPrevented || event.nativeEvent.isComposing) return;
    if ((event.target as Element).closest('[role="dialog"]') !== event.currentTarget) return;
    handleKey(event.currentTarget, event, onClose, trapFocus);
  }

  return { ref, tabIndex: -1, onKeyDown };
}
