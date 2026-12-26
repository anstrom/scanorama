import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { AddNetworkModal } from "./add-network-modal";

// ── Mocks ─────────────────────────────────────────────────────────────────────

const mockToastSuccess = vi.fn();
const mockToastError = vi.fn();
vi.mock("./toast-provider", () => ({
  useToast: () => ({
    toast: { success: mockToastSuccess, error: mockToastError },
  }),
}));

vi.mock("../api/hooks/use-networks", () => ({
  useCreateNetwork: vi.fn(),
}));

import { useCreateNetwork } from "../api/hooks/use-networks";

const mockUseCreateNetwork = vi.mocked(useCreateNetwork);

function mockCreate(result: unknown) {
  const mutateAsync = vi
    .fn()
    .mockImplementation(() =>
      result instanceof Error
        ? Promise.reject(result)
        : Promise.resolve(result),
    );
  mockUseCreateNetwork.mockReturnValue({
    mutateAsync,
    isPending: false,
  } as unknown as ReturnType<typeof useCreateNetwork>);
  return mutateAsync;
}

async function submit(cidr: string) {
  const user = userEvent.setup();
  render(<AddNetworkModal onClose={vi.fn()} />);
  await user.type(screen.getByLabelText("Name"), "Lab");
  await user.type(screen.getByLabelText("CIDR block"), cidr);
  await user.click(screen.getByRole("button", { name: "Add network" }));
}

beforeEach(() => {
  vi.clearAllMocks();
});

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("AddNetworkModal", () => {
  it("toasts plainly when the server stores the CIDR as sent", async () => {
    const mutateAsync = mockCreate({ id: "net-1", cidr: "10.0.0.0/24" });

    await submit("10.0.0.0/24");

    await waitFor(() =>
      expect(mockToastSuccess).toHaveBeenCalledWith("Network created"),
    );
    expect(mutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({ name: "Lab", cidr: "10.0.0.0/24" }),
    );
  });

  // #1281: the server stores 10.123.0.5/24 as 10.123.0.0/24.
  it("names the stored CIDR when the server normalized it", async () => {
    mockCreate({ id: "net-1", cidr: "10.123.0.0/24" });

    await submit("10.123.0.5/24");

    await waitFor(() =>
      expect(mockToastSuccess).toHaveBeenCalledWith(
        "Network created as 10.123.0.0/24",
      ),
    );
  });

  it("sends the gateway IP when one is given", async () => {
    const mutateAsync = mockCreate({ id: "net-1", cidr: "192.168.0.0/24" });
    const user = userEvent.setup();
    render(<AddNetworkModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Name"), "Lab");
    await user.type(screen.getByLabelText("CIDR block"), "192.168.0.0/24");
    await user.type(screen.getByLabelText(/gateway ip/i), " 10.0.0.1 ");
    await user.click(screen.getByRole("button", { name: "Add network" }));

    await waitFor(() =>
      expect(mutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({ gateway_ip: "10.0.0.1" }),
      ),
    );
  });

  it("leaves the gateway IP out when none is given", async () => {
    const mutateAsync = mockCreate({ id: "net-1", cidr: "10.0.0.0/24" });

    await submit("10.0.0.0/24");

    await waitFor(() => expect(mutateAsync).toHaveBeenCalled());
    expect(mutateAsync.mock.calls[0][0]).not.toHaveProperty(
      "gateway_ip",
      expect.anything(),
    );
  });

  it("rejects a gateway IP that is a hostname", async () => {
    const mutateAsync = mockCreate({ id: "net-1", cidr: "10.0.0.0/24" });
    const user = userEvent.setup();
    render(<AddNetworkModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Name"), "Lab");
    await user.type(screen.getByLabelText("CIDR block"), "10.0.0.0/24");
    await user.type(screen.getByLabelText(/gateway ip/i), "router");
    await user.click(screen.getByRole("button", { name: "Add network" }));

    expect(screen.getByRole("alert")).toHaveTextContent(
      /gateway ip must be an ip address/i,
    );
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("shows the server's error when creation fails", async () => {
    mockCreate(new Error('cidr "10.0.0.5/32" is a single host, not a network'));

    await submit("10.0.0.5/32");

    await waitFor(() =>
      expect(mockToastError).toHaveBeenCalledWith(
        'cidr "10.0.0.5/32" is a single host, not a network',
      ),
    );
    expect(mockToastSuccess).not.toHaveBeenCalled();
  });

  // #1282: networks take the same method names as discovery jobs.
  it("offers every discovery method", () => {
    mockCreate({ id: "net-1" });
    render(<AddNetworkModal onClose={vi.fn()} />);

    const select = screen.getByLabelText("Select discovery method");
    expect(select).toHaveValue("ping");
    const values = Array.from(
      select.querySelectorAll("option"),
      (o) => o.value,
    );
    expect(values).toEqual(["ping", "tcp", "arp", "icmp", "dns"]);
  });

  it("posts the picked discovery method", async () => {
    const mutateAsync = mockCreate({ id: "net-1" });
    const user = userEvent.setup();
    render(<AddNetworkModal onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "Lab");
    await user.type(screen.getByLabelText("CIDR block"), "10.0.0.0/24");
    await user.selectOptions(
      screen.getByLabelText("Select discovery method"),
      "dns",
    );
    await user.click(screen.getByRole("button", { name: "Add network" }));

    await waitFor(() =>
      expect(mutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "Lab",
          cidr: "10.0.0.0/24",
          discovery_method: "dns",
        }),
      ),
    );
    expect(mockToastSuccess).toHaveBeenCalled();
  });
});
