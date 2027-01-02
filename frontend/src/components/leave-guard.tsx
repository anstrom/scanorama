import { useCallback, useEffect, useId, useRef } from "react";
import { useBlocker, useRouter, type ShouldBlockFn } from "@tanstack/react-router";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { Button } from "./button";

const DEFAULT_MESSAGE = "Your changes are not saved and will be lost.";

/** An editor with unsaved input marks itself; see also use-keyboard-shortcuts. */
const findDraft = () => document.querySelector<HTMLElement>("[data-unsaved-draft]");
const hasDraft = () => findDraft() !== null;

function LeaveDialog({ onStay, onLeave }: { onStay: () => void; onLeave: () => void }) {
  const id = useId();
  const dismissProps = useDialogDismiss(onStay);
  // Nothing is left to ask when the input is saved while the question is open.
  useEffect(() => {
    const leaveWhenSaved = () => {
      if (!hasDraft()) onLeave();
    };
    leaveWhenSaved();
    const observer = new MutationObserver(leaveWhenSaved);
    observer.observe(document.body, { subtree: true, childList: true, attributeFilter: ["data-unsaved-draft"] });
    return () => observer.disconnect();
  }, [onLeave]);
  const message = findDraft()?.dataset.leaveMessage ?? DEFAULT_MESSAGE;

  return (
    <>
      <div className="fixed inset-0 bg-black/50 z-40" onClick={onStay} aria-hidden="true" />
      <div
        role="dialog"
        {...dismissProps}
        aria-labelledby={`${id}-title`}
        aria-describedby={`${id}-text`}
        className="fixed z-50 inset-0 m-auto w-[calc(100%-2rem)] max-w-sm h-fit space-y-3 bg-surface border border-border rounded-lg shadow-xl p-5 focus:outline-none"
      >
        <h2 id={`${id}-title`} className="text-sm font-semibold text-text-primary">
          Leave this page?
        </h2>
        <p id={`${id}-text`} className="text-xs text-text-secondary">
          {message}
        </p>
        <div className="flex justify-end gap-2 pt-1">
          <Button variant="secondary" onClick={onStay}>
            Stay
          </Button>
          <Button variant="danger" onClick={onLeave}>
            Leave
          </Button>
        </div>
      </div>
    </>
  );
}

/**
 * Asks before the user leaves a page that holds an element marked
 * data-unsaved-draft. data-leave-message on that element says what is lost.
 *
 * Links on such a page must navigate through the router: the browser follows a
 * plain "#/..." link by itself, and the router then reloads the page to undo it.
 */
export function LeaveGuard() {
  const { history } = useRouter();
  const asking = useRef(false);
  const release = useRef<() => void>(undefined);
  // Another Back while the question is open can end on an entry of this same
  // page. It must be held too: Stay undoes only the latest step held.
  const shouldBlockFn = useCallback<ShouldBlockFn>(({ current, next, action }) => {
    // Back and then Forward: the browser is on this page's own entry again, so
    // drop the question. Holding this step too would make the router reload.
    const moved = action !== "PUSH" && action !== "REPLACE";
    if (asking.current && moved && window.history.state?.__TSR_key === history.location.state.__TSR_key) {
      release.current?.();
      return false;
    }
    const blocks = hasDraft() && (asking.current || current.pathname !== next.pathname);
    if (blocks) asking.current = true;
    return blocks;
  }, [history]);
  const { status, proceed, reset } = useBlocker({
    shouldBlockFn,
    enableBeforeUnload: hasDraft,
    withResolver: true,
  });
  useEffect(() => {
    release.current = proceed;
    if (status === "idle") asking.current = false;
  }, [status, proceed]);
  return status === "blocked" ? <LeaveDialog onStay={reset} onLeave={proceed} /> : null;
}
