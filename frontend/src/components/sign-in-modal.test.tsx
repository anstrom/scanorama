import { describe, it, expect, beforeEach, vi } from "vitest";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import { ApiError } from "../api/errors";
import { createQueryClient } from "../api/query-client";

vi.mock("../api/session", () => ({
  checkSession: vi.fn(),
  signIn: vi.fn(),
  oidcLoginURL: (remember: boolean) =>
    `/api/v1/auth/oidc/login?remember=${remember}`,
}));

import { checkSession, signIn } from "../api/session";
import { SignInModal } from "./sign-in-modal";
import {
  beginSignOut,
  markAuthRequired,
  markSignedIn,
  resetAuthForTests,
  setOIDCLabel,
} from "../lib/auth";
import { createTestQueryClient } from "../test/utils";

const mockCheck = vi.mocked(checkSession);
const mockSignIn = vi.mocked(signIn);

function renderModal() {
  const queryClient = createTestQueryClient();
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");
  render(
    <QueryClientProvider client={queryClient}>
      <SignInModal />
    </QueryClientProvider>,
  );
  return { invalidate, queryClient };
}

function submitKey(key: string) {
  fireEvent.change(screen.getByLabelText("API key"), {
    target: { value: key },
  });
  fireEvent.click(screen.getByRole("button", { name: /sign in/i }));
}

describe("SignInModal", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCheck.mockResolvedValue(undefined);
    resetAuthForTests();
  });

  it("checks the session on mount and renders nothing while not required", () => {
    renderModal();
    expect(mockCheck).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens when sign-in becomes required", () => {
    renderModal();
    act(() => markAuthRequired());
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: "Sign in" }),
    ).toBeInTheDocument();
  });

  it("requires a non-empty key", () => {
    act(() => markAuthRequired());
    renderModal();
    submitKey("   ");
    expect(screen.getByRole("alert")).toHaveTextContent("Enter an API key.");
    expect(mockSignIn).not.toHaveBeenCalled();
  });

  it("shows the server's error and stays open", async () => {
    mockSignIn.mockResolvedValue({ ok: false, message: "Invalid API key." });
    act(() => markAuthRequired());
    renderModal();
    submitKey("sk_wrong");
    await waitFor(() =>
      expect(screen.getByRole("alert")).toHaveTextContent("Invalid API key."),
    );
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("signs in with the trimmed key, closes, and refetches", async () => {
    mockSignIn.mockImplementation(async () => {
      markSignedIn();
      return { ok: true };
    });
    act(() => markAuthRequired());
    const { invalidate } = renderModal();
    submitKey("  sk_good ");
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
    expect(mockSignIn).toHaveBeenCalledWith("sk_good", false);
    expect(invalidate).toHaveBeenCalled();
  });

  it("passes the remember choice", async () => {
    mockSignIn.mockResolvedValue({ ok: true });
    act(() => markAuthRequired());
    renderModal();
    fireEvent.click(screen.getByLabelText("Remember on this device"));
    submitKey("sk_good");
    await waitFor(() =>
      expect(mockSignIn).toHaveBeenCalledWith("sk_good", true),
    );
  });

  it.each([
    ["starts", beginSignOut],
    ["finishes", markAuthRequired],
  ] as const)("security fix: skips the refetch when sign-out %s during cancellation", async (when, change) => {
    mockSignIn.mockImplementation(async () => {
      markSignedIn();
      return { ok: true };
    });
    markAuthRequired();
    const { invalidate, queryClient } = renderModal();
    let finish!: () => void;
    vi.spyOn(queryClient, "cancelQueries").mockImplementation(
      () => new Promise<void>((resolve) => (finish = resolve)),
    );
    submitKey("test-key-a");
    await waitFor(() => expect(finish).toBeDefined());
    act(() => change());
    await act(async () => finish());
    expect(invalidate).not.toHaveBeenCalled();
    if (when === "finishes") expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("has no OIDC button when the server does not offer it", () => {
    act(() => markAuthRequired());
    renderModal();
    expect(
      screen.queryByRole("button", { name: /sign in with/i }),
    ).not.toBeInTheDocument();
  });

  it("offers OIDC sign-in with the configured label and keeps the API key field", () => {
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    act(() => {
      setOIDCLabel("Microsoft");
      markAuthRequired();
    });
    renderModal();
    expect(screen.getByLabelText("API key")).toBeInTheDocument();
    fireEvent.click(screen.getByLabelText("Remember on this device"));
    fireEvent.click(
      screen.getByRole("button", { name: "Sign in with Microsoft" }),
    );
    expect(assign).toHaveBeenCalledWith(
      "/api/v1/auth/oidc/login?remember=true",
    );
    vi.unstubAllGlobals();
  });
});

describe("SignInModal with a request in flight when the session expired", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCheck.mockResolvedValue(undefined);
    resetAuthForTests();
  });

  it("refetches with the new session instead of keeping the stale 401", async () => {
    // The first request left before the session expired and is still pending
    // when the user signs back in; the second is the refetch after sign-in.
    let failStale!: (err: unknown) => void;
    const queryFn = vi
      .fn()
      .mockImplementationOnce(
        () => new Promise((_resolve, reject) => (failStale = reject)),
      )
      .mockResolvedValue("fresh data");

    function Probe() {
      const { data, isError } = useQuery({ queryKey: ["protected"], queryFn });
      return <p>{isError ? "failed" : (data ?? "loading")}</p>;
    }

    mockSignIn.mockImplementation(async () => {
      markSignedIn();
      return { ok: true };
    });
    act(() => markAuthRequired());
    render(
      <QueryClientProvider client={createQueryClient()}>
        <Probe />
        <SignInModal />
      </QueryClientProvider>,
    );
    await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(1));

    submitKey("sk_good");
    await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(2));

    // The stale request now comes back 401. It must not decide the outcome.
    await act(async () => {
      failStale(new ApiError(401, null));
    });

    expect(await screen.findByText("fresh data")).toBeInTheDocument();
    expect(screen.queryByText("failed")).not.toBeInTheDocument();
    expect(queryFn).toHaveBeenCalledTimes(2);
  });
});
