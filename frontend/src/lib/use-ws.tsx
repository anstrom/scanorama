import { createContext, useContext, useEffect, useState } from "react";
import type { ReactNode } from "react";
import { WsManager } from "./ws";
import { useAuth } from "./auth";
import type { WsStatus } from "./ws";

// ── Context ────────────────────────────────────────────────────────────────────

interface WsContextValue {
  manager: WsManager | null;
  status: WsStatus;
}

const INITIAL: WsContextValue = { manager: null, status: "disconnected" };

const WsContext = createContext<WsContextValue>(INITIAL);

// ── Provider ───────────────────────────────────────────────────────────────────

export function WsProvider({ children }: { children: ReactNode }) {
  // Reconnect on sign-in / sign-out so the handshake carries the current
  // session cookie. /api/v1/ws is not a public path, so wait until the session
  // check has answered, and stay disconnected while the sign-in prompt is open,
  // rather than connecting into a 401.
  const { signedIn, authRequired, sessionKnown } = useAuth();
  // Bundle manager + status into one state object so we never read a ref during
  // render and never call setState synchronously in the effect body.
  // The effect only subscribes; the manager is delivered to state via the
  // onStatusChange callback, which fires asynchronously after connect().
  const [ctx, setCtx] = useState<WsContextValue>(INITIAL);

  useEffect(() => {
    if (!sessionKnown || authRequired) return;
    const wsProtocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const url = `${wsProtocol}//${window.location.host}/api/v1/ws`;
    const mgr = new WsManager(url);

    // Wire status updates — the callback fires asynchronously (on WS events),
    // so React never sees setState called synchronously inside the effect body.
    const unsub = mgr.onStatusChange((s: WsStatus) => {
      setCtx({ manager: mgr, status: s });
    });

    // Defer connect() by one tick so the very first setStatus("connecting")
    // call — which happens synchronously inside connect() — is not a
    // synchronous setState within the effect setup body.
    const timerId = setTimeout(() => {
      mgr.connect();
    }, 0);

    return () => {
      clearTimeout(timerId);
      unsub();
      mgr.disconnect();
      setCtx(INITIAL);
    };
  }, [signedIn, authRequired, sessionKnown]);

  return <WsContext.Provider value={ctx}>{children}</WsContext.Provider>;
}

// ── Hooks ──────────────────────────────────────────────────────────────────────
//
// Note: eslint-plugin-react-refresh may warn that this file mixes a component
// (WsProvider) with hook exports. This is a dev-only fast-refresh heuristic
// and does not affect production builds or runtime behaviour.

// eslint-disable-next-line react-refresh/only-export-components
export function useWs(): WsContextValue {
  return useContext(WsContext);
}

// eslint-disable-next-line react-refresh/only-export-components
export function useWsStatus(): WsStatus {
  return useContext(WsContext).status;
}
