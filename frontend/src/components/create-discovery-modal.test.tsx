import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { CreateDiscoveryModal } from "./create-discovery-modal";

// ── Mocks ─────────────────────────────────────────────────────────────────────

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

    await user.type(screen.getByLabelText(/network/i), "10.0.0.0/24");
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

    await user.type(screen.getByLabelText(/network/i), "10.0.0.0/24");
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

    await user.type(screen.getByLabelText(/network/i), "10.0.0.0/24");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(mockToastError).toHaveBeenCalledWith(
        'invalid method "udp": must be one of ping, tcp, arp, icmp, dns',
      ),
    );
  });
});
