import { QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import list from "../../../../test/fixtures/localrules/list.json";
import preview from "../../../../test/fixtures/localrules/model-table-preview.json";
import { api } from "../../test/api";
import { createTestQueryClient, renderWithRouter } from "../../test/utils";
import { markSignedIn, resetAuthForTests } from "../../lib/auth";
import { ProductsPage } from "../products";

vi.mock("../../api/client", () => import("../../test/api"));
const { can } = vi.hoisted(() => ({ can: vi.fn() }));
vi.mock("../../lib/permissions", () => ({ useCan: can }));

const response = { headers: new Headers(), status: 200 };
const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response });
const fail = (status: number, error: object) => Promise.resolve({ data: undefined, error, response: { ...response, status } });

const aster = preview.changes[0].after;
const birch = { source: "bundled", version: "1", product: { id: "birch-hub", kind: "hardware", name: "Birch hub", vendor: "Birch Labs" } };
const rules = { ...list, can_save: true, products: [...list.products, birch] };
const product = (id: string, name: string, vendor: string, fields: object = {}) => ({
  id, name, vendor, kind: "hardware", source: "bundled", aliases: [], models: [], lifecycle: { mapped: false }, ...fields,
});
const modelId = `local-aster-model-${"0123456789abcdef".repeat(2)}`;
const local = [
  product("local-aster", "Aster readers", "Aster Works", { source: "private" }),
  product(modelId, "Aster R2", "Aster Works", { source: "private", parent: "local-aster", model: "Aster R2" }),
];

function serve(rulesAnswer: object = rules, products = [product("birch-hub", "Birch hub", "Birch Labs")]) {
  api.GET.mockImplementation((path) => {
    if (path === "/local-rules") return ok(rulesAnswer);
    if (path === "/catalog/products") return ok({ revision: "r", products });
    if (path === "/catalog/product-counts") return ok({});
    const found = products.find((p) => path === `/catalog/products/${p.id}`);
    return found ? ok({ product: found, recognition: [], rules: [], structured_rules: [] }) : fail(404, {});
  });
}

function setupDefaultMocks() {
  vi.resetAllMocks();
  resetAuthForTests();
  markSignedIn();
  can.mockReturnValue(true);
  serve();
  api.POST.mockImplementation((path) => ok(path.endsWith("confirm") ? { revision: "next" } : preview));
}
beforeEach(setupDefaultMocks);

const button = (name: string | RegExp) => screen.getByRole("button", { name });
const dialog = (name: string) => within(screen.getByRole("dialog", { name }));
const field = (name: string | RegExp) => screen.getByLabelText(name);
const fill = (name: string | RegExp, value: string) => fireEvent.change(field(name), { target: { value } });

async function openPage() {
  const user = userEvent.setup();
  await renderWithRouter(
    <QueryClientProvider client={createTestQueryClient()}><ProductsPage /></QueryClientProvider>, { path: "/products" });
  return user;
}

async function addMaker(label = "Add a maker") {
  const user = await openPage();
  await user.click(await screen.findByRole("button", { name: label }));
  return user;
}

function fillAster() {
  fill("Maker", "Aster Works");
  fill("Product family", "Aster readers");
  fill("Example network name", "aster-r2b");
  fill("Code in the example", "r2b");
  fill("Codes and models", "r1\tAster R1\r\n\r\nr2b\tAster R2");
}

it("previews the hosts, then saves the maker", async () => {
  const user = await addMaker();
  expect(dialog("Add a maker").getByText(/only suggests these products/)).toBeVisible();
  fillAster();
  expect(screen.getByRole("status")).toHaveTextContent("start with “aster-”, followed by a code of letters and digits");
  expect(within(screen.getByRole("region", { name: "Codes and models as read" })).getAllByRole("row")[2]).toHaveTextContent("3r2bAster R2");
  await user.type(field("Network adapter maker (optional)"), "Aster Works");
  await user.click(button("Preview changes"));
  expect(api.POST).toHaveBeenCalledWith("/local-rules/preview", { body: {
    revision: list.revision, action: "upsert", rule: { id: "local-aster-works-aster-readers", model_table: {
      vendor: "Aster Works", family: "Aster readers", input: "network_name", adapter_brand: "Aster Works",
      pattern: "^aster-(?P<code>[a-z0-9]+)$", rows: [{ code: "r1", model: "Aster R1" }, { code: "r2b", model: "Aster R2" }],
    } },
  } });
  const hosts = await screen.findByRole("region", { name: "What these hosts show" });
  expect(within(hosts).getAllByRole("row")[1]).toHaveTextContent("192.0.2.7NothingAster R2");
  expect(screen.getByText("1 of 7 hosts affected")).toBeVisible();
  // Counts of zero and the rule behind the maker stay out of the way.
  expect(screen.queryByText(/Hosts with new candidates|user-set device type/)).toBeNull();
  expect(screen.getByText("After · Enabled")).not.toBeVisible();
  await user.click(screen.getByText(/^Local rule local-/));
  expect(screen.getByText("After · Enabled")).toBeVisible();
  await user.click(button("Confirm and save"));
  expect(api.POST).toHaveBeenLastCalledWith("/local-rules/confirm", { body: { handle: preview.handle } });
  expect(await screen.findByText("Maker saved.")).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(button("Add a maker")).toHaveFocus();
});

it("keeps the main button beside Cancel, outside the part that scrolls", async () => {
  const user = await addMaker();
  const actions = button("Cancel").parentElement;
  expect(button("Preview changes").parentElement).toBe(actions);
  expect(actions?.closest(".overflow-y-auto")).toBeNull();
  fillAster();
  await user.click(button("Preview changes"));
  expect((await screen.findByRole("button", { name: "Confirm and save" })).parentElement).toBe(button("Cancel").parentElement);
});

it("keeps the form when going back from the preview", async () => {
  const user = await addMaker();
  fillAster();
  await user.click(button("Preview changes"));
  await user.click(await screen.findByRole("button", { name: "Back to changes" }));
  expect(field("Product family")).toHaveValue("Aster readers");
  expect(field("Codes and models")).toHaveValue("r1\tAster R1\n\nr2b\tAster R2");
});

it("adds models to a bundled family by its ID", async () => {
  const user = await addMaker();
  fillAster();
  fill("Maker", "Birch Labs");
  expect(document.querySelector("datalist option[value='Birch hub']")).toBeInTheDocument();
  fill("Product family", "birch hub");
  expect(field("Product family")).toHaveAccessibleDescription(/already knows this family/);
  await user.click(button("Preview changes"));
  const { rule } = api.POST.mock.calls[0][1].body;
  expect(rule.model_table).toMatchObject({ family_id: "birch-hub" });
  expect(rule.model_table).not.toHaveProperty("family");
  expect(rule.model_table).not.toHaveProperty("vendor");
});

it("moves to the first problem without asking the server", async () => {
  const user = await addMaker();
  await user.click(button("Preview changes"));
  expect(field("Maker")).toHaveFocus();
  expect(field("Maker")).toBeInvalid();
  expect(field("Maker")).toHaveAccessibleDescription("Enter the maker.");
  fillAster();
  fill("Codes and models", "r1; Aster R1\n\nR1; Aster R2");
  await user.click(button("Preview changes"));
  const text = field("Codes and models") as HTMLTextAreaElement;
  expect(text).toHaveFocus();
  expect(text.value.slice(text.selectionStart, text.selectionEnd)).toBe("R1; Aster R2");
  expect(text).toHaveAccessibleDescription(/Line 3: “R1” is already on line 1/);
  expect(api.POST).not.toHaveBeenCalled();
});

it("shows a problem once typing stops, only in fields that were used", async () => {
  await addMaker();
  fill("Codes and models", "r1; Aster R1\nr2");
  expect(screen.queryByRole("alert")).toBeNull();
  await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Line 2: Enter a model"));
  expect(field("Maker")).toBeValid();
});

it("shows the server's problem at its line until the list changes", async () => {
  const message = "this model name or ID conflicts with a product";
  api.POST.mockReturnValueOnce(fail(400, { message: `row 2: ${message}`, rule_error: { row: 2, field: "model", message } }));
  const user = await addMaker();
  fillAster();
  await user.click(button("Preview changes"));
  await waitFor(() => expect(field("Codes and models")).toHaveFocus());
  expect(screen.getByRole("alert")).toHaveTextContent("Line 3: This model name or ID conflicts with a product.");
  fill("Codes and models", "r1; Aster R1");
  expect(screen.queryByRole("alert")).toBeNull();
});

it("opens the details for a problem there, and shows other server errors on top", async () => {
  api.POST.mockReturnValueOnce(fail(400, { rule_error: { field: "source", message: "use an HTTPS URL for the source" } }))
    .mockReturnValueOnce(fail(400, { message: "a name already belongs to another product" }));
  const user = await addMaker();
  fillAster();
  await user.click(button("Preview changes"));
  await waitFor(() => expect(field("Web address of the list (optional)")).toHaveFocus());
  expect(screen.getByText("More details").closest("details")).toHaveAttribute("open");
  await user.click(button("Preview changes"));
  expect(await screen.findByText("a name already belongs to another product")).toBeVisible();
});

it.each([[false, "Your role"], [true, "turned off"]])("previews without saving (role %s)", async (allowed, notice) => {
  can.mockReturnValue(allowed);
  serve({ ...rules, can_save: false });
  const user = await addMaker("Preview a new maker");
  expect(dialog("Preview a new maker").getByText(new RegExp(notice))).toBeVisible();
  fillAster();
  await user.click(button("Preview changes"));
  await screen.findByText("1 of 7 hosts affected");
  expect(screen.queryByText("Confirm and save")).toBeNull();
});

it("offers the form where a search finds nothing", async () => {
  const user = await openPage();
  await user.type(await screen.findByLabelText("Search products"), "aster");
  await user.click(await within(screen.getByRole("table")).findByRole("button", { name: "Add a maker" }));
  expect(screen.getByRole("dialog", { name: "Add a maker" })).toBeVisible();
});

it("doesn't offer the form or read local rules without a sign-in", async () => {
  resetAuthForTests();
  await openPage();
  expect(await screen.findByText("1 maker, 1 product")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Add a maker" })).toBeNull();
  expect(api.GET).not.toHaveBeenCalledWith("/local-rules", expect.anything());
});

it.each([["Aster readers"], ["Aster R2"]])("edits and disables the maker from the panel of %s", async (name) => {
  serve({ ...rules, rules: [aster] }, local);
  const user = await openPage();
  await user.type(await screen.findByLabelText("Search products"), name);
  await user.click(await screen.findByRole("button", { name }));
  await user.click(await screen.findByRole("button", { name: "Edit maker" }));
  expect(field("Example network name")).toHaveValue("aster-r1");
  fill("License of the list (optional)", "CC0");
  await user.click(dialog("Edit maker").getByRole("button", { name: "Preview changes" }));
  expect(api.POST).toHaveBeenCalledWith("/local-rules/preview", { body: {
    revision: list.revision, action: "upsert",
    rule: { id: "local-aster", model_table: { ...aster.model_table, license: "CC0" } },
  } });
  await user.click(dialog("Edit maker").getByRole("button", { name: "Cancel" }));
  expect(button("Edit maker")).toHaveFocus();
  await user.click(button("Disable"));
  await user.click(button("Preview changes"));
  expect(api.POST).toHaveBeenLastCalledWith("/local-rules/preview", { body: {
    revision: list.revision, action: "disable", rule_id: "local-aster",
  } });
  serve({ ...rules, rules: [{ ...aster, disabled: true }] });
  await user.click(await screen.findByRole("button", { name: "Confirm and save" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.getByRole("table")).toHaveFocus();
});

it("opens a pattern that the example can't express as a pattern, and a disabled rule without its flag", async () => {
  const pattern = "^(?:aster|ast)-(?P<code>[a-z0-9]+)$";
  serve({ ...rules, rules: [{ ...aster, disabled: true, model_table: { ...aster.model_table, pattern } }] });
  const user = await openPage();
  await user.click(button("Local rules"));
  await user.click(await screen.findByRole("button", { name: "Edit local-aster" }));
  expect(field("Pattern")).toHaveValue(pattern);
  await user.click(button("Preview changes"));
  expect(api.POST.mock.calls[0][1].body.rule).toEqual({ id: "local-aster", model_table: { ...aster.model_table, pattern } });
});

it("switches between the example and the pattern", async () => {
  const user = await addMaker();
  fillAster();
  await user.click(button("Edit pattern"));
  expect(field("Pattern")).toHaveValue("^aster-(?P<code>[a-z0-9]+)$");
  expect(button("Use an example instead")).toHaveFocus();
  await user.click(button("Use an example instead"));
  expect(field("Example network name")).toHaveValue("aster-r2b");
});
