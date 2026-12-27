import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { createQueryWrapper, deferred, renderWithRouter } from "../test/utils";
import { NetworksPage } from "./networks";

const { get, post, put } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn() }));
vi.mock("../api/client", () => ({ api: { GET: get, POST: post, PUT: put } }));
vi.mock("../lib/permissions", () => ({ useCan: () => true }));
vi.mock("./networks/schedules-section", () => ({ SchedulesSection: () => null }));
vi.mock("./networks/discovery-section", () => ({ DiscoverySection: () => null }));
vi.mock("./networks/dns-zones-section", () => ({ DNSZonesSection: () => null }));

const ok = (data: unknown) => ({ data, response: new Response() });

beforeEach(() => vi.clearAllMocks());

it("keeps a disabled network open in the panel and does not enable it on edit", async () => {
  const network = { id: "lab", name: "Lab", cidr: "192.0.2.0/24", is_active: true, scan_enabled: true };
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

it("notifies for a network with no suggestions and waits for a fresh result on each click", async () => {
  const network = { id: "lab", name: "Lab", cidr: "192.0.2.0/24", is_active: true, scan_enabled: true };
  const failedRequest = deferred<{
    error: { message: string };
    response: Response;
  }>();
  const suggestions = vi.fn()
    .mockResolvedValueOnce(ok({ total_hosts: 3, well_known: { count: 3 } }))
    .mockImplementationOnce(() => failedRequest.promise)
    .mockResolvedValueOnce(ok({ total_hosts: 3, no_os_info: { count: 1, action: "os_detection" } }));
  get.mockImplementation(async (path: string, options: unknown) => {
    switch (path) {
      case "/networks":
        return ok({ data: [network], pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 } });
      case "/networks/{networkId}":
        return ok(network);
      case "/smart-scan/suggestions":
        return suggestions(options);
      default:
        return ok({ data: [] });
    }
  });

  const { Wrapper } = createQueryWrapper();
  await renderWithRouter(<Wrapper><NetworksPage /></Wrapper>, { path: "/networks" });
  const user = userEvent.setup();
  await user.click((await screen.findByText("Lab")).closest("tr")!);
  const panel = screen.getByRole("dialog", { name: "Network details" });
  const button = within(panel).getByRole("button", { name: "Smart Scan" });
  const notifications = within(screen.getByLabelText("Notifications"));
  expect(suggestions).not.toHaveBeenCalled();

  await user.click(button);

  expect(suggestions).toHaveBeenCalledExactlyOnceWith({ params: { query: { network_cidr: network.cidr } } });
  expect(await notifications.findByRole("alert")).toHaveTextContent("No Smart Scan suggestions for this network.");
  expect(screen.queryByRole("dialog", { name: "Smart Scan batch preview" })).not.toBeInTheDocument();
  expect(panel).toBeInTheDocument();
  expect(button).toHaveFocus();
  expect(post).not.toHaveBeenCalled();
  await user.click(notifications.getByRole("button", { name: "Dismiss notification" }));

  await user.click(button);
  expect(button).toHaveAttribute("aria-busy", "true");
  expect(notifications.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Smart Scan batch preview" })).not.toBeInTheDocument();
  await act(async () => failedRequest.resolve({
    error: { message: "Could not load network suggestions" },
    response: new Response(null, { status: 500 }),
  }));

  expect(await notifications.findByRole("alert")).toHaveTextContent("Could not load network suggestions");
  expect(notifications.queryByText("No Smart Scan suggestions for this network.")).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Smart Scan batch preview" })).not.toBeInTheDocument();
  expect(button).toHaveFocus();

  await user.click(button);
  const preview = await screen.findByRole("dialog", { name: "Smart Scan batch preview" });
  expect(within(preview).getByRole("button", { name: "Run Smart Scan" })).toBeEnabled();
  expect(preview).toHaveFocus();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(button).toHaveFocus());
  expect(preview).not.toBeInTheDocument();
  expect(suggestions).toHaveBeenCalledTimes(3);
  expect(post).not.toHaveBeenCalled();
});
