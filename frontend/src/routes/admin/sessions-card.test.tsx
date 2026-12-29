/* eslint-disable @typescript-eslint/no-explicit-any */
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expectTablePagination } from "../../test/pagination";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { SessionsCard } from "./sessions-card";
import { ToastProvider } from "../../components/toast-provider";
import type { WebSession } from "../../api/hooks/use-sessions";

vi.mock("../../api/hooks/use-sessions", () => ({
  useSessions: vi.fn(),
  useRevokeSession: vi.fn(),
  useRevokeUserSessions: vi.fn(),
}));

import {
  useSessions,
  useRevokeSession,
  useRevokeUserSessions,
} from "../../api/hooks/use-sessions";
const mockUseSessions = vi.mocked(useSessions);
const mockUseRevokeSession = vi.mocked(useRevokeSession);
const mockUseRevokeUserSessions = vi.mocked(useRevokeUserSessions);

const oidcSession: WebSession = {
  id: "s-1",
  auth_method: "oidc",
  display_name: "Ada Lovelace",
  preferred_username: "ada@example.com",
  oidc_subject: "sub-ada",
  role: "operator",
  created_at: "2026-12-18T10:00:00Z",
  expires_at: "2026-12-18T22:00:00Z",
};

const keySession: WebSession = {
  id: "s-2",
  auth_method: "api_key",
  display_name: "ci-key",
  created_at: "2026-12-18T09:00:00Z",
  expires_at: "2026-12-19T09:00:00Z",
};

let revoke: ReturnType<typeof vi.fn>;
let revokeUser: ReturnType<typeof vi.fn>;

function setup() {
  return render(
    <ToastProvider>
      <SessionsCard />
    </ToastProvider>,
  );
}

beforeEach(() => {
  revoke = vi.fn().mockResolvedValue(undefined);
  revokeUser = vi.fn().mockResolvedValue(2);
  mockUseSessions.mockReturnValue({
    data: [oidcSession, keySession],
    isLoading: false,
    isError: false,
  } as any);
  mockUseRevokeSession.mockReturnValue({
    mutateAsync: revoke,
    isPending: false,
  } as any);
  mockUseRevokeUserSessions.mockReturnValue({
    mutateAsync: revokeUser,
    isPending: false,
  } as any);
});

describe("SessionsCard", () => {
  it("pages sessions while counting all active sessions", async () => {
    const data = Array.from({ length: 32 }, (_, i) => ({ ...keySession, id: String(i) }));
    mockUseSessions.mockReturnValue({ data } as ReturnType<typeof useSessions>);
    setup();
    await expectTablePagination(data.length);
    expect(screen.getByText("32 active")).toBeVisible();
  });

  it("lists sessions with user, username and role", () => {
    setup();
    expect(screen.getByText("Sessions")).toBeInTheDocument();
    expect(screen.getByText("2 active")).toBeInTheDocument();
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("ada@example.com")).toBeInTheDocument();
    expect(screen.getByText("Operator")).toBeInTheDocument();
    expect(screen.getByText("ci-key")).toBeInTheDocument();
    expect(screen.getByText("API key")).toBeInTheDocument();
  });

  it("offers ending all of a user's sessions only for OIDC sessions", () => {
    setup();
    const [, adaRow, keyRow] = screen.getAllByRole("row");
    expect(
      within(adaRow!).getByRole("button", { name: /end all/i }),
    ).toBeInTheDocument();
    expect(
      within(keyRow!).queryByRole("button", { name: /end all/i }),
    ).not.toBeInTheDocument();
  });

  it("shows skeletons while loading", () => {
    mockUseSessions.mockReturnValue({
      data: undefined,
      isLoading: true,
      isError: false,
    } as any);
    const { container } = setup();
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(
      0,
    );
  });

  it("shows an empty state", () => {
    mockUseSessions.mockReturnValue({
      data: [],
      isLoading: false,
      isError: false,
    } as any);
    setup();
    expect(
      screen.getByText("No one is signed in to the web UI."),
    ).toBeInTheDocument();
  });

  it("shows the error when the list fails", () => {
    mockUseSessions.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
      error: new Error("database down"),
    } as any);
    setup();
    expect(
      screen.getByText("Could not load sessions: database down"),
    ).toBeInTheDocument();
  });

  it("ends one session after confirmation", async () => {
    setup();
    const [, adaRow] = screen.getAllByRole("row");
    await userEvent.click(
      within(adaRow!).getByRole("button", { name: /^end$/i }),
    );
    expect(within(adaRow!).getByText("End this session of Ada Lovelace?")).toBeVisible();
    expect(revoke).not.toHaveBeenCalled();
    await userEvent.click(within(adaRow!).getByRole("button", { name: "Confirm" }));
    expect(revoke).toHaveBeenCalledWith("s-1");
    expect(await screen.findByText("Session ended.")).toBeInTheDocument();
  });

  it("does nothing when the confirmation is declined", async () => {
    setup();
    const [, adaRow] = screen.getAllByRole("row");
    await userEvent.click(
      within(adaRow!).getByRole("button", { name: /^end$/i }),
    );
    await userEvent.click(within(adaRow!).getByRole("button", { name: "Cancel" }));
    expect(revoke).not.toHaveBeenCalled();
    expect(within(adaRow!).queryByText("Confirm")).toBeNull();
  });

  it("ends every session of the user by subject", async () => {
    setup();
    const [, adaRow] = screen.getAllByRole("row");
    await userEvent.click(
      within(adaRow!).getByRole("button", { name: /end all/i }),
    );
    expect(within(adaRow!).getByText("End every session of Ada Lovelace?")).toBeVisible();
    expect(revokeUser).not.toHaveBeenCalled();
    await userEvent.click(within(adaRow!).getByRole("button", { name: "Confirm" }));
    expect(revokeUser).toHaveBeenCalledWith("sub-ada");
    expect(
      await screen.findByText("Ended 2 sessions of Ada Lovelace."),
    ).toBeInTheDocument();
  });

  it("reports a failed revoke", async () => {
    revoke.mockRejectedValue(new Error("session not found"));
    setup();
    const [, adaRow] = screen.getAllByRole("row");
    await userEvent.click(
      within(adaRow!).getByRole("button", { name: /^end$/i }),
    );
    await userEvent.click(within(adaRow!).getByRole("button", { name: "Confirm" }));
    expect(
      await screen.findByText("Failed to end the session: session not found"),
    ).toBeInTheDocument();
  });
});
