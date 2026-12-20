import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { DeviceDetailPage } from "./devices";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";

// ── Mock hooks ────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-devices", () => ({
  useDevice: vi.fn(),
  useDeviceAssignments: vi.fn(),
  useDeleteDevice: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDetachHost: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useUpdateDevice: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

import { useDevice, useDeviceAssignments } from "../api/hooks/use-devices";
const mockUseDevice = vi.mocked(useDevice);

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockDevice = {
  id: "d1",
  name: "Lab Pi",
  notes: "Raspberry Pi 4 in the lab",
  created_at: "2024-01-01T00:00:00Z",
  updated_at: "2024-06-01T00:00:00Z",
  known_macs: [
    { id: "m1", mac_address: "AA:BB:CC:DD:EE:FF", first_seen: "2024-01-01T00:00:00Z", last_seen: "2024-06-01T00:00:00Z" },
  ],
  known_names: [
    { id: "n1", name: "lab-pi.local", source: "mdns", first_seen: "2024-01-01T00:00:00Z", last_seen: "2024-06-01T00:00:00Z" },
  ],
  hosts: [
    { id: "h1", ip_address: "192.168.1.50", hostname: "lab-pi", status: "up", mac_address: undefined, os_family: "Linux", vendor: "Raspberry Pi Foundation", first_seen: "2024-01-01T00:00:00Z", last_seen: "2024-06-01T00:00:00Z", device_type: "iot" as const, device_type_source: "inferred" as const },
  ],
};

function setupDefaultMocks() {
  vi.mocked(useDeviceAssignments).mockReturnValue({
    data: { data: [], pagination: { total_pages: 0 } }, isLoading: false, isError: false,
  } as unknown as ReturnType<typeof useDeviceAssignments>);
  mockUseDevice.mockReturnValue({
    data: mockDevice,
    isLoading: false,
    isError: false,
  } as ReturnType<typeof useDevice>);
}

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("DeviceDetailPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    setupDefaultMocks();
  });

  it("distinguishes attached addresses with a legacy prefix", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    const masked = { ...mockDevice.hosts[0], id: "h2", ip_address: "", stored_ip: "192.168.1.50/24" };
    mockUseDevice.mockReturnValue({
      data: { ...mockDevice, hosts: [...mockDevice.hosts, masked] },
      isLoading: false,
      isError: false,
    } as ReturnType<typeof useDevice>);
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("192.168.1.50/24")).toBeInTheDocument();
    for (const ip of ["192.168.1.50", "192.168.1.50/24"]) {
      expect(screen.getByRole("button", { name: "Detach " + ip })).toBeInTheDocument();
    }
  });

  it("shows loading skeleton while data is fetching", () => {
    mockUseDevice.mockReturnValue({
      data: undefined,
      isLoading: true,
      isError: false,
    } as ReturnType<typeof useDevice>);

    render(<DeviceDetailPage id="d1" />);
    expect(document.querySelector(".animate-pulse")).not.toBeNull();
  });

  it("shows error state when the device fails to load", () => {
    mockUseDevice.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as ReturnType<typeof useDevice>);

    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("Failed to load device.")).toBeInTheDocument();
  });

  it("renders device name, notes, and meta in the happy path", () => {
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Lab Pi");
    expect(screen.getByText("Raspberry Pi 4 in the lab")).toBeInTheDocument();
  });

  it("renders known MAC addresses", () => {
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("AA:BB:CC:DD:EE:FF")).toBeInTheDocument();
  });

  it("renders known names with source badge", () => {
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("lab-pi.local")).toBeInTheDocument();
    expect(screen.getByText("mDNS")).toBeInTheDocument();
  });

  it("loads assignments only on demand and closes history on a device change", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<DeviceDetailPage id="d1" />);
    const button = () => screen.getByRole("button", { name: "IP assignment history" });
    expect(useDeviceAssignments).not.toHaveBeenCalled();
    await user.click(button());
    expect(useDeviceAssignments).toHaveBeenCalledWith("d1", 1);
    expect(screen.getByText("No IP assignments recorded.")).toBeInTheDocument();
    rerender(<DeviceDetailPage id="d2" />);
    expect(button()).toHaveAttribute("aria-expanded", "false");
    await user.click(button());
    expect(useDeviceAssignments).toHaveBeenLastCalledWith("d2", 1);
  });

  it("renders attached host IP and hostname", () => {
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("192.168.1.50")).toBeInTheDocument();
    expect(screen.getByText("lab-pi")).toBeInTheDocument();
  });

  it("labels attached hosts and the device with their device type", () => {
    render(<DeviceDetailPage id="d1" />);
    // One badge on the device header, one on the attached host row.
    const badges = document.querySelectorAll("[data-device-type='iot']");
    expect(badges).toHaveLength(2);
    expect(screen.getAllByText("IoT")).toHaveLength(2);
  });

  it("labels a device without classified hosts as Unknown", () => {
    mockUseDevice.mockReturnValue({
      data: { ...mockDevice, hosts: [] },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDevice>);
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("Unknown")).toBeInTheDocument();
  });

  it("shows empty states when lists are empty", () => {
    mockUseDevice.mockReturnValue({
      data: { ...mockDevice, known_macs: [], known_names: [], hosts: [] },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDevice>);

    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("No MACs recorded.")).toBeInTheDocument();
    expect(screen.getByText("No names recorded.")).toBeInTheDocument();
    expect(screen.getByText("No hosts attached.")).toBeInTheDocument();
  });

  it("shows delete confirm when Delete device is clicked", async () => {
    const user = userEvent.setup();
    render(<DeviceDetailPage id="d1" />);

    await user.click(screen.getByText("Delete device"));
    expect(screen.getByText("Delete this device?")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /confirm/i })).toBeInTheDocument();
  });

  it("hides delete confirm when Cancel is clicked", async () => {
    const user = userEvent.setup();
    render(<DeviceDetailPage id="d1" />);

    await user.click(screen.getByText("Delete device"));
    await user.click(screen.getByRole("button", { name: /cancel/i }));
    expect(screen.queryByText("Delete this device?")).not.toBeInTheDocument();
  });

  it("opens rename modal when Rename device button is clicked", async () => {
    const user = userEvent.setup();
    render(<DeviceDetailPage id="d1" />);

    await user.click(screen.getByRole("button", { name: "Rename device" }));
    expect(screen.getByRole("dialog", { name: "Rename device" })).toBeInTheDocument();
  });

  it("calls onClose when the close button is clicked", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(<DeviceDetailPage id="d1" onClose={onClose} />);

    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalledOnce();
  });
});

describe("DeviceDetailPage — roles", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    setupDefaultMocks();
  });

  it.each(["readonly", "operator"] as const)(
    "shows a %s no device write controls",
    (role) => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
      render(<DeviceDetailPage id="d1" />);
      expect(screen.getByText("192.168.1.50")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Rename device" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Detach 192.168.1.50" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /delete device/i })).not.toBeInTheDocument();
    },
  );

  it("shows an admin the device write controls", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByRole("button", { name: "Rename device" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Detach 192.168.1.50" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /delete device/i })).toBeInTheDocument();
  });
});
