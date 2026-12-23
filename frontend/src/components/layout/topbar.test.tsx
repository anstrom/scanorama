import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { Topbar } from "./topbar";

// ── Mock hooks used by Topbar ─────────────────────────────────────────────────

vi.mock("../../api/hooks/use-system", () => ({
  useHealth: vi.fn(),
}));

vi.mock("../../lib/use-ws", () => ({
  useWsStatus: vi.fn(),
}));

vi.mock("../../hooks/use-theme", () => ({
  useTheme: vi.fn(),
}));

vi.mock("../../lib/auth", () => ({
  useAuth: vi.fn(),
}));

import { useHealth } from "../../api/hooks/use-system";
import { useWsStatus } from "../../lib/use-ws";
import { useTheme } from "../../hooks/use-theme";
import { useAuth } from "../../lib/auth";

const mockUseHealth = vi.mocked(useHealth);
const mockUseWsStatus = vi.mocked(useWsStatus);
const mockUseTheme = vi.mocked(useTheme);
const mockUseAuth = vi.mocked(useAuth);

function setupDefaultMocks() {
  mockUseHealth.mockReturnValue({
    data: { status: "healthy" },
    isLoading: false,
    error: null,
  } as ReturnType<typeof useHealth>);
  mockUseWsStatus.mockReturnValue("connected");
  mockUseTheme.mockReturnValue({
    theme: "dark",
    toggleTheme: vi.fn(),
  });
  mockUseAuth.mockReturnValue({ authRequired: false, signedIn: false });
}

// ── Tests ──────────────────────────────────────────────────────────────────────

describe("Topbar", () => {
  beforeEach(() => {
    setupDefaultMocks();
  });

  it("renders the title", () => {
    render(<Topbar title="Dashboard" />);
    expect(screen.getByText("Dashboard")).toBeInTheDocument();
  });

  it("shows 'Connected' when WS is connected", () => {
    mockUseWsStatus.mockReturnValue("connected");
    render(<Topbar title="Test" />);
    expect(screen.getByText("Connected")).toBeInTheDocument();
  });

  it("shows 'Sign-in required', not 'Offline', while the sign-in prompt is open", () => {
    mockUseWsStatus.mockReturnValue("disconnected");
    mockUseAuth.mockReturnValue({ authRequired: true, signedIn: false });
    render(<Topbar title="Test" />);
    expect(screen.getByText("Sign-in required")).toBeInTheDocument();
    expect(screen.queryByText("Offline")).not.toBeInTheDocument();
  });

  it("shows 'Offline' when WS is disconnected and no sign-in is pending", () => {
    mockUseWsStatus.mockReturnValue("disconnected");
    render(<Topbar title="Test" />);
    expect(screen.getByText("Offline")).toBeInTheDocument();
    expect(screen.queryByText("Sign-in required")).not.toBeInTheDocument();
  });

  it("shows 'WS Error' even with the sign-in prompt open", () => {
    mockUseWsStatus.mockReturnValue("error");
    mockUseAuth.mockReturnValue({ authRequired: true, signedIn: false });
    render(<Topbar title="Test" />);
    expect(screen.getByText("WS Error")).toBeInTheDocument();
  });

  it("shows 'Healthy' when API is healthy", () => {
    render(<Topbar title="Test" />);
    expect(screen.getByText("Healthy")).toBeInTheDocument();
  });

  it("shows 'Unhealthy' when API is not healthy", () => {
    mockUseHealth.mockReturnValue({
      data: { status: "unhealthy" },
      isLoading: false,
      error: null,
    } as ReturnType<typeof useHealth>);
    render(<Topbar title="Test" />);
    expect(screen.getByText("Unhealthy")).toBeInTheDocument();
  });

  it("requests the command palette when the search button is clicked", async () => {
    const onSearch = vi.fn();
    document.addEventListener("search-requested", onSearch);
    render(<Topbar title="Test" />);
    await userEvent.click(screen.getByRole("button", { name: /search/i }));
    document.removeEventListener("search-requested", onSearch);
    expect(onSearch).toHaveBeenCalledTimes(1);
  });

  // ── ThemeToggle integration ────────────────────────────────────────────────

  it("renders Sun icon and correct aria-label when theme is dark", () => {
    mockUseTheme.mockReturnValue({ theme: "dark", toggleTheme: vi.fn() });
    render(<Topbar title="Test" />);
    const btn = screen.getByRole("button", { name: "Switch to light mode" });
    expect(btn).toBeInTheDocument();
  });

  it("renders Moon icon and correct aria-label when theme is light", () => {
    mockUseTheme.mockReturnValue({ theme: "light", toggleTheme: vi.fn() });
    render(<Topbar title="Test" />);
    const btn = screen.getByRole("button", { name: "Switch to dark mode" });
    expect(btn).toBeInTheDocument();
  });

  it("calls toggleTheme when the theme toggle button is clicked", async () => {
    const user = userEvent.setup();
    const toggleTheme = vi.fn();
    mockUseTheme.mockReturnValue({ theme: "dark", toggleTheme });
    render(<Topbar title="Test" />);
    const btn = screen.getByRole("button", { name: "Switch to light mode" });
    await user.click(btn);
    expect(toggleTheme).toHaveBeenCalledTimes(1);
  });

  // ── Signed-in user ─────────────────────────────────────────────────────────

  it("shows the OIDC user's name and role", () => {
    mockUseAuth.mockReturnValue({
      authRequired: false,
      signedIn: true,
      user: {
        display_name: "Ada Lovelace",
        auth_method: "oidc",
        role: "readonly",
      },
    });
    render(<Topbar title="Test" />);
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("Reader")).toBeInTheDocument();
  });

  it("shows an API key session's name without a role", () => {
    mockUseAuth.mockReturnValue({
      authRequired: false,
      signedIn: true,
      user: { display_name: "ci-key", auth_method: "api_key" },
    });
    render(<Topbar title="Test" />);
    expect(screen.getByText("ci-key")).toBeInTheDocument();
    expect(screen.queryByText("Admin")).not.toBeInTheDocument();
    expect(screen.queryByText("Reader")).not.toBeInTheDocument();
  });

  it("shows no user when signed out", () => {
    render(<Topbar title="Test" />);
    expect(screen.queryByTitle("Signed in")).not.toBeInTheDocument();
  });
});
