import { describe, it, expect } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useBannerExpansion } from "./use-banner-expansion";

describe("useBannerExpansion", () => {
  it("starts with nothing expanded", () => {
    const { result } = renderHook(() => useBannerExpansion());
    expect(result.current.expandedBanners.size).toBe(0);
    expect(result.current.expandedRawBanners.size).toBe(0);
  });

  it("toggles a port's banner by port and protocol", () => {
    const { result } = renderHook(() => useBannerExpansion());

    act(() => result.current.toggleBanner(443, "tcp"));
    act(() => result.current.toggleBanner(53, "udp"));
    expect([...result.current.expandedBanners].sort()).toEqual([
      "443-tcp",
      "53-udp",
    ]);

    act(() => result.current.toggleBanner(443, "tcp"));
    expect([...result.current.expandedBanners]).toEqual(["53-udp"]);
  });

  it("toggles a truncated banner independently of the port rows", () => {
    const { result } = renderHook(() => useBannerExpansion());

    act(() => result.current.toggleRawBanner("443-tcp"));
    expect(result.current.expandedRawBanners.has("443-tcp")).toBe(true);
    expect(result.current.expandedBanners.size).toBe(0);

    act(() => result.current.toggleRawBanner("443-tcp"));
    expect(result.current.expandedRawBanners.size).toBe(0);
  });
});
