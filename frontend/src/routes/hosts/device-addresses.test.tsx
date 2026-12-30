import { QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../../api/client";
import { createTestQueryClient, renderWithRouter } from "../../test/utils";
import { DeviceAddresses } from "./device-addresses";
import type { HostResponse } from "./types";

vi.mock("../../api/client", () => ({ api: { GET: vi.fn(), POST: vi.fn() } }));

const addresses = ["192.0.2.1", "198.51.100.1", "203.0.113.1"].map((ip_address, i) => ({
  ip_address, id: String(i), status: "up", ports: [{ port: 80 + i, protocol: "tcp", service: "http" }],
}));
const host = { ...addresses[0], addresses } as HostResponse;

async function show(canEdit = true) {
  return renderWithRouter(
    <QueryClientProvider client={createTestQueryClient()}>
      <DeviceAddresses host={host} canEdit={canEdit} />
    </QueryClientProvider>, { path: "/hosts" },
  );
}

describe("Device addresses", () => {
  beforeEach(() => {
    vi.clearAllMocks();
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
    expect(api.POST).toHaveBeenCalledWith("/hosts/{id}/separate", {
      params: { path: { id: "1" } }, body: { all: false },
    });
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
});
