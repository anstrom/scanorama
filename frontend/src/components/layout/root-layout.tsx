import { useCallback, useEffect, useRef, useState } from "react";
import { Outlet, useRouterState, useNavigate } from "@tanstack/react-router";
import { X } from "lucide-react";
import { Sidebar } from "./sidebar";
import { Topbar } from "./topbar";
import { ToastProvider, useToast } from "../toast-provider";
import { KeyboardShortcutHelp } from "../keyboard-shortcut-help";
import { CommandPalette } from "../command-palette";
import { OnboardingWizard } from "../onboarding-wizard";
import { SignInModal } from "../sign-in-modal";
import { useKeyboardShortcuts } from "../../hooks/use-keyboard-shortcuts";
import { useWs } from "../../lib/use-ws";
import { useSessionCache } from "../../api/query-client";
import { SESSION_CHECK_RETRY_MS, checkSession } from "../../api/session";
import { Button } from "../button";
import { useAuth } from "../../lib/auth";
import { ADMIN_SECTIONS } from "../../lib/admin-sections";
import { MAIN_SCROLL_ID } from "../../lib/scroll";
import type { WsMessage } from "../../lib/ws";

const routeTitles: Record<string, string> = {
  "/": "Home",
  "/scans": "Scans",
  "/scans/diff": "Scan Comparison",
  "/groups": "Groups",
  "/exclusions": "Exclusions",
  "/hosts": "Hosts",
  "/services": "Services",
  "/services/web": "Web servers",
  "/services/ssh": "SSH",
  "/services/certificates": "Certificates",
  "/discovery": "Discovery",
  "/networks": "Networks",
  "/profiles": "Profiles",
  "/ports": "Port Database",
  "/products": "Products",
  "/settings": "Settings",
  ...Object.fromEntries(ADMIN_SECTIONS.map((s) => [s.path, `Admin / ${s.label}`])),
};

// ── WS payload for discovery_update messages ───────────────────────────────────

interface DiscoveryUpdateData {
  job_id: string;
  status: string;
  hosts_found?: number;
  new_hosts?: number;
  gone_hosts?: number;
  changed_hosts?: number;
  message?: string;
}

// ── Discovery completion notifications ────────────────────────────────────────
// Must live inside <ToastProvider> to access useToast().

function DiscoveryNotifications() {
  const { manager } = useWs();
  const { toast } = useToast();
  const navigate = useNavigate();

  useEffect(() => {
    if (!manager) return;

    return manager.on("discovery_update", (msg: WsMessage) => {
      const data = msg.data as DiscoveryUpdateData;
      if (data.status !== "completed") return;

      const parts: string[] = [];
      if (data.new_hosts) parts.push(`${data.new_hosts} new`);
      if (data.gone_hosts) parts.push(`${data.gone_hosts} gone`);
      if (data.changed_hosts) parts.push(`${data.changed_hosts} changed`);
      const summary = parts.length > 0 ? parts.join(", ") : "no changes";
      const message = `Discovery completed: ${summary}. Click to view.`;

      const jobId = data.job_id;
      toast.success(message, () => {
        void navigate({ to: "/discovery", search: { job: jobId } });
      });
    });
  }, [manager, toast, navigate]);

  return null;
}

// ── Global keyboard shortcuts + command palette ────────────────────────────────
// Must live inside <ToastProvider> (same as DiscoveryNotifications).

function GlobalShortcuts() {
  const { showHelp, setShowHelp } = useKeyboardShortcuts();
  const [showPalette, setShowPalette] = useState(false);

  useEffect(() => {
    function onSearchRequested() {
      setShowPalette((prev) => !prev);
    }
    document.addEventListener("search-requested", onSearchRequested);
    return () => document.removeEventListener("search-requested", onSearchRequested);
  }, []);

  return (
    <>
      {showHelp && <KeyboardShortcutHelp onClose={() => setShowHelp(false)} />}
      {showPalette && <CommandPalette onClose={() => setShowPalette(false)} />}
    </>
  );
}

// ── Session check failure ──────────────────────────────────────────────────────
// Shown in place of the page when /auth/session could not be answered (timeout,
// network error, server error). The page's protected queries stay held back
// rather than all failing with 401. The check repeats on its own until it gets
// an answer, so the page comes back after an outage; Retry runs it at once, or
// waits for the one that is already running.

function SessionCheckFailed() {
  const [retrying, setRetrying] = useState(false);
  const running = useRef<Promise<void>>(undefined);

  const check = useCallback(() => {
    running.current ??= checkSession().finally(() => {
      running.current = undefined;
    });
    return running.current;
  }, []);

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    function schedule() {
      timer = setTimeout(() => {
        void check().finally(() => {
          if (!stopped) schedule();
        });
      }, SESSION_CHECK_RETRY_MS);
    }
    schedule();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [check]);

  async function retry() {
    setRetrying(true);
    try {
      await check();
    } finally {
      setRetrying(false);
    }
  }

  return (
    <div
      role="alert"
      className="mx-auto mt-16 max-w-md space-y-3 text-center text-sm"
    >
      <p className="font-medium text-text-primary">
        Unable to reach the server to verify your session
      </p>
      <p className="text-xs text-text-secondary">
        Check that the server and its database are running and your connection
        is up. This page tries again every few seconds.
      </p>
      <Button onClick={() => void retry()} loading={retrying}>
        Retry
      </Button>
    </div>
  );
}

/** Shown in place of the page while the rate limit refuses the session check. */
function SessionCheckWaiting() {
  return (
    <div
      role="status"
      className="mx-auto mt-16 max-w-md space-y-3 text-center text-sm"
    >
      <p className="font-medium text-text-primary">Waiting for the server</p>
      <p className="text-xs text-text-secondary">
        It has received too many requests in a short time. This page opens on
        its own as soon as the server accepts requests again, usually within a
        minute.
      </p>
    </div>
  );
}

// ── Root layout ────────────────────────────────────────────────────────────────

export function RootLayout() {
  useSessionCache();
  // Pages and the onboarding wizard run authenticated queries as soon as they
  // mount. Hold them back on first load until the session check has answered
  // and no sign-in is pending, so a signed-out load does not fire a wave of
  // requests that are all going to be 401. Once released they stay mounted: a
  // 401 later (an expired session) opens the prompt over the page instead of
  // discarding what is on it. The sign-in prompt is always mounted. If the
  // session check itself fails, the page stays held back and a retry message
  // takes its place.
  const { authRequired, sessionKnown, sessionCheckFailed, sessionCheckWaiting } = useAuth();
  const [released, setReleased] = useState(false);
  const ready = Boolean(sessionKnown) && !authRequired;
  if (ready && !released) setReleased(true);
  const showPage = ready || released;
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const drawer = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (authRequired && drawer.current?.open) drawer.current.close();
  }, [authRequired]);

  useEffect(() => {
    const dialog = drawer.current;
    const close = () => dialog?.close();
    const desktop = window.matchMedia?.("(min-width: 768px)");
    desktop?.addEventListener("change", close);
    return () => {
      desktop?.removeEventListener("change", close);
      if (dialog?.open) close();
    };
  }, [pathname]);
  const title = routeTitles[pathname] ?? "Scanorama";

  return (
    <ToastProvider>
      <DiscoveryNotifications />
      <GlobalShortcuts />
      {showPage && <OnboardingWizard />}
      <SignInModal />
      <div className="flex h-dvh overflow-hidden">
        <div className="hidden md:block shrink-0">
          <Sidebar />
        </div>
        <dialog
          ref={drawer}
          aria-label="Navigation"
          className="m-0 h-dvh max-h-none bg-surface backdrop:bg-black/50"
          onKeyDown={(event) => {
            // Document shortcuts would open overlays behind the modal dialog.
            event.stopPropagation();
            if (event.key === "Escape") {
              event.preventDefault();
              event.currentTarget.close();
            }
          }}
          onClick={(event) => {
            if (event.target === event.currentTarget ||
                (event.target instanceof Element && event.target.closest("a"))) {
              drawer.current?.close();
            }
          }}
        >
          <button
            type="button"
            aria-label="Close navigation"
            className="absolute right-2 top-2 p-2 text-text-secondary hover:text-text-primary"
            onClick={() => drawer.current?.close()}
          >
            <X className="size-5" />
          </button>
          <Sidebar collapsible={false} />
        </dialog>
        <div className="flex flex-col flex-1 min-w-0">
          <Topbar title={title} onOpenMenu={() => drawer.current?.showModal()} />
          {/* `relative` keeps sr-only text, which is absolutely positioned, in
              this scroll area; laid out against the page it extends the page. */}
          <main
            data-scroll-restoration-id={MAIN_SCROLL_ID}
            className="relative flex-1 overflow-y-auto p-4 focus:outline-none"
          >
            {showPage ? (
              <Outlet />
            ) : sessionCheckFailed ? (
              <SessionCheckFailed />
            ) : sessionCheckWaiting ? (
              <SessionCheckWaiting />
            ) : null}
          </main>
        </div>
      </div>
    </ToastProvider>
  );
}
