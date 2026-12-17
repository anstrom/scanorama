import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";

/** Bind to a mounted form dialog. Nested controls can consume Escape first. */
export function useDialogDismiss(onClose: () => void) {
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

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== "Escape" || event.defaultPrevented || event.nativeEvent.isComposing) return;
    if ((event.target as Element).closest('[role="dialog"]') !== event.currentTarget) return;
    event.preventDefault();
    event.stopPropagation();
    onClose();
  }

  return { ref, tabIndex: -1, onKeyDown };
}
