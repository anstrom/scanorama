import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { api } from "../test/api";
import { list, details } from "../test/fixtures/catalog.json";
import { createQueryWrapper, deferred, renderWithRouter } from "../test/utils";
import { markSignedIn, resetAuthForTests } from "../lib/auth";
import { ProductsPage } from "./products";

vi.mock("../api/hooks/use-local-rules", () => ({ useLocalRules: () => ({}) }));
vi.mock("../api/client", () => import("../test/api"));
const get = vi.mocked(api.GET);
const ok = (data: unknown) => ({ data, error: undefined, response: new Response() });
const unavailable = () => ({
  data: undefined, error: { message: "Unavailable" }, response: new Response(null, { status: 503 }),
});

beforeEach(() => {
  vi.resetAllMocks();
  resetAuthForTests();
  markSignedIn();
});

it.each(["catalog", "product details"] as const)("keeps keyboard focus when retrying %s", async (view) => {
  const isCatalog = view === "catalog";
  const path = isCatalog ? "/catalog/products" : `/catalog/products/${details[0].product.id}`;
  const again = deferred<ReturnType<typeof unavailable>>();
  const success = deferred<ReturnType<typeof ok>>();
  const attempts = [Promise.resolve(unavailable()), again.promise, success.promise];
  get.mockImplementation(async (request) => {
    if (request === path) return attempts.shift()!;
    return ok(request === "/catalog/products" ? list : { [details[0].product.id]: 1 });
  });

  const user = userEvent.setup();
  const { Wrapper } = createQueryWrapper();
  await renderWithRouter(<Wrapper><ProductsPage /></Wrapper>, { path: "/products" });
  if (!isCatalog) await user.click(await screen.findByRole("button", { name: "iPhone 6" }));
  const destination = isCatalog
    ? screen.getByRole("table", { name: "Product catalog" })
    : within(screen.getByRole("dialog")).getByRole("heading");

  const retry = async () => {
    const button = await screen.findByRole("button", { name: `Retry ${view}` });
    button.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(button).not.toBeInTheDocument());
    expect(destination).toHaveFocus();
  };
  await retry();
  again.resolve(unavailable());
  await screen.findByRole("alert");
  expect(destination).toHaveFocus();

  await retry();
  success.resolve(ok(isCatalog ? list : details[0]));
  if (isCatalog) await screen.findByRole("button", { name: "iPhone 6" });
  else await within(screen.getByRole("dialog")).findByRole("heading", { name: "iPhone 6" });
  expect(destination).toHaveFocus();
});
