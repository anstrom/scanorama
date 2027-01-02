import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { HandlersSignInSettings } from "../../api/generated";
import { useSignInSettings, useTestSignInConnection } from "../../api/hooks/use-sign-in-settings";
import { renderWithRouter } from "../../test/utils";
import { SignInSettings } from "./sign-in-settings";

vi.mock("../../api/hooks/use-sign-in-settings", () => ({
  useSignInSettings: vi.fn(),
  useTestSignInConnection: vi.fn(),
}));

const redirect = "https://inventory.example.test/api/v1/auth/oidc/callback";
const settings: HandlersSignInSettings = {
  auth_required: true,
  environment_variables: ["SCANORAMA_API_OIDC_SCOPES"],
  single_sign_on: {
    enabled: true, role_claim: "app_roles", issuer: "https://login.example.test/sample",
    client_id: "example-client", client_secret_set: true, redirect_url: redirect,
    scopes: ["openid", "profile"], button_label: "Example Identity",
  },
  connection: { state: "connected", full_check: true, checked_at: "2026-01-02T03:04:05Z" },
  roles: [
    { role: "admin", label: "Admin", capabilities: ["Manage server settings"], claim_values: ["Example.Admin"] },
    { role: "readonly", label: "Read-only", capabilities: ["View inventory"], claim_values: [] },
  ],
};

const mutate = vi.fn<ReturnType<typeof useTestSignInConnection>["mutate"]>();

function showSettings(data: HandlersSignInSettings) {
  vi.mocked(useSignInSettings, { partial: true }).mockReturnValue({ data });
}

function setupDefaultMocks() {
  showSettings(settings);
  vi.mocked(useTestSignInConnection, { partial: true }).mockReturnValue({ mutate });
}

beforeEach(() => {
  vi.clearAllMocks();
  setupDefaultMocks();
});

describe("Sign-in settings", () => {
  it("shows the settings and server-supplied role mapping and copies the callback address", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<SignInSettings />);
    for (const text of [
      "Provider answered", "The discovery document and signing keys were available.",
      "https://login.example.test/sample", "example-client", redirect, "Set", "openid, profile",
      "Sign in with Example Identity", "app_roles", "Manage server settings", "Example.Admin", "None mapped",
      "SCANORAMA_API_OIDC_SCOPES",
    ]) {
      expect(screen.getByText(text)).toBeVisible();
    }
    expect(screen.getByRole("time")).toHaveAttribute("datetime", "2026-01-02T03:04:05Z");
    await user.click(screen.getByRole("button", { name: "Copy redirect address" }));
    expect(await navigator.clipboard.readText()).toBe(redirect);
  });

  it("explains a failed provider check and cancels a repeat test on leaving the page", async () => {
    showSettings({ ...settings, connection: { state: "unreachable", reason: "No answer for the discovery document." } });
    const user = userEvent.setup();
    const { unmount } = await renderWithRouter(<SignInSettings />);
    expect(screen.getByText("Provider not reachable")).toBeVisible();
    expect(screen.getByText(/No answer for the discovery document.*still sign in with an API key/)).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Test connection" }));
    const signal: AbortSignal = mutate.mock.calls[0]![0];
    expect(signal.aborted).toBe(false);
    unmount();
    expect(signal.aborted).toBe(true);
  });

  it("shows setup help and the auth setting when sign-in is off", async () => {
    showSettings({ ...settings, auth_required: false, single_sign_on: { enabled: false, role_claim: "roles" } });
    await renderWithRouter(<SignInSettings />);
    expect(screen.getByText(/This server does not require sign-in/)).toBeVisible();
    expect(screen.getByText("api.auth_enabled: true")).toBeVisible();
    expect(screen.getByText("Off")).toBeVisible();
    expect(screen.getByRole("link", { name: "Single sign-on setup instructions" })).toHaveAttribute(
      "href", expect.stringContaining("CONFIGURATION.md#single-sign-on"),
    );
    expect(screen.queryByRole("button", { name: "Test connection" })).not.toBeInTheDocument();
  });

  it("shows a skeleton while settings load", async () => {
    vi.mocked(useSignInSettings, { partial: true }).mockReturnValue({ isLoading: true });
    const { container } = await renderWithRouter(<SignInSettings />);
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
  });

  it("shows a settings error", async () => {
    vi.mocked(useSignInSettings, { partial: true }).mockReturnValue({
      isError: true, error: new Error("The request failed"),
    });
    await renderWithRouter(<SignInSettings />);
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load sign-in settings: The request failed");
  });
});
