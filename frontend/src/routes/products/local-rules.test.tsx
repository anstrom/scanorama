import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import list from "../../../../test/fixtures/localrules/list.json";
import preview from "../../../../test/fixtures/localrules/preview.json";
import modelPreview from "../../../../test/fixtures/localrules/model-table-preview.json";
import lookup from "../../../../test/fixtures/localrules/lookup.json";
import { ApiError } from "../../api/errors";
import { refetchable, renderWithRouter } from "../../test/utils";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { list as catalog } from "../../test/fixtures/catalog.json";
import { ProductsPage } from "../products";
import { LocalRules } from "./local-rules";

const { rules, host, propose, confirm, reload, can } = vi.hoisted(() => ({
  rules: vi.fn(), host: vi.fn(), propose: vi.fn(), confirm: vi.fn(), reload: vi.fn(), can: vi.fn(),
}));
vi.mock("../../api/hooks/use-local-rules", () => ({
  useLocalRules: rules,
  useHostRules: host,
  usePreviewRules: () => ({ mutateAsync: propose }),
  useConfirmRules: () => ({ mutateAsync: confirm }),
}));
vi.mock("../../api/hooks/use-catalog", () => ({ useCatalog: () => ({ data: catalog }), useProductCounts: () => ({ data: {} }) }));
vi.mock("../../lib/permissions", () => ({ useCan: can }));

const current = { ...list, can_save: true };
const { revision } = list;
const target_host = preview.target.host_id;
const rule = preview.changes[0].after;
const button = (name: string) => screen.getByRole("button", { name });
const dialog = () => within(screen.getByRole("dialog"));
const live = () => ({
  ...preview, expires_at: new Date(Date.now() + 300000).toISOString(), deadline: performance.now() + 300000,
});
function setupDefaultMocks() {
  vi.resetAllMocks();
  resetAuthForTests();
  can.mockReturnValue(true);
  rules.mockReturnValue({ data: current, refetch: reload });
  host.mockReturnValue({ data: lookup[5] });
  propose.mockResolvedValue(live());
  confirm.mockResolvedValue({ revision });
}
beforeEach(setupDefaultMocks);

it("pages the rule list independently of the product catalog", async () => {
  const items = Array.from({ length: 32 }, (_, i) => ({ ...list.rules[0], id: "rule-" + i }));
  rules.mockReturnValue({ data: { ...current, rules: items } });
  await renderWithRouter(<LocalRules />);
  const edits = () => screen.getAllByRole("button", { name: /^Edit rule-/ });
  expect(edits()).toHaveLength(25);
  await userEvent.click(button("Next page"));
  expect(edits()).toHaveLength(7);
  await userEvent.selectOptions(screen.getByLabelText("Rows per page"), "100");
  expect(screen.getByText("Page 1 of 1")).toBeVisible();
  expect(edits()).toHaveLength(32);
});

async function newRule() {
  const user = userEvent.setup();
  await renderWithRouter(<LocalRules hostId={target_host} />);
  await user.click(button("New rule"));
  await user.type(screen.getByLabelText("Rule ID"), rule.id);
  fireEvent.change(screen.getByLabelText(/^Rule YAML/), { target: { value: rule.yaml } });
  await user.click(button("Preview changes"));
  return user;
}

it("looks up this host, shows changes and counts, then confirms only the preview", async () => {
  const user = await newRule();
  expect(host).toHaveBeenCalledWith(target_host, revision);
  expect(propose).toHaveBeenCalledWith({ action: "upsert", revision, rule, target_host });
  expect(confirm).not.toHaveBeenCalled();
  expect(dialog().getByText("1 of 7 hosts affected")).toBeVisible();
  expect(dialog().getByText(/Other hosts affected/)).toHaveTextContent("0");
  expect(dialog().getAllByText("Sample local-r9")).toHaveLength(2);
  expect(dialog().getByText("All matches (1)")).toBeVisible();
  expect(dialog().getByText("Before · Absent")).toBeVisible();
  expect(dialog().getByText("After · Enabled")).toBeVisible();
  expect(dialog().getByText(/Example Labs Orbit R9/)).toBeVisible();
  await user.click(button("Confirm and save"));
  expect(confirm).toHaveBeenCalledWith(preview.handle);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(button("New rule")).toHaveFocus();
});

it.each([
  ["Disable local-hifi", { action: "disable", rule_id: "local-hifi" }],
  ["Enable local-hifi", { action: "enable", rule_id: "local-hifi" }],
  ["Disable all", { action: "disable-all" }],
  ["Roll back", { action: "rollback" }],
] as const)("previews %s before saving", async (label, request) => {
  const user = userEvent.setup();
  if (request.action === "enable") {
    rules.mockReturnValue({ data: { ...current, rules: [{ ...list.rules[0], disabled: true }] } });
  }
  await renderWithRouter(<LocalRules />);
  await user.click(button(label));
  expect(propose).not.toHaveBeenCalled();
  await user.click(button("Preview changes"));
  expect(propose).toHaveBeenCalledWith({ ...request, revision });
  expect(confirm).not.toHaveBeenCalled();
  await user.click(button("Confirm and save"));
  expect(confirm).toHaveBeenCalledWith(preview.handle);
});

it("edits a disabled rule without sending disabled, and binds an override to its listed version", async () => {
  const user = userEvent.setup();
  const original = list.rules[0];
  rules.mockReturnValue({ data: { ...current, rules: [{ ...original, disabled: true }] } });
  await renderWithRouter(<LocalRules />);
  await user.click(button("Edit local-hifi"));
  expect(screen.getByLabelText("Rule ID")).toHaveAttribute("readonly");
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue(original.yaml);
  await user.selectOptions(screen.getByRole("combobox"), "synology-dsm");
  await user.click(button("Preview changes"));
  expect(propose).toHaveBeenCalledWith({
    action: "upsert", revision,
    rule: { ...original, override: { target_id: "synology-dsm", target_version: "sample-version" } },
  });
  await user.click(button("Back to changes"));
  expect(screen.queryByText("Confirm and save")).toBeNull();
  await user.keyboard("{Escape}");
  expect(button("Edit local-hifi")).toHaveFocus();
  expect(confirm).not.toHaveBeenCalled();
});

it.each(["preview", "confirm"])("reloads on a stale %s and previews the retained text against the current revision", async (phase) => {
  (phase === "preview" ? propose : confirm).mockRejectedValueOnce(new ApiError(409, {}));
  const update = refetchable({ data: current, refetch: reload }, {
    data: { ...current, revision: "current" }, refetch: reload,
  });
  rules.mockImplementation(update.useList);
  reload.mockImplementation(update.arrive);
  const user = await newRule();
  if (phase === "confirm") await user.click(button("Confirm and save"));
  expect(reload).toHaveBeenCalledOnce();
  expect(dialog().getByRole("alert")).toHaveTextContent("preview again");
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue(rule.yaml);
  expect(screen.getByLabelText("Rule ID")).toHaveValue(rule.id);
  expect(screen.queryByText("Confirm and save")).toBeNull();
  await user.click(button("Preview changes"));
  expect(propose).toHaveBeenLastCalledWith({ action: "upsert", revision: "current", rule, target_host });
});

it("never offers to confirm an expired handle", async () => {
  propose.mockResolvedValueOnce({ ...preview, deadline: performance.now() - 1 });
  const user = await newRule();
  expect(screen.getByRole("alert")).toHaveTextContent("expired");
  expect(screen.queryByText("Confirm and save")).toBeNull();
  await user.click(button("Back to changes"));
  await user.click(button("Preview changes"));
  expect(button("Confirm and save")).toBeEnabled();
});

it("allows a live server preview even when the browser clock is ahead", async () => {
  propose.mockResolvedValueOnce({ ...live(), expires_at: new Date(Date.now() - 60000).toISOString() });
  const user = await newRule();
  expect(dialog().getByText("Preview expires in about 5 minutes.")).toBeVisible();
  await user.click(button("Confirm and save"));
  expect(confirm).toHaveBeenCalledWith(preview.handle);
});

it("retries reloading after a conflict without losing the draft", async () => {
  confirm.mockRejectedValueOnce(new ApiError(409, {}));
  const update = refetchable({ data: current, refetch: reload }, {
    data: { ...current, revision: "reloaded" }, refetch: reload,
  });
  rules.mockImplementation(update.useList);
  reload.mockRejectedValueOnce(new ApiError(503, {})).mockImplementationOnce(update.arrive);
  const user = await newRule();
  await user.click(button("Confirm and save"));
  expect(dialog().getByText(/Could not reload rules/)).toBeVisible();
  expect(button("Preview changes")).toBeDisabled();
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue(rule.yaml);
  await user.click(dialog().getByRole("button", { name: "Retry reload" }));
  expect(button("Preview changes")).toBeEnabled();
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue(rule.yaml);
  await user.click(button("Preview changes"));
  expect(propose).toHaveBeenLastCalledWith({ action: "upsert", revision: "reloaded", rule, target_host });
});

it.each(["Disable all", "Roll back"])("returns focus to local rules when %s disappears", async (label) => {
  const updates = refetchable({ data: current }, { data: {
    ...current, rules: current.rules.map((r) => ({ ...r, disabled: true })), can_rollback: false,
  } });
  rules.mockImplementation(updates.useList);
  confirm.mockImplementation(async () => updates.arrive());
  const user = userEvent.setup();
  await renderWithRouter(<LocalRules />);
  await user.click(button(label));
  await user.click(button("Preview changes"));
  await user.click(button("Confirm and save"));
  expect(screen.queryByRole("button", { name: label })).toBeNull();
  expect(screen.getByRole("heading", { name: "Local rules" })).toHaveFocus();
  await user.tab();
  expect(button("Reload rules")).toHaveFocus();
});

it.each([
  [401, "Sign in"], [500, "server error"], [502, "server error"],
  [413, "too large"], [429, "Too many previews"], [503, "Try again later"],
] as const)("keeps the editor available after %i", async (status, message) => {
  propose.mockRejectedValueOnce(new ApiError(status, {}));
  await newRule();
  expect(screen.getByRole("alert")).toHaveTextContent(message);
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue(rule.yaml);
});

it.each([
  [false, false, "Your role"], [true, false, "turned off"],
] as const)("shows previews without saves (role %s, server %s)", async (allowed, can_save, message) => {
  can.mockReturnValue(allowed);
  rules.mockReturnValue({ data: { ...current, can_save } });
  const user = userEvent.setup();
  await renderWithRouter(<LocalRules />);
  expect(screen.queryByRole("button", { name: "New rule" })).toBeNull();
  expect(can).toHaveBeenCalledWith("POST", "/local-rules/confirm");
  await user.click(button("Preview rollback"));
  await user.click(button("Preview changes"));
  expect(screen.getByRole("dialog")).toHaveTextContent(message);
  expect(screen.queryByText("Confirm and save")).toBeNull();
});

it("shows diagnostics beside the last valid state", async () => {
  const recovery = "Correct the administrator rules, then reload or restart the server.";
  rules.mockReturnValue({ data: { ...current, diagnostics: [{ ...list.diagnostics[0], recovery }] } });
  await renderWithRouter(<LocalRules />);
  expect(screen.getByRole("alert")).toHaveTextContent(recovery);
  expect(screen.getByText(/last valid rules/)).toBeVisible();
  await userEvent.click(screen.getByText(/local-hifi/, { selector: "summary" }));
  expect(screen.getByText(/Sample Hi-Fi/)).toBeVisible();
});

it("shows host suggestions separately from weaker matches", async () => {
  host.mockReturnValue({ data: lookup[0] });
  await renderWithRouter(<LocalRules hostId={lookup[0].matches[0].subject.host_id} />);
  expect(screen.getByText(lookup[0].identity.hardware.suggestions[0]!.label)).toBeVisible();
  await userEvent.click(screen.getByText("All matches (2)"));
  expect(screen.getByText(/Sample Hi-Fi · private/)).toBeVisible();
});

it("keeps a saved product visible when a different rule matches", async () => {
  const { after } = preview.target;
  const hardware = {
    ...after.identity.hardware, state: "accepted", source: "operator", label: "Selected device",
    suggestions: [], suggestion_state: "empty",
  };
  propose.mockResolvedValueOnce({ ...live(), target: {
    ...preview.target, after: { ...after, identity: { ...after.identity, hardware } },
  } });
  const user = await newRule();
  expect(dialog().getByText("Selected device")).toBeVisible();
  expect(dialog().getByText(/Accepted · operator/)).toBeVisible();
  await user.click(dialog().getByText("All matches (1)"));
  expect(dialog().getByText(/Sample local-r9 · private/)).toBeVisible();
});

it("shows a conflict separately from both contributing matches", async () => {
  host.mockReturnValue({ data: lookup[2] });
  await renderWithRouter(<LocalRules hostId={lookup[2].matches[0].subject.host_id} />);
  expect(screen.getByText("Conflicting evidence")).toBeVisible();
  await userEvent.click(screen.getByText("All matches (2)"));
  expect(screen.getByText(/Sample Hi-Fi · private/)).toBeVisible();
});

it("shows loading and read failures", async () => {
  rules.mockReturnValue({ isLoading: true });
  const { container } = await renderWithRouter(<LocalRules />);
  expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
  rules.mockReturnValue({ error: new ApiError(503, {}), refetch: reload });
  await renderWithRouter(<LocalRules />);
  expect(screen.getByRole("alert")).toHaveTextContent(/Check the local rules directory/);
  await userEvent.click(button("Reload rules"));
  expect(reload).toHaveBeenCalledOnce();
});

it("shows an empty list without unavailable bulk actions", async () => {
  rules.mockReturnValue({ data: { ...current, rules: [], can_rollback: false } });
  await renderWithRouter(<LocalRules />);
  expect(screen.getByText("No local rules yet.")).toBeVisible();
  expect(screen.queryByText("Disable all")).toBeNull();
  expect(screen.queryByText("Roll back")).toBeNull();
});

it("sends just one preview for two submissions before React renders", async () => {
  await renderWithRouter(<LocalRules />);
  await userEvent.click(button("Roll back"));
  const previewButton = button("Preview changes");
  await act(async () => {
    previewButton.click();
    previewButton.click();
  });
  expect(propose).toHaveBeenCalledOnce();
});

it("confirms just once for two clicks before React renders", async () => {
  await newRule();
  const save = button("Confirm and save");
  await act(async () => {
    save.click();
    save.click();
  });
  expect(confirm).toHaveBeenCalledOnce();
});

it("removes the preview heading when a new revision invalidates it", async () => {
  const update = refetchable({ data: current }, { data: { ...current, revision: "changed" } });
  rules.mockImplementation(update.useList);
  await newRule();
  expect(dialog().getByRole("heading", { level: 2 })).toHaveTextContent("· Preview");
  update.arrive();
  expect(dialog().getByRole("alert")).toHaveTextContent("rules changed");
  expect(dialog().getByRole("heading", { level: 2 })).not.toHaveTextContent("· Preview");
});

it.each(["401", "user change"])("discards the open rule editor on %s", async (event) => {
  markSignedIn();
  const user = userEvent.setup();
  await renderWithRouter(<ProductsPage />, { path: "/products" });
  await user.click(button("Local rules"));
  await user.click(button("New rule"));
  fireEvent.change(screen.getByLabelText(/^Rule YAML/), { target: { value: rule.yaml } });
  if (event === "401") act(() => markAuthRequired());
  act(() => markSignedIn());
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(button("Local rules")).toHaveAttribute("aria-expanded", "false");
  await user.click(button("Local rules"));
  await user.click(button("New rule"));
  expect(screen.getByLabelText(/^Rule YAML/)).toHaveValue("");
});

it("edits a model table as text and sends structured rows in the preview", async () => {
  const user = userEvent.setup();
  const table = modelPreview.changes[0].after;
  rules.mockReturnValue({ data: { ...current, rules: [table] } });
  await renderWithRouter(<LocalRules />);
  await user.click(button("Edit as text local-aster"));
  const text = dialog().getByLabelText(/^Rule YAML/);
  expect(text).toHaveValue(JSON.stringify({ model_table: table.model_table }, null, 2));
  fireEvent.change(text, { target: { value: '{"model_table":' } });
  await user.click(button("Preview changes"));
  expect(dialog().getByRole("alert")).toHaveTextContent("Check the model table JSON");
  expect(propose).not.toHaveBeenCalled();
  const draft = { ...table.model_table, rows: [{ code: "r3", model: "Aster R3" }] };
  fireEvent.change(text, { target: { value: JSON.stringify({ model_table: draft }) } });
  await user.click(button("Preview changes"));
  expect(propose).toHaveBeenCalledWith({ action: "upsert", revision, rule: { id: table.id, model_table: draft } });
});
