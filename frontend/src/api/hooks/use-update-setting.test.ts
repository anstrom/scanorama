import { describe, it, expect, vi, afterEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { useUpdateSetting } from "./use-dashboard";

describe("useUpdateSetting", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("throws the server's reason for rejecting a value", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({ message: "discovery.auto_scan_max_hosts must be a whole number of at least 0" }),
          { status: 400 },
        ),
      ),
    );
    const { result, actHook } = renderHookWithQuery(() => useUpdateSetting());

    await actHook(async () => {
      await expect(
        result.current.mutateAsync({ key: "discovery.auto_scan_max_hosts", value: "-1" }),
      ).rejects.toThrow("must be a whole number of at least 0");
    });
  });
});
