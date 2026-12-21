import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, render } from "@testing-library/react";
import { WsProvider } from "./use-ws";
import {
  markAuthRequired,
  markSessionKnown,
  markSignedIn,
  resetAuthForTests,
} from "./auth";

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
});
