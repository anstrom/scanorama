import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, render } from "@testing-library/react";
import { WsProvider } from "./use-ws";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "./auth";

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

  it("connects when auth is not required", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);
    expect(created[0]).toMatch(/\/api\/v1\/ws$/);
  });

  it("stays disconnected while sign-in is required, then reconnects", () => {
    render(<WsProvider>{null}</WsProvider>);
    act(() => vi.runOnlyPendingTimers());
    act(() => markAuthRequired());
    expect(closed).toHaveLength(1);
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(1);

    act(() => markSignedIn());
    act(() => vi.runOnlyPendingTimers());
    expect(created).toHaveLength(2);
  });
});
