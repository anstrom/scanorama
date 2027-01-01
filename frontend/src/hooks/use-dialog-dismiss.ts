import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from "react";

const FOCUSABLE =
  'a[href], button, input:not([type="hidden"]), select, textarea, [tabindex]';

/** A keyboard-navigable table; see useTableKeyNav. */
const TABLE = "[data-table-nav]";

/** Focuses the first of these that is still on the page and takes the focus. */
function focusFirst(targets: (Element | null)[]) {
  for (const target of targets) {
    if (!(target instanceof HTMLElement) || !target.isConnected || target === document.body) continue;
    target.focus();
    if (document.activeElement === target) return;
  }
}

/** The dialogs an element is inside, nearest first. */
function dialogsAround(element: Element | null | undefined): HTMLElement[] {
  const dialog = element?.closest<HTMLElement>('[role="dialog"]');
  return dialog ? [dialog, ...dialogsAround(dialog.parentElement)] : [];
}

/** The page's main landmark, made able to take focus. It is not a Tab stop. */
function pageLandmark(): HTMLElement | null {
  const main = document.querySelector("main");
  if (main && !main.hasAttribute("tabindex")) main.tabIndex = -1;
  return main;
}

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
 * Where the opener is gone or takes no focus, such as a row the dialog filtered
 * out, focus goes to the table it was in, else to the one returnFocusTo selected
 * when the dialog appeared (for a dialog opened from another page: no table was
 * recorded, or the one recorded went with that page), else to the nearest dialog
 * around it that is still open, else to the page. The returnFocusTo target is not
 * looked up again: if it has gone too, such as when it left with the dialog's
 * page, no other table is guessed at.
 *
 * The host and scan drawers pass trapFocus: false, so Tab still reaches what
 * is beside them, such as a scan drawer docked next to the host drawer. A
 * dialog that keeps focus declares itself modal, which turns the global
 * shortcuts off.
 */
export function useDialogDismiss(
  onClose: () => void,
  {
    trapFocus = true,
    returnFocusTo,
    itemDeleted,
  }: {
    trapFocus?: boolean;
    returnFocusTo?: string;
    /**
     * Set to true before closing because the dialog's item was deleted. The
     * opener may be in that item's row, which stays until the list has
     * refetched, so focus goes to its table instead.
     */
    itemDeleted?: RefObject<boolean>;
  } = {},
) {
  // Capture the trigger before React commits any autoFocus input.
  const [trigger] = useState(() => document.activeElement);
  const [table] = useState(() => trigger?.closest(TABLE) ?? null);
  const [outerDialogs] = useState(() => dialogsAround(trigger));
  const ref = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (!dialog.contains(document.activeElement)) dialog.focus();
    // Looked up while the dialog's own page is the one in the document. At
    // close, the selector could match a table of the page that replaced it.
    const named = returnFocusTo ? document.querySelector(returnFocusTo) : null;
    return () => {
      // Wait for removal, including any replacement dialog taking focus.
      queueMicrotask(() => {
        if (dialog.isConnected || document.activeElement !== document.body) return;
        // A flag, not a node: it is set after this effect ran, so read it here.
        // eslint-disable-next-line react-hooks/exhaustive-deps
        const opener = itemDeleted?.current ? null : trigger;
        // Each dialog, or its first control if it takes no focus itself.
        const around = outerDialogs.flatMap((outer) => [outer, focusableIn(outer)[0] ?? null]);
        focusFirst([opener, table?.isConnected ? table : named, ...around, pageLandmark()]);
      });
    };
  }, [trigger, table, outerDialogs, returnFocusTo, itemDeleted]);

  // A drawer that starts to cover what is beside it takes the focus back,
  // unless another dialog is open above it.
  useEffect(() => {
    const dialog = ref.current;
    const dialogs = document.querySelectorAll('[role="dialog"]');
    if (!trapFocus || !dialog || dialogs[dialogs.length - 1] !== dialog) return;
    if (!dialog.contains(document.activeElement)) dialog.focus();
  }, [trapFocus]);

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

  return { ref, tabIndex: -1, onKeyDown, "aria-modal": trapFocus || undefined };
}
