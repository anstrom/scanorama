import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderHook, act } from "@testing-library/react";
import { useKeyboardShortcuts, G_TIMEOUT_MS } from "./use-keyboard-shortcuts";

// ── Mock TanStack Router ───────────────────────────────────────────────────────

const mockNavigate = vi.fn();
let mockPathname = "/";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mockNavigate,
  useRouterState: ({ select }: { select: (s: { location: { pathname: string } }) => string }) =>
    select({ location: { pathname: mockPathname } }),
}));

// ── Helpers ────────────────────────────────────────────────────────────────────

function fireKey(key: string, options: Partial<KeyboardEventInit> = {}) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, ...options });
  document.dispatchEvent(event);
}

// ── Tests ──────────────────────────────────────────────────────────────────────

describe("useKeyboardShortcuts", () => {
  beforeEach(() => {
    mockNavigate.mockClear();
    mockPathname = "/";
    // Ensure no element is focused inside an input
    (document.activeElement as HTMLElement | null)?.blur?.();
  });

  afterEach(() => {
    vi.clearAllMocks();
  });

  it("navigates to /hosts on g h", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("h");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/hosts" });
  });

  it("navigates to /scans on g s", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("s");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/scans" });
  });

  it("navigates to /networks on g n", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("n");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/networks" });
  });

  it("navigates to / on g d", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("d");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/" });
  });

  it("navigates to /admin on g a", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("a");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/admin" });
  });

  it("does not navigate when g is pressed without a follow-up key", () => {
    vi.useFakeTimers();
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
    });

    act(() => {
      vi.advanceTimersByTime(G_TIMEOUT_MS + 100);
    });

    expect(mockNavigate).not.toHaveBeenCalled();
    vi.useRealTimers();
  });

  it("cancels pending g on timeout so subsequent g h works fresh", () => {
    vi.useFakeTimers();
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
    });
    // Let the timeout expire
    act(() => {
      vi.advanceTimersByTime(G_TIMEOUT_MS + 100);
    });
    // Now press g h — should navigate
    act(() => {
      fireKey("g");
      fireKey("h");
    });

    expect(mockNavigate).toHaveBeenCalledTimes(1);
    expect(mockNavigate).toHaveBeenCalledWith({ to: "/hosts" });
    vi.useRealTimers();
  });

  it("ignores unrecognised second key after g and does not navigate", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("z"); // not a valid binding
    });

    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("toggles showHelp on ?", () => {
    const { result } = renderHook(() => useKeyboardShortcuts());

    expect(result.current.showHelp).toBe(false);

    act(() => {
      fireKey("?");
    });

    expect(result.current.showHelp).toBe(true);

    act(() => {
      fireKey("?");
    });

    expect(result.current.showHelp).toBe(false);
  });

  it("closes help overlay on Escape when it is open", () => {
    const { result } = renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("?");
    });
    expect(result.current.showHelp).toBe(true);

    act(() => {
      fireKey("Escape");
    });
    expect(result.current.showHelp).toBe(false);
  });

  it("does not fire shortcuts when focus is inside an input", () => {
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();

    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("g");
      fireKey("h");
    });

    expect(mockNavigate).not.toHaveBeenCalled();

    document.body.removeChild(input);
  });

  it("does not fire shortcuts when focus is inside a textarea", () => {
    const textarea = document.createElement("textarea");
    document.body.appendChild(textarea);

    const { result } = renderHook(() => useKeyboardShortcuts());

    // Initially showHelp should be false
    expect(result.current.showHelp).toBe(false);

    // Focus textarea and press ?
    textarea.focus();
    act(() => {
      fireKey("?");
    });

    // showHelp should remain false since focus was in textarea
    expect(result.current.showHelp).toBe(false);

    // Unfocus textarea and press ? again
    textarea.blur();
    act(() => {
      fireKey("?");
    });

    // Now showHelp should toggle to true, proving suppression was the reason it stayed false
    expect(result.current.showHelp).toBe(true);

    document.body.removeChild(textarea);
  });

  it("navigates to /scans on n when not on /scans", () => {
    mockPathname = "/hosts";
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("n");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/scans" });
  });

  it("dispatches new-scan-requested event on n when already on /scans", () => {
    mockPathname = "/scans";
    const listener = vi.fn();
    document.addEventListener("new-scan-requested", listener);

    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("n");
    });

    expect(listener).toHaveBeenCalledTimes(1);
    expect(mockNavigate).not.toHaveBeenCalled();

    document.removeEventListener("new-scan-requested", listener);
  });

  it("ignores modifier-key combos (other than Cmd/Ctrl+K)", () => {
    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("h", { ctrlKey: true });
    });

    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("dispatches search-requested on Cmd+K (metaKey)", () => {
    const listener = vi.fn();
    document.addEventListener("search-requested", listener);

    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("k", { metaKey: true });
    });

    expect(listener).toHaveBeenCalledTimes(1);
    expect(mockNavigate).not.toHaveBeenCalled();

    document.removeEventListener("search-requested", listener);
  });

  it("dispatches search-requested on Ctrl+K", () => {
    const listener = vi.fn();
    document.addEventListener("search-requested", listener);

    renderHook(() => useKeyboardShortcuts());

    act(() => {
      fireKey("k", { ctrlKey: true });
    });

    expect(listener).toHaveBeenCalledTimes(1);

    document.removeEventListener("search-requested", listener);
  });
});

// ── Dialogs and editable elements ──────────────────────────────────────────────

describe("useKeyboardShortcuts with a dialog open or text being entered", () => {
  const search = vi.fn();
  const newScan = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
    mockPathname = "/scans";
    document.addEventListener("search-requested", search);
    document.addEventListener("new-scan-requested", newScan);
  });

  afterEach(() => {
    document.removeEventListener("search-requested", search);
    document.removeEventListener("new-scan-requested", newScan);
    document.body.innerHTML = "";
  });

  /** Adds the markup to the page and focuses its `data-focus` element. */
  function show(markup: string) {
    document.body.innerHTML = markup;
    document.querySelector<HTMLElement>("[data-focus]")?.focus();
  }

  function pressEveryShortcut() {
    act(() => {
      for (const key of ["g", "h", "g", "n", "n", "?"]) fireKey(key);
      fireKey("k", { ctrlKey: true });
      fireKey("k", { metaKey: true });
    });
  }

  const MODAL = '<div role="dialog" aria-modal="true"></div>';

  it.each([
    ["a modal dialog", '<div role="dialog" aria-modal="true"><button data-focus>Save</button></div>'],
    ["a focused modal container", '<div role="dialog" aria-modal="true" tabindex="-1" data-focus></div>'],
    ["a modal dialog while focus is on the page", MODAL],
    ["a modal alert dialog", '<div role="alertdialog" aria-modal="true"></div>'],
    ["an open native dialog declared modal", '<dialog open aria-modal="true"></dialog>'],
    ["an editable element", '<div contenteditable="true" tabindex="0" data-focus></div>'],
    ["a bare contenteditable", '<div contenteditable tabindex="0" data-focus></div>'],
    ["a textbox role", '<div role="textbox" tabindex="0" data-focus></div>'],
    ["a searchbox role", '<div role="searchbox" tabindex="0" data-focus></div>'],
    ["a combobox role", '<div role="combobox" tabindex="0" data-focus></div>'],
    ["a spinbutton role", '<div role="spinbutton" tabindex="0" data-focus></div>'],
  ])("does nothing with %s", (_name, markup) => {
    const { result } = renderHook(() => useKeyboardShortcuts());
    show(markup);

    pressEveryShortcut();

    expect(mockNavigate).not.toHaveBeenCalled();
    expect(newScan).not.toHaveBeenCalled();
    expect(result.current.showHelp).toBe(false);
    // Cmd+K from a text field still opens search; over a modal it does not.
    if (markup.includes("dialog")) expect(search).not.toHaveBeenCalled();
  });

  it.each([
    ["a non-modal drawer", '<div role="dialog"><button data-focus>Close</button></div>'],
    ["a non-modal drawer while focus is on the page", '<div role="dialog"></div>'],
    ["a native dialog shown without showModal", "<dialog open></dialog>"],
    ["a closed native dialog", "<dialog></dialog>"],
    ["a closed native dialog declared modal", '<dialog aria-modal="true"></dialog>'],
    ["a hidden modal dialog", '<div role="dialog" aria-modal="true" hidden></div>'],
    ["a modal dialog in a hidden parent", `<div hidden>${MODAL}</div>`],
    ["a modal dialog in an inert parent", `<div inert>${MODAL}</div>`],
  ])("works with %s on the page", (_name, markup) => {
    const { result } = renderHook(() => useKeyboardShortcuts());
    show(markup);

    act(() => {
      fireKey("g");
      fireKey("h");
      fireKey("n");
      fireKey("k", { metaKey: true });
      fireKey("?");
    });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/hosts" });
    expect(newScan).toHaveBeenCalledTimes(1);
    expect(search).toHaveBeenCalledTimes(1);
    expect(result.current.showHelp).toBe(true);
  });

  it("works with a modal dialog the browser does not show", () => {
    renderHook(() => useKeyboardShortcuts());
    show(MODAL);
    // jsdom lacks checkVisibility, which a browser answers from the styles.
    document.querySelector<HTMLElement>('[role="dialog"]')!.checkVisibility = () => false;

    act(() => { fireKey("g"); fireKey("h"); });

    expect(mockNavigate).toHaveBeenCalledWith({ to: "/hosts" });
  });

  it("does nothing with a native dialog opened by showModal", () => {
    renderHook(() => useKeyboardShortcuts());
    show("<dialog open></dialog>");
    // jsdom has neither showModal nor the :modal state it sets.
    const dialog = document.querySelector("dialog")!;
    dialog.matches = ((selector: string) =>
      selector === ":modal" || Element.prototype.matches.call(dialog, selector)) as typeof dialog.matches;

    pressEveryShortcut();

    expect(mockNavigate).not.toHaveBeenCalled();
    expect(search).not.toHaveBeenCalled();
  });

  it("drops a pending g when a dialog opens before the second key", () => {
    renderHook(() => useKeyboardShortcuts());
    act(() => { fireKey("g"); });
    show(MODAL);
    act(() => { fireKey("h"); });
    document.body.innerHTML = "";

    act(() => { fireKey("h"); });

    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("lets Cmd+K close the search dialog it opened", () => {
    renderHook(() => useKeyboardShortcuts());
    show('<div role="dialog" aria-modal="true" data-closes-on-search-key></div>');

    act(() => { fireKey("k", { metaKey: true }); });

    expect(search).toHaveBeenCalledTimes(1);
  });

  it.each(["?", "Escape"])("closes the help overlay on %s", (key) => {
    const { result } = renderHook(() => useKeyboardShortcuts());
    act(() => { fireKey("?"); });
    // The overlay is a modal dialog, so it is on the page while its keys are pressed.
    show(MODAL);

    act(() => { fireKey(key); });

    expect(result.current.showHelp).toBe(false);
  });

  it("does not navigate while the help overlay is open", () => {
    const { result } = renderHook(() => useKeyboardShortcuts());
    act(() => { fireKey("?"); });

    act(() => {
      fireKey("g");
      fireKey("h");
      fireKey("n");
    });

    expect(mockNavigate).not.toHaveBeenCalled();
    expect(newScan).not.toHaveBeenCalled();
    expect(result.current.showHelp).toBe(true);
  });
});
