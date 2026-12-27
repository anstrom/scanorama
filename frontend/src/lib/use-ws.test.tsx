import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, render } from "@testing-library/react";
import { WsProvider } from "./use-ws";
import { signOut } from "../api/session";
import { api } from "../api/client";
import { useCan } from "./permissions";
import {
  getAuthState,
  markAuthRequired,
  markSessionKnown,
  markSignedIn,
  resetAuthForTests,
  setOIDCLabel,
} from "./auth";

vi.mock("../api/client", () => ({ api: { DELETE: vi.fn() }, API_BASE_URL: "/api/v1" }));

const created: string[] = [];
const closed: string[] = [];

class FakeWebSocket {
  static OPEN = 1;
  static CONNECTING = 0;
  readyState = 0;
  url: string;
  constructor(url: string) {
    this.url = url;
    created.push(url);
  }
  close() {
    closed.push(this.url);
  }
}

describe("WsProvider", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", FakeWebSocket);
    created.length = 0;
    closed.length = 0;
    resetAuthForTests();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("does not connect before the session check has answered", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(0);
  });

  it("connects once the session check finds auth disabled", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(0);

    act(() => markSessionKnown());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);
    expect(created[0]).toMatch(/\/api\/v1\/ws$/);
  });

  it("connects once the session check finds this browser signed in", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => markSignedIn());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);
  });

  it("never connects when the session check finds no session", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => markAuthRequired());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(0);
  });

  it("disconnects when sign-in becomes required, then reconnects after sign-in", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => markSignedIn());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);

    act(() => markAuthRequired());
    expect(closed).toHaveLength(1);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);

    act(() => markSignedIn());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(2);
  });

  it("security fix: keeps the socket and role restrictions until sign-out is confirmed", async () => {
    function Controls() {
      return useCan("POST", "/scans") ? <button>Start scan</button> : null;
    }
    setOIDCLabel("Test SSO");
    markSignedIn({ display_name: "test-a", auth_method: "oidc", role: "readonly" });
    const view = render(<WsProvider><Controls /></WsProvider>);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);
    let finish!: (value: unknown) => void;
    vi.mocked(api.DELETE).mockReturnValueOnce(new Promise((r) => (finish = r)) as never);
    let pending!: ReturnType<typeof signOut>;
    act(() => { pending = signOut(); });
    act(() => vi.runOnlyPendingTimers());
    expect(view.queryByText("Start scan")).not.toBeInTheDocument();
    expect(getAuthState().sessionKnown).toBe(true);
    expect(getAuthState().user).toBeUndefined();
    expect(getAuthState().oidcLabel).toBe("Test SSO");
    expect(closed).toHaveLength(0);
    expect(created).toHaveLength(1);
    await act(async () => {
      finish({ response: new Response(null, { status: 204 }) });
      await pending;
    });
    act(() => vi.runOnlyPendingTimers());
    expect(closed).toHaveLength(1);
    expect(created).toHaveLength(1);
    expect(getAuthState()).toMatchObject({ authRequired: true, oidcLabel: "Test SSO" });
  });
});
