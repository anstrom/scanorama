import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../../test/api";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { createTestQueryClient, renderWithRouter } from "../../test/utils";
import { DeviceAddresses } from "./device-addresses";
import { LinkedHosts } from "./linked-hosts";
import type { HostResponse } from "./types";

vi.mock("../../api/client", () => import("../../test/api"));

const addresses = ["192.0.2.1", "198.51.100.1", "203.0.113.1"].map((ip_address, i) => ({
  ip_address, id: String(i), status: "up", ports: [{ port: 80 + i, protocol: "tcp", service: "http" }],
}));
const host = { ...addresses[0], addresses } as HostResponse;

/** Another list on the page that loads once and then never finishes reloading. */
const slowList = vi.fn();
function SlowList() {
  useQuery({ queryKey: ["slow"], queryFn: slowList });
  return null;
}

async function show(canEdit = true) {
  return renderWithRouter(
    <QueryClientProvider client={createTestQueryClient()}>
      <SlowList />
      <DeviceAddresses host={host} canEdit={canEdit} />
    </QueryClientProvider>, { path: "/hosts" },
  );
}

describe("Device addresses", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    slowList.mockReset().mockResolvedValue([]);
    vi.mocked(api.POST).mockResolvedValue({ data: { host_id: "0" }, response: new Response() } as never);
  });

  it("shows each address with its own ports and no edit controls for readers", async () => {
    await show(false);
    for (const [i, address] of addresses.entries()) {
      expect(screen.getByText(address.ip_address).parentElement).toHaveTextContent(`${80 + i}/tcp http`);
    }
    expect(screen.queryByRole("button", { name: /Join|Separate/ })).toBeNull();
  });

  it("separates the selected member", async () => {
    const user = userEvent.setup();
    await show();
    await user.click(screen.getAllByRole("button", { name: "Separate" })[1]);
    expect(screen.getByText(/won't join this address automatically/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Confirm separation" }));
    expect(api.POST).toHaveBeenCalledWith("/hosts/1/separate", { body: { all: false } });
  });

  it("explains how to rejoin after separating all addresses", async () => {
    await show();
    await userEvent.click(screen.getByRole("button", { name: "Separate all" }));
    expect(screen.getByText(/won't join these addresses automatically/)).toBeInTheDocument();
  });

  it("joins another host from search", async () => {
    const user = userEvent.setup();
    vi.mocked(api.GET).mockResolvedValue({
      data: { data: [{ id: "4", ip_address: "192.0.2.4" }] }, response: new Response(),
    } as never);
    await show();
    await user.click(screen.getByRole("button", { name: "Join" }));
    await user.type(screen.getByRole("searchbox"), "4");
    await user.click(await screen.findByRole("button", { name: "Join" }));
    await user.click(screen.getByRole("button", { name: "Confirm join" }));
    await waitFor(() => expect(api.POST).toHaveBeenCalledWith("/hosts/join", { body: { host_ids: ["0", "4"] } }));
  });

  it("closes the box after a join while other lists still reload", async () => {
    const user = userEvent.setup();
    const answer = (data: object[]) => ({ data: { data }, response: new Response() }) as never;
    vi.mocked(api.GET).mockResolvedValue(answer([{ id: "4", ip_address: "192.0.2.4" }]));
    await show();
    await user.click(screen.getByRole("button", { name: "Join" }));
    await user.type(screen.getByRole("searchbox"), "4");
    await user.click(await screen.findByRole("button", { name: "Join" }));
    // The reload no longer finds the address, which takes its row away.
    vi.mocked(api.GET).mockResolvedValue(answer([]));
    slowList.mockReturnValue(new Promise(() => {}));
    await user.click(screen.getByRole("button", { name: "Confirm join" }));
    await waitFor(() => expect(screen.queryByRole("searchbox")).toBeNull());
    expect(screen.getByText("Addresses joined.")).toBeInTheDocument();
    expect(screen.queryByText("No other addresses found.")).toBeNull();
  });
});

describe("Escape in the host panel", () => {
  const closePanel = vi.fn();
  function Panel() {
    return <div {...useDialogDismiss(closePanel, { trapFocus: false })} role="dialog">
      <LinkedHosts joinFrom="0" hosts={[{ id: "4", ip_address: "192.0.2.4", display_name: "Lab" }]} />
      <DeviceAddresses host={{ ...host, addresses: [] }} canEdit />
    </div>;
  }
  async function open() {
    vi.clearAllMocks();
    vi.mocked(api.GET).mockResolvedValue({
      data: { data: [{ id: "5", ip_address: "192.0.2.5" }] }, response: new Response(),
    } as never);
    await renderWithRouter(
      <QueryClientProvider client={createTestQueryClient()}><Panel /></QueryClientProvider>, { path: "/hosts" });
    return userEvent.setup();
  }
  const joins = () => screen.getAllByRole("button", { name: "Join" });

  it("closes the question, then the join box, then the panel", async () => {
    const user = await open();
    await user.click(joins()[1]);
    expect(screen.getByRole("searchbox")).toHaveFocus();
    await user.keyboard("5");
    await waitFor(() => expect(joins()).toHaveLength(2));
    await user.click(joins()[1]);

    await user.keyboard("{Escape}");
    expect(screen.queryByText(/Join these addresses/)).toBeNull();
    expect(screen.getByRole("searchbox")).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(joins()[1]).toHaveFocus();
    expect(closePanel).not.toHaveBeenCalled();
    await user.keyboard("{Escape}");
    expect(closePanel).toHaveBeenCalledOnce();
  });

  it("closes only the box after a click on its text", async () => {
    const user = await open();
    await user.click(joins()[1]);
    await user.keyboard("5");
    await user.click(await screen.findByText("192.0.2.5"));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(closePanel).not.toHaveBeenCalled();
  });

  it("asks about a suggested address outside the clipped list", async () => {
    const user = await open();
    await user.click(joins()[0]);
    const question = screen.getByText(/Join 192.0.2.4 with this address as one device/);
    // jsdom has no layout: what cut the question off is the list's limited height.
    expect(question.closest(".max-h-16")).toBeNull();
    await user.keyboard("{Escape}");
    expect(joins()[0]).toHaveFocus();
    expect(closePanel).not.toHaveBeenCalled();
    await user.click(joins()[0]);
    await user.click(screen.getByRole("button", { name: "Confirm join" }));
    expect(api.POST).toHaveBeenCalledWith("/hosts/join", { body: { host_ids: ["0", "4"] } });
  });
});
