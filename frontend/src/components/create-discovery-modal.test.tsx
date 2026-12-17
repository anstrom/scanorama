import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { CreateDiscoveryModal } from "./create-discovery-modal";

// ── Mocks ─────────────────────────────────────────────────────────────────────

import { useNetworks } from "../api/hooks/use-networks";
vi.mock("../api/hooks/use-networks", () => ({
  useNetworks: vi.fn(),
}));

const mockToastSuccess = vi.fn();
const mockToastError = vi.fn();
vi.mock("./toast-provider", () => ({
  useToast: () => ({
    toast: { success: mockToastSuccess, error: mockToastError },
  }),
}));

vi.mock("../api/hooks/use-discovery", () => ({
  useCreateDiscoveryJob: vi.fn(),
  useStartDiscovery: vi.fn(),
}));

import {
  useCreateDiscoveryJob,
  useStartDiscovery,
} from "../api/hooks/use-discovery";

const mockUseCreateDiscoveryJob = vi.mocked(useCreateDiscoveryJob);
const mockUseStartDiscovery = vi.mocked(useStartDiscovery);

let mockCreate: ReturnType<typeof vi.fn>;
let mockStart: ReturnType<typeof vi.fn>;

function setupDefaultMocks() {
  vi.mocked(useNetworks).mockReturnValue({
    data: { data: [{ id: "example", name: "Example", cidr: "192.0.2.0/24" }] },
  } as unknown as ReturnType<typeof useNetworks>);
  mockCreate = vi.fn().mockResolvedValue({ id: "job-1", method: "tcp" });
  mockStart = vi.fn().mockResolvedValue(undefined);
  mockUseCreateDiscoveryJob.mockReturnValue({
    mutateAsync: mockCreate,
    isPending: false,
  } as unknown as ReturnType<typeof useCreateDiscoveryJob>);
  mockUseStartDiscovery.mockReturnValue({
    mutateAsync: mockStart,
    isPending: false,
  } as unknown as ReturnType<typeof useStartDiscovery>);
}

beforeEach(() => {
  vi.clearAllMocks();
  setupDefaultMocks();
});

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("CreateDiscoveryModal", () => {
  it("keeps manual entry available while saved networks load", async () => {
    vi.mocked(useNetworks).mockReturnValue({ isLoading: true } as ReturnType<typeof useNetworks>);
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);
    expect(screen.getByLabelText("Saved network")).toBeDisabled();
    const target = screen.getByLabelText("Network / Target");
    await user.type(target, "192.0.2.0/24");
    expect(target).toHaveValue("192.0.2.0/24");
  });

  it("describes the picker failure and accepts a manual target", async () => {
    vi.mocked(useNetworks).mockReturnValue({ isError: true } as ReturnType<typeof useNetworks>);
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);
    expect(screen.getByLabelText("Saved network")).toHaveAccessibleDescription(
      "Saved networks unavailable. Enter a target manually.",
    );
    await user.type(screen.getByLabelText("Network / Target"), "192.0.2.0/24");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ networks: ["192.0.2.0/24"] }));
    expect(mockCreate.mock.calls[0][0]).not.toHaveProperty("network_id", expect.anything());
  });

  // #1377: a discovery of a saved network is linked to it.
  it("sends the saved network's id with its CIDR", async () => {
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);
    await user.selectOptions(screen.getByLabelText("Saved network"), "example");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(mockCreate).toHaveBeenCalledWith(
      expect.objectContaining({ networks: ["192.0.2.0/24"], network_id: "example" }),
    );
  });

  it("clears stale manual input and preserves the start setting when switching networks", async () => {
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);
    const source = screen.getByLabelText("Saved network");
    const target = screen.getByLabelText("Network / Target");
    await user.click(screen.getByLabelText(/start immediately/i));
    await user.type(target, "manual");
    await user.selectOptions(source, "example");
    expect(target).toHaveValue("192.0.2.0/24");
    expect(target).toHaveAttribute("readonly");
    await user.selectOptions(source, "");
    expect(target).toHaveValue("");
    await user.selectOptions(source, "example");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ networks: ["192.0.2.0/24"] }));
    expect(mockStart).not.toHaveBeenCalled();
  });

  it("selects the 101st saved network without submitting a stale target", async () => {
    const user = userEvent.setup();
    const networks = Array.from({ length: 101 }, (_, i) => ({
      id: String(i + 1), name: `Network ${i + 1}`, cidr: `10.0.${i}.0/24`,
    }));
    vi.mocked(useNetworks).mockImplementation(({ page = 1, page_size = 100 } = {}) => ({
      data: {
        data: networks.slice((page - 1) * page_size, page * page_size),
        pagination: { total_pages: Math.ceil(networks.length / page_size) },
      },
    }) as unknown as ReturnType<typeof useNetworks>);
    render(<CreateDiscoveryModal onClose={vi.fn()} />);
    const source = screen.getByLabelText("Saved network");
    await user.selectOptions(source, "1");
    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockCreate).not.toHaveBeenCalled();
    expect(screen.getByLabelText("Network / Target")).toHaveValue("");
    expect(screen.getByText("Page 2 of 2")).toBeVisible();
    await user.selectOptions(source, "101");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(mockCreate).toHaveBeenCalledWith(expect.objectContaining({ networks: ["10.0.100.0/24"] }));
  });

  // #1282: discovery jobs use the same method names as networks.
  it("offers every discovery method and defaults to tcp", () => {
    render(<CreateDiscoveryModal onClose={vi.fn()} />);

    const select = screen.getByLabelText("Select discovery method");
    expect(select).toHaveValue("tcp");
    const values = Array.from(
      select.querySelectorAll("option"),
      (o) => o.value,
    );
    expect(values).toEqual(["ping", "tcp", "arp", "icmp", "dns"]);
  });

  it("posts the default method tcp and starts the job", async () => {
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Network / Target"), "10.0.0.0/24");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockCreate).toHaveBeenCalledWith(
        expect.objectContaining({ networks: ["10.0.0.0/24"], method: "tcp" }),
      ),
    );
    expect(mockStart).toHaveBeenCalledWith("job-1");
    expect(mockToastSuccess).toHaveBeenCalledWith("Discovery job created");
  });

  it("posts the method the user picks", async () => {
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Network / Target"), "10.0.0.0/24");
    await user.selectOptions(
      screen.getByLabelText("Select discovery method"),
      "dns",
    );
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockCreate).toHaveBeenCalledWith(
        expect.objectContaining({ method: "dns" }),
      ),
    );
  });

  it("shows the server's error when creation fails", async () => {
    mockCreate.mockRejectedValueOnce(
      new Error(
        'invalid method "udp": must be one of ping, tcp, arp, icmp, dns',
      ),
    );
    const user = userEvent.setup();
    render(<CreateDiscoveryModal onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Network / Target"), "10.0.0.0/24");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockToastError).toHaveBeenCalledWith(
        'invalid method "udp": must be one of ping, tcp, arp, icmp, dns',
      ),
    );
  });
});
