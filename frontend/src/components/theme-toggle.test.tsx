import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ThemeToggle } from "./theme-toggle";
import { useTheme, type Theme } from "../hooks/use-theme";

vi.mock("../hooks/use-theme", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../hooks/use-theme")>()),
  useTheme: vi.fn(),
}));

const setTheme = vi.fn();

function renderToggle(theme: Theme) {
  vi.mocked(useTheme).mockReturnValue({ theme, setTheme });
  render(
    <>
      <ThemeToggle />
      <button type="button">after</button>
    </>,
  );
  return {
    user: userEvent.setup(),
    button: screen.getByRole("button", { name: /^Theme:/ }),
  };
}

describe("ThemeToggle", () => {
  beforeEach(() => setTheme.mockReset());
  afterEach(() => vi.clearAllMocks());

  it("names the current theme on the button and keeps the menu closed", () => {
    const { button } = renderToggle("terminal");

    expect(button).toHaveAccessibleName("Theme: Terminal");
    expect(button).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();
  });

  it("offers all three themes with the current one pressed", async () => {
    const { user, button } = renderToggle("dark");

    await user.click(button);

    const group = screen.getByRole("group", { name: "Theme" });
    const items = within(group).getAllByRole("button");
    expect(items.map((item) => item.textContent)).toEqual(["Light", "Dark", "Terminal"]);
    expect(items.map((item) => item.getAttribute("aria-pressed"))).toEqual(["false", "true", "false"]);
  });

  it("sets the chosen theme and closes the menu", async () => {
    const { user, button } = renderToggle("dark");

    await user.click(button);
    await user.click(screen.getByRole("button", { name: "Terminal" }));

    expect(setTheme).toHaveBeenCalledExactlyOnceWith("terminal");
    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();
    expect(button).toHaveFocus();
  });

  it("closes on Escape without changing the theme", async () => {
    const { user, button } = renderToggle("light");

    await user.click(button);
    await user.keyboard("{Escape}");

    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();
    expect(button).toHaveFocus();
    expect(setTheme).not.toHaveBeenCalled();
  });

  it("closes on a click outside the menu", async () => {
    const { user, button } = renderToggle("light");

    await user.click(button);
    await user.click(document.body);

    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();
  });

  it("closes when Tab moves focus past it", async () => {
    const { user, button } = renderToggle("light");

    await user.click(button);
    await user.tab();
    await user.tab();
    await user.tab();
    expect(screen.getByRole("group", { name: "Theme" })).toBeInTheDocument();
    await user.tab();

    expect(screen.getByRole("button", { name: "after" })).toHaveFocus();
    expect(screen.queryByRole("group", { name: "Theme" })).not.toBeInTheDocument();
  });

  // Safari does not focus a clicked button, so the blur names no new target.
  it("stays open on a blur with no new focus target", async () => {
    const { user, button } = renderToggle("light");

    await user.click(button);
    fireEvent.blur(button, { relatedTarget: null });

    expect(screen.getByRole("group", { name: "Theme" })).toBeInTheDocument();
  });
});
