import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAPIKeyActions, useAPIKeys } from "../../api/hooks/use-api-keys";
import { renderWithRouter } from "../../test/utils";
import { APIKeysCard } from "./api-keys-card";

vi.mock("../../api/hooks/use-api-keys", () => ({ useAPIKeys: vi.fn(), useAPIKeyActions: vi.fn() }));

const fixture = {
  id: "fixture-id",
  name: "Inventory dashboard",
  key_prefix: "fake_key...",
  role: "readonly",
  state: "Active",
  notes: "Inventory totals",
  created_at: "2026-12-01T10:00:00Z",
} as const;

const create = vi.fn();
const update = vi.fn();
const revoke = vi.fn();
const refetch = vi.fn();
const fakeKey = "fake-api-key-browser-test";

function setupDefaultMocks() {
  vi.mocked(useAPIKeys).mockReturnValue({
    data: { keys: [fixture], config_key_count: 1 },
    isLoading: false,
    isError: false,
    refetch,
  } as unknown as ReturnType<typeof useAPIKeys>);
  vi.mocked(useAPIKeyActions).mockReturnValue({ create, update, revoke });
  create.mockResolvedValue(fakeKey);
  update.mockResolvedValue(undefined);
  revoke.mockResolvedValue(undefined);
}

beforeEach(() => {
  vi.resetAllMocks();
  setupDefaultMocks();
});

const renderCard = (canWrite = true) => renderWithRouter(<APIKeysCard canWrite={canWrite} signingOut={false} />);

describe("API keys", () => {
  it("defaults to Read-only, copies the key and removes it on Done", async () => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, "writeText");
    await renderCard();
    expect(screen.getByText(/1 key in the config file has admin access/)).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Create key" }));
    const form = screen.getByRole("heading", { name: "New API key" }).closest("form")!;
    expect(within(form).getByLabelText("Role")).toHaveValue("readonly");
    expect(within(form).getByText(/View inventory, scans, profiles, networks, DNS zones, schedules, and server settings/)).toBeVisible();
    await user.type(within(form).getByLabelText("Name"), "Example client");
    await user.click(within(form).getByRole("button", { name: "Create key" }));
    expect(create).toHaveBeenCalledWith({ name: "Example client", role: "readonly", notes: "" });
    expect(await screen.findByLabelText("New API key")).toHaveValue(fakeKey);
    await user.click(screen.getByRole("button", { name: "Copy" }));
    expect(copy).toHaveBeenCalledWith(fakeKey);
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByLabelText("New API key")).toBeNull();
  });

  it("edits the role and asks before revocation", async () => {
    const user = userEvent.setup();
    await renderCard();
    await user.click(screen.getByRole("button", { name: "Edit Inventory dashboard" }));
    await user.selectOptions(screen.getByLabelText("Role"), "operator");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith("fixture-id", {
      role: "operator",
    });
    await user.click(screen.getByRole("button", { name: "Revoke Inventory dashboard" }));
    expect(revoke).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Confirm" }));
    expect(revoke).toHaveBeenCalledWith("fixture-id");
  });

  it("sends only the notes when an admin edits a note", async () => {
    const user = userEvent.setup();
    await renderCard();
    await user.click(screen.getByRole("button", { name: "Edit Inventory dashboard" }));
    await user.clear(screen.getByLabelText("Notes (optional)"));
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith("fixture-id", { notes: "" });
  });

  it("keeps the form and reports a rejected edit", async () => {
    update.mockRejectedValue(new Error("You cannot demote this key."));
    const user = userEvent.setup();
    await renderCard();
    await user.click(screen.getByRole("button", { name: "Edit Inventory dashboard" }));
    await user.selectOptions(screen.getByLabelText("Role"), "operator");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("You cannot demote this key.");
    expect(screen.getByLabelText("Role")).toHaveValue("operator");
  });

  it("offers no write controls with authentication off", async () => {
    await renderCard(false);
    expect(screen.getByText("Enable sign-in to create, edit, or revoke API keys.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Create key" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit Inventory dashboard" })).toBeNull();
  });
});
