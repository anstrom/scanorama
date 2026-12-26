// @vitest-environment node
import { describe, it, expect } from "vitest";
import { gatewayIPError } from "./gateway-ip";

describe("gatewayIPError", () => {
  it.each(["", "  ", "192.168.1.1", " 10.0.0.1 ", "fe80::1", "2001:db8::5"])(
    "accepts %j",
    (value) => {
      expect(gatewayIPError(value)).toBeNull();
    },
  );

  it.each(["10.0.0.0/24", "router.local", "router", "abc", "10.0.0.1 extra"])(
    "rejects %j",
    (value) => {
      expect(gatewayIPError(value)).toMatch(/must be an IP address/);
    },
  );
});
