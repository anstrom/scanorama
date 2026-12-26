import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { createUrlState } from "../test/url-state";
import { useOpenItem } from "./use-open-item";

const url = createUrlState();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => url.useNavigate(),
  useSearch: () => url.useSearch(),
}));

describe("useOpenItem", () => {
  beforeEach(() => url.reset());

  const render = () => renderHook(() => useOpenItem("/networks")).result;

  it("opens and closes an item with a history entry each", () => {
    const result = render();
    act(() => result.current.openItem("a"));
    expect(url.search).toEqual({ network: "a" });
    expect(result.current.openId).toBe("a");
    act(() => result.current.closeItem());
    expect(result.current.openId).toBeUndefined();
    expect(url.length).toBe(3);
  });

  it("does not navigate to the state it is already in", () => {
    const result = render();
    act(() => result.current.closeItem());
    act(() => result.current.openItem("a"));
    act(() => result.current.openItem("a"));
    expect(url.navigate).toHaveBeenCalledTimes(1);
  });

  it("ignores a late close once another item is open", () => {
    const result = render();
    act(() => result.current.openItem("a"));
    const closeA = result.current.closeItem;
    act(() => result.current.openItem("b"));
    act(() => closeA());
    expect(result.current.openId).toBe("b");
  });

  it("ignores a late close once the page is gone", () => {
    const { result, unmount } = renderHook(() => useOpenItem("/networks"));
    act(() => result.current.openItem("a"));
    unmount();
    url.navigate.mockClear();
    result.current.closeItem();
    expect(url.navigate).not.toHaveBeenCalled();
  });
});
