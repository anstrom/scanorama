import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { createQueryWrapper, renderWithRouter } from "../test/utils";
import { NetworksPage } from "./networks";

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn() }));
vi.mock("../api/client", () => ({ api: { GET: get, POST: post, PUT: put } }));
vi.mock("../lib/permissions", () => ({ useCan: () => true }));
vi.mock("./networks/schedules-section", () => ({ SchedulesSection: () => null }));
vi.mock("./networks/discovery-section", () => ({ DiscoverySection: () => null }));
vi.mock("./networks/dns-zones-section", () => ({ DNSZonesSection: () => null }));

it("keeps a disabled network open in the panel and does not enable it on edit", async () => {
  const network = { id: "lab", name: "Lab", cidr: "192.0.2.0/24", is_active: true, scan_enabled: true };
  const ok = (data: unknown) => ({ data, response: new Response() });
  get.mockImplementation(async (path: string) => {
    switch (path) {
      case "/networks": {
        const rows = network.is_active ? [{ ...network }] : [];
        return ok({ data: rows, pagination: { page: 1, page_size: 25, total_items: rows.length, total_pages: 1 } });
      }
      case "/networks/{networkId}":
        return ok({ ...network });
      default:
        return ok({ data: [] });
    }
  });
  post.mockImplementation(async (path: string) => {
    if (path !== "/networks/{networkId}/disable") throw new Error(`Unexpected POST ${path}`);
    network.is_active = false;
    return ok({ ...network });
  });
  put.mockImplementation(async (_path: string, { body }: { body: { is_active?: boolean } }) => {
    network.is_active = body.is_active ?? network.is_active;
    return ok({ ...network });
  });

  const { Wrapper } = createQueryWrapper();
  await renderWithRouter(<Wrapper><NetworksPage /></Wrapper>, { path: "/networks" });
  const user = userEvent.setup();
  await user.click((await screen.findByText("Lab")).closest("tr")!);
  const panel = within(screen.getByRole("dialog", { name: /network details/i }));
  await user.click(panel.getByRole("button", { name: "Disable" }));
  expect(await panel.findByRole("button", { name: "Enable" })).toBeInTheDocument();
  expect(panel.getByText("inactive")).toBeInTheDocument();
  await user.click(panel.getByRole("button", { name: "Edit" }));
  const editor = within(screen.getByRole("dialog", { name: /edit network/i }));
  await user.click(editor.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(put).toHaveBeenCalled());
  expect(put.mock.lastCall?.[1].body).not.toHaveProperty("is_active");
  expect(network.is_active).toBe(false);
});
