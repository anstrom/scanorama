import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BulkActionBar } from "./bulk-bar";

const PAGE_WIDTH = 320;
const MENU_WIDTH = 176;

/**
 * jsdom has no layout: the page gets a width, and the menu a box that starts
 * at buttonLeft and follows its `left` style.
 */
function layOut(buttonLeft: () => number) {
  vi.spyOn(document.documentElement, "clientWidth", "get").mockReturnValue(PAGE_WIDTH);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
    this: HTMLElement,
  ) {
    const left = buttonLeft() + (parseFloat(this.style.left) || 0);
    return { left, right: left + MENU_WIDTH } as DOMRect;
  });
}

async function openGroupMenu() {
  render(
    <BulkActionBar
      addressCount={1}
      selectedCount={1}
      pageCount={1}
      pageSelected={false}
      totalMatching={1}
      allMatching={false}
      groups={[{ id: "g1", name: "Servers" }]}
      deleting={false}
      addingToGroup={false}
      onToggleAllMatching={vi.fn()}
      onAddToGroup={vi.fn()}
      onClear={vi.fn()}
    />,
  );
  await userEvent.click(screen.getByRole("button", { name: "Add to group" }));
  return screen.getByRole("button", { name: "Servers" }).parentElement as HTMLElement;
}

describe("BulkActionBar group menu", () => {
  afterEach(() => vi.restoreAllMocks());

  it("stays under its button when it fits in the page", async () => {
    layOut(() => 33);
    const menu = await openGroupMenu();
    expect(menu.getBoundingClientRect().left).toBe(33);
  });

  it("moves left when it would pass the right edge of the page", async () => {
    layOut(() => 180);
    const menu = await openGroupMenu();
    expect(menu.getBoundingClientRect().right).toBe(PAGE_WIDTH - 8);
  });

  it("is placed again when the window is resized", async () => {
    let buttonLeft = 33;
    layOut(() => buttonLeft);
    const menu = await openGroupMenu();

    buttonLeft = 180;
    window.dispatchEvent(new Event("resize"));
    expect(menu.getBoundingClientRect().right).toBe(PAGE_WIDTH - 8);

    buttonLeft = 33;
    window.dispatchEvent(new Event("resize"));
    expect(menu.getBoundingClientRect().left).toBe(33);
  });
});
