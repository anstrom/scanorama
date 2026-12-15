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

let mockCreate: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  mockCreate = vi.fn().mockResolvedValue({ id: "net-1" });
  mockUseCreateNetwork.mockReturnValue({
    mutateAsync: mockCreate,
    isPending: false,
  } as unknown as ReturnType<typeof useCreateNetwork>);
});

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("AddNetworkModal discovery methods", () => {
  // #1282: networks take the same method names as discovery jobs.
  it("offers every discovery method", () => {
    render(<AddNetworkModal onClose={vi.fn()} />);

    const select = screen.getByLabelText("Select discovery method");
    expect(select).toHaveValue("ping");
    const values = Array.from(
      select.querySelectorAll("option"),
      (o) => o.value,
    );
    expect(values).toEqual(["ping", "tcp", "arp", "icmp", "dns"]);
  });

  it("posts the picked method", async () => {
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
      expect(mockCreate).toHaveBeenCalledWith(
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
