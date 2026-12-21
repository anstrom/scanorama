import { useEffect, useState } from "react";
import { Outlet, useRouterState, useNavigate } from "@tanstack/react-router";
import { Sidebar } from "./sidebar";
import { Topbar } from "./topbar";
import { ToastProvider, useToast } from "../toast-provider";
import { KeyboardShortcutHelp } from "../keyboard-shortcut-help";
import { CommandPalette } from "../command-palette";
import { OnboardingWizard } from "../onboarding-wizard";
import { SignInModal } from "../sign-in-modal";
import { useKeyboardShortcuts } from "../../hooks/use-keyboard-shortcuts";
import { useWs } from "../../lib/use-ws";
import { useAuth } from "../../lib/auth";
import { MAIN_SCROLL_ID } from "../../lib/scroll";
import type { WsMessage } from "../../lib/ws";

const routeTitles: Record<string, string> = {
  "/": "Dashboard",
  "/scans": "Scans",
  "/scans/diff": "Scan Comparison",
  "/groups": "Groups",
  "/exclusions": "Exclusions",
  "/hosts": "Hosts",
  "/services": "Services",
  "/discovery": "Discovery",
  "/networks": "Networks",
  "/profiles": "Profiles",
  "/ports": "Port Database",
  "/admin": "Admin",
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

// ── Root layout ────────────────────────────────────────────────────────────────

export function RootLayout() {
  // Pages and the onboarding wizard run authenticated queries as soon as they
  // mount. Hold them back on first load until the session check has answered
  // and no sign-in is pending, so a signed-out load does not fire a wave of
  // requests that are all going to be 401. Once released they stay mounted: a
  // 401 later (an expired session) opens the prompt over the page instead of
  // discarding what is on it. The sign-in prompt is always mounted.
  const { authRequired, sessionKnown } = useAuth();
  const [released, setReleased] = useState(false);
  const ready = Boolean(sessionKnown) && !authRequired;
  if (ready && !released) setReleased(true);
  const showPage = ready || released;
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const title = routeTitles[pathname] ?? "Scanorama";

  return (
    <ToastProvider>
      <DiscoveryNotifications />
      <GlobalShortcuts />
      {showPage && <OnboardingWizard />}
      <SignInModal />
      <div className="flex h-screen overflow-hidden">
        <Sidebar />
        <div className="flex flex-col flex-1 min-w-0">
          <Topbar title={title} />
          <main
            data-scroll-restoration-id={MAIN_SCROLL_ID}
            className="flex-1 overflow-y-auto p-4"
          >
            {showPage ? <Outlet /> : null}
          </main>
        </div>
      </div>
    </ToastProvider>
  );
}
