import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { EditNetworkModal } from "./edit-network-modal";

// ── Mocks ─────────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-networks", () => ({
  useUpdateNetwork: vi.fn(),
}));

import { useUpdateNetwork } from "../api/hooks/use-networks";

const mockUseUpdateNetwork = vi.mocked(useUpdateNetwork);

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockNetwork = {
  id: "net-1",
  name: "Office LAN",
  cidr: "192.168.1.0/24",
  description: "Main office network",
  discovery_method: "ping",
  scan_enabled: true,
  is_active: true,
};

function setupDefaultMocks() {
  mockUseUpdateNetwork.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue({ ...mockNetwork }),
    isPending: false,
  } as unknown as ReturnType<typeof useUpdateNetwork>);
}

beforeEach(() => {
  vi.clearAllMocks();
  setupDefaultMocks();
});

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("EditNetworkModal", () => {
  it("renders the dialog with the Edit Network heading", () => {
    render(
      <EditNetworkModal
        network={mockNetwork}
        onClose={vi.fn()}
      />,
    );
    expect(
      screen.getByRole("heading", { name: "Edit Network" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("pre-populates the name and CIDR fields from the network prop", () => {
    render(
      <EditNetworkModal
        network={mockNetwork}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByLabelText("Name")).toHaveValue("Office LAN");
    expect(screen.getByLabelText("CIDR block")).toHaveValue("192.168.1.0/24");
  });

  it("shows a validation error when CIDR is invalid", async () => {
    const user = userEvent.setup();
    render(
      <EditNetworkModal
        network={mockNetwork}
        onClose={vi.fn()}
      />,
    );

    const cidrInput = screen.getByLabelText("CIDR block");
    await user.clear(cidrInput);
    await user.type(cidrInput, "not-valid-cidr");
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    expect(
      screen.getByText(/CIDR block must be in valid notation/i),
    ).toBeInTheDocument();
  });

  it("calls mutateAsync with correct networkId and body on valid submit", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn().mockResolvedValue({ ...mockNetwork });
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);

    render(
      <EditNetworkModal
        network={mockNetwork}
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: /save changes/i }));

    await waitFor(() => {
      expect(mockMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          networkId: "net-1",
          body: expect.objectContaining({
            name: "Office LAN",
            cidr: "192.168.1.0/24",
          }),
        }),
      );
    });
  });

  // #1282: networks take the same method names as discovery jobs.
  it("offers every discovery method and keeps a network's dns method", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn().mockResolvedValue({ ...mockNetwork });
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);

    render(
      <EditNetworkModal
        network={{ ...mockNetwork, discovery_method: "dns" }}
        onClose={vi.fn()}
      />,
    );

    const select = screen.getByLabelText("Select discovery method");
    expect(select).toHaveValue("dns");
    const values = Array.from(
      select.querySelectorAll("option"),
      (o) => o.value,
    );
    expect(values).toEqual(["ping", "tcp", "arp", "icmp", "dns"]);

    await user.click(screen.getByRole("button", { name: /save changes/i }));
    await waitFor(() => {
      expect(mockMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({ discovery_method: "dns" }),
        }),
      );
    });
  });

  it("pre-fills the gateway IP and sends a changed one", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn().mockResolvedValue({ ...mockNetwork });
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);

    render(
      <EditNetworkModal
        network={{ ...mockNetwork, gateway_ip: "10.0.0.1" }}
        onClose={vi.fn()}
      />,
    );

    const gateway = screen.getByLabelText(/gateway ip/i);
    expect(gateway).toHaveValue("10.0.0.1");
    await user.clear(gateway);
    await user.type(gateway, "192.168.1.1");
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    await waitFor(() => {
      expect(mockMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({ gateway_ip: "192.168.1.1" }),
        }),
      );
    });
  });

  it("sends an empty gateway IP to clear it", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn().mockResolvedValue({ ...mockNetwork });
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);

    render(
      <EditNetworkModal
        network={{ ...mockNetwork, gateway_ip: "10.0.0.1" }}
        onClose={vi.fn()}
      />,
    );

    await user.clear(screen.getByLabelText(/gateway ip/i));
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    await waitFor(() => {
      expect(mockMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({ gateway_ip: "" }),
        }),
      );
    });
  });

  it("sends an empty description to clear it", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn().mockResolvedValue({ ...mockNetwork });
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);
    render(<EditNetworkModal network={mockNetwork} onClose={vi.fn()} />);

    await user.clear(screen.getByLabelText(/Description/));
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    await waitFor(() => {
      expect(mockMutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({ description: "" }),
        }),
      );
    });
  });

  it("rejects a gateway IP that is a range", async () => {
    const user = userEvent.setup();
    const mockMutateAsync = vi.fn();
    mockUseUpdateNetwork.mockReturnValue({
      mutateAsync: mockMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateNetwork>);

    render(<EditNetworkModal network={mockNetwork} onClose={vi.fn()} />);

    await user.type(screen.getByLabelText(/gateway ip/i), "10.0.0.0/24");
    await user.click(screen.getByRole("button", { name: /save changes/i }));

    expect(screen.getByRole("alert")).toHaveTextContent(
      /gateway ip must be an ip address/i,
    );
    expect(mockMutateAsync).not.toHaveBeenCalled();
  });

  it("calls onClose when the Cancel button is clicked", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(<EditNetworkModal network={mockNetwork} onClose={onClose} />);

    await user.click(screen.getByRole("button", { name: "Cancel" }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
