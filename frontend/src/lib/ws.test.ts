import { describe, it, expect, afterEach, vi } from "vitest";
import { WsManager } from "./ws";

describe("WsManager.connect", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("connects to the bare URL: no credentials in the URL or protocols", () => {
    const ctor = vi.fn();
    class FakeWebSocket {
      static OPEN = 1;
      static CONNECTING = 0;
      readyState = 0;
      constructor(...args: unknown[]) {
        ctor(...args);
      }
      close() {}
    }
    vi.stubGlobal("WebSocket", FakeWebSocket);

    const mgr = new WsManager("ws://host/api/v1/ws");
    mgr.connect();

    expect(ctor).toHaveBeenCalledWith("ws://host/api/v1/ws");
    mgr.disconnect();
  });
});
