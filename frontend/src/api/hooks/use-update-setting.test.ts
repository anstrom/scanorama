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

  it.each([
    ["identity.rank_order", '["ptr"]', true],
    ["discovery.auto_scan_max_hosts", "5", false],
  ])("saving %s refetches views that name hosts: %s", async (key, value, refetched) => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(JSON.stringify({ key, updated: true }))),
    );
    const { result, actHook, queryClient } = renderHookWithQuery(() => useUpdateSetting());
    queryClient.setDefaultOptions({ queries: { gcTime: Infinity } });
    const views = [["hosts", {}], ["groups", "1", "members", {}], ["networks", "address-map"]];
    for (const queryKey of [...views, ["admin", "settings"]]) queryClient.setQueryData(queryKey, {});

    await actHook(async () => {
      await result.current.mutateAsync({ key, value });
    });

    for (const queryKey of views) {
      expect(queryClient.getQueryState(queryKey)?.isInvalidated).toBe(refetched);
    }
    expect(queryClient.getQueryState(["admin", "settings"])?.isInvalidated).toBe(true);
  });
});
