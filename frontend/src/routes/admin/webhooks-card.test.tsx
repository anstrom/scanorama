import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useMutation } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../../api/hooks/use-webhooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/hooks/use-webhooks")>()),
  useWebhooks: vi.fn(() => ({ data: [], isLoading: false, error: null })),
  useCreateWebhook: vi.fn(),
  useUpdateWebhook: vi.fn(),
  useDeleteWebhook: vi.fn(),
  useTestWebhook: vi.fn(),
  useDeliveryLogs: vi.fn(),
}));
const mockToast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: mockToast }),
}));

import { useCreateWebhook } from "../../api/hooks/use-webhooks";
import { WebhooksCard } from "./webhooks-card";
import { createQueryWrapper } from "../../test/utils";

const GENERATED = "generated-example-secret";
const createWebhook = vi.fn();

/** Fills in and submits the form; returns the user, whose clipboard is a stub. */
async function addWebhook({ secret }: { secret?: string } = {}) {
  const user = userEvent.setup();
  render(<WebhooksCard />, { wrapper: createQueryWrapper().Wrapper });
  await user.click(screen.getAllByRole("button", { name: /add webhook/i })[0]);
  await user.click(screen.getByPlaceholderText("https://example.com/webhook"));
  await user.paste("https://example.com/hook");
  if (secret) {
    await user.click(screen.getByPlaceholderText(/leave blank/i));
    await user.paste(secret);
  }
  await user.click(screen.getByRole("checkbox", { name: "Host Online" }));
  await user.click(screen.getByRole("button", { name: /create webhook/i }));
  return user;
}

const shownSecret = () => screen.queryByRole("textbox", { name: /webhook secret/i });

beforeEach(() => {
  vi.clearAllMocks();
  createWebhook.mockImplementation(async (body: { secret?: string }) => ({
    id: "wh-1",
    secret: body.secret ?? GENERATED,
  }));
  // A real mutation, so that isPending follows the request.
  vi.mocked(useCreateWebhook).mockImplementation(
    () =>
      useMutation({
        mutationFn: (body: { secret?: string }) => createWebhook(body),
      }) as unknown as ReturnType<typeof useCreateWebhook>,
  );
});

afterEach(() => {
  vi.restoreAllMocks();
  Reflect.deleteProperty(document, "execCommand");
});

describe("WebhooksCard generated secret", () => {
  it("shows the generated secret until the user is done with it", async () => {
    const user = await addWebhook();

    expect(createWebhook).toHaveBeenCalledWith({
      url: "https://example.com/hook",
      secret: undefined,
      events: ["host.online"],
    });
    expect(shownSecret()).toHaveValue(GENERATED);
    expect(screen.getByRole("status")).toHaveTextContent(/not shown again/i);

    await user.click(screen.getByRole("button", { name: "Done" }));

    expect(shownSecret()).toBeNull();
    // Opening the form again starts a new webhook.
    await user.click(screen.getAllByRole("button", { name: /add webhook/i })[0]);
    expect(shownSecret()).toBeNull();
    expect(screen.getByRole("button", { name: /create webhook/i })).toBeInTheDocument();
  });

  it("copies the generated secret", async () => {
    const user = await addWebhook();
    await user.click(screen.getByRole("button", { name: "Copy" }));

    expect(await navigator.clipboard.readText()).toBe(GENERATED);
    expect(mockToast.success).toHaveBeenCalledWith("Secret copied.");
  });

  it.each([
    { copied: true, result: "copies the selected secret" },
    { copied: false, result: "asks the user to copy it" },
  ])("without the Clipboard API, $result", async ({ copied }) => {
    const user = await addWebhook();
    vi.spyOn(navigator, "clipboard", "get").mockReturnValue(undefined as unknown as Clipboard);
    let selected: string | undefined;
    document.execCommand = vi.fn(() => {
      const input = shownSecret() as HTMLInputElement;
      selected = input.value.slice(input.selectionStart ?? 0, input.selectionEnd ?? 0);
      return copied;
    });

    await user.click(screen.getByRole("button", { name: "Copy" }));

    expect(selected).toBe(GENERATED);
    expect(mockToast.success).toHaveBeenCalledTimes(copied ? 1 : 0);
    expect(mockToast.error).toHaveBeenCalledTimes(copied ? 0 : 1);
    expect(shownSecret()).toHaveValue(GENERATED);
  });

  it("cannot be canceled while the webhook is being created", async () => {
    let respond: (response: { id: string; secret: string }) => void = () => {};
    createWebhook.mockReturnValue(
      new Promise((resolve) => {
        respond = resolve;
      }),
    );
    const user = await addWebhook();
    const cancel = screen.getByRole("button", { name: "Cancel" });
    await waitFor(() => expect(cancel).toBeDisabled());

    await user.click(cancel);
    act(() => respond({ id: "wh-1", secret: GENERATED }));

    await waitFor(() => expect(shownSecret()).toHaveValue(GENERATED));
  });

  it("does not show a secret the user chose", async () => {
    await addWebhook({ secret: "my-own-secret" });

    expect(createWebhook).toHaveBeenCalledWith(
      expect.objectContaining({ secret: "my-own-secret" }),
    );
    expect(shownSecret()).toBeNull();
    expect(mockToast.success).toHaveBeenCalledWith("Webhook created.");
    expect(screen.queryByRole("button", { name: /create webhook/i })).toBeNull();
  });

  it("keeps the form open with the error when creating fails", async () => {
    createWebhook.mockRejectedValue(new Error("url must be http or https"));
    await addWebhook();

    expect(screen.getByText("url must be http or https")).toBeInTheDocument();
    expect(shownSecret()).toBeNull();
    expect(screen.getByRole("button", { name: /create webhook/i })).toBeInTheDocument();
  });
});
