import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { DeviceDetailPage } from "./devices";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { renderWithRouter } from "../test/utils";

// ── Mock hooks ────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-devices", () => ({
  useDevice: vi.fn(),
  useDeviceAssignments: vi.fn(),
  useDevices: vi.fn(),
  useCorrectDeviceAddress: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeviceObservations: vi.fn(),
  useDeviceServiceHistory: vi.fn(),
  useDeleteDevice: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDetachHost: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useUpdateDevice: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeviceMergePreview: vi.fn(() => ({ isLoading: true })),
  useMergeDevices: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../components/toast-provider", () => ({
  ToastProvider: ({ children }: { children: ReactNode }) => children,
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

import {
  useDevice, useDeviceAssignments, useDeviceObservations, useDeviceServiceHistory, useDevices, useUpdateDevice,
} from "../api/hooks/use-devices";
const update = vi.fn();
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
  update.mockReset();
  vi.mocked(useUpdateDevice).mockReturnValue({
    mutateAsync: update, isPending: false,
  } as unknown as ReturnType<typeof useUpdateDevice>);
  vi.mocked(useDeviceObservations).mockReturnValue({
    data: { data: [], pagination: { total_pages: 0 } }, isLoading: false, isError: false,
  } as unknown as ReturnType<typeof useDeviceObservations>);
  vi.mocked(useDeviceServiceHistory).mockReturnValue({
    data: { data: [], pagination: { total_pages: 0 } }, isLoading: false, isError: false,
  } as unknown as ReturnType<typeof useDeviceServiceHistory>);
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

  it("uses canonical IDs for history opened from an uppercase device URL", async () => {
    const user = userEvent.setup();
    const id = "aaaaaaaa-0000-4000-8000-000000000001";
    render(<DeviceDetailPage id={id.toUpperCase()} />);
    for (const name of ["IP assignment history", "Observation history", "Service history"]) {
      await user.click(screen.getByRole("button", { name }));
    }
    expect(useDeviceAssignments).toHaveBeenCalledWith(id, 1);
    expect(useDeviceObservations).toHaveBeenCalledWith(id, 1);
    expect(useDeviceServiceHistory).toHaveBeenCalledWith(id, 1);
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

  it("lets a read-only user open observations independently and resets on device change", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    const user = userEvent.setup();
    const { rerender } = render(<DeviceDetailPage id="d1" />);
    const toggle = () => screen.getByRole("button", { name: "Observation history" });
    expect(useDeviceObservations).not.toHaveBeenCalled();
    await user.click(toggle());
    expect(useDeviceObservations).toHaveBeenCalledWith("d1", 1);
    expect(useDeviceAssignments).not.toHaveBeenCalled();
    expect(screen.getByText("No observations recorded for this device.")).toBeInTheDocument();
    rerender(<DeviceDetailPage id="d2" />);
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle());
    expect(useDeviceObservations).toHaveBeenLastCalledWith("d2", 1);
  });

  it("opens service history on its own and resets it on device change", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<DeviceDetailPage id="d1" />);
    const toggle = () => screen.getByRole("button", { name: "Service history" });
    expect(useDeviceServiceHistory).not.toHaveBeenCalled();
    await user.click(toggle());
    expect(useDeviceServiceHistory).toHaveBeenCalledWith("d1", 1);
    expect(useDeviceObservations).not.toHaveBeenCalled();
    expect(screen.getByText("No open ports recorded for this device.")).toBeInTheDocument();
    rerender(<DeviceDetailPage id="d2" />);
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    await user.click(toggle());
    expect(useDeviceServiceHistory).toHaveBeenLastCalledWith("d2", 1);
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

  it("opens settings when Edit device button is clicked", async () => {
    const user = userEvent.setup();
    render(<DeviceDetailPage id="d1" />);

    await user.click(screen.getByRole("button", { name: "Edit device" }));
    expect(screen.getByRole("dialog", { name: "Edit device" })).toBeInTheDocument();
  });

  it("saves only changed device settings, including a tag still being typed", async () => {
    const user = userEvent.setup();
    render(<DeviceDetailPage id="d1" />);
    await user.click(screen.getByRole("button", { name: "Edit device" }));
    await user.type(screen.getByLabelText("Device tags"), "Lab{Enter}Mobile");
    await user.selectOptions(screen.getByRole("combobox", { name: "Device type" }), "router");
    await user.type(screen.getByLabelText("Type reason"), "Console");
    await user.selectOptions(screen.getByRole("combobox", { name: "OS family" }), "Linux");
    await user.type(screen.getByLabelText("OS name"), "Debian");
    await user.type(screen.getByLabelText("OS version"), "13");
    await user.type(screen.getByLabelText("OS reason"), "Image");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith({
      id: "d1",
      body: {
        tags: ["lab", "mobile"],
        manual_device_type: "router", manual_device_type_reason: "Console",
        manual_os_family: "Linux", manual_os_name: "Debian", manual_os_version: "13",
        manual_os_reason: "Image",
      },
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("keeps host badges independent and clears device settings with their reasons", async () => {
    const user = userEvent.setup();
    mockUseDevice.mockReturnValue({
      data: {
        ...mockDevice, tags: ["lab"], manual_device_type: "router", manual_device_type_reason: "Console",
        manual_os_family: "Linux", manual_os_name: "Debian", manual_os_version: "13", manual_os_reason: "Image",
      },
    } as unknown as ReturnType<typeof useDevice>);
    const { rerender } = render(<DeviceDetailPage id="d1" />);
    expect(screen.getByText("Router")).toBeInTheDocument();
    expect(screen.getByText("IoT")).toBeInTheDocument();
    expect(screen.getByText(/Type reason · Console/)).toBeInTheDocument();
    expect(screen.getByText(/Linux · Debian · 13/)).toBeInTheDocument();
    expect(screen.getByText(/OS reason · Image/)).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Device tags" })).toHaveTextContent("lab");
    await user.click(screen.getByRole("button", { name: "Edit device" }));
    await user.click(screen.getByRole("button", { name: 'Remove tag "lab"' }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Device type" }), "");
    await user.selectOptions(screen.getByRole("combobox", { name: "OS family" }), "");
    expect(screen.queryByLabelText("OS name")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Type reason")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith({
      id: "d1", body: { tags: [], manual_device_type: "unset", manual_os_family: "unset" },
    });
    setupDefaultMocks();
    rerender(<DeviceDetailPage id="d1" />);
    expect(screen.getAllByText("IoT")).toHaveLength(2);
  });

  it("keeps a failed edit open and lets the reviewer discard it", async () => {
    const user = userEvent.setup();
    update.mockRejectedValueOnce(new Error("Cannot save device"));
    render(<DeviceDetailPage id="d1" />);
    await user.click(screen.getByRole("button", { name: "Edit device" }));
    await user.type(screen.getByLabelText("Name"), " 2");
    await user.clear(screen.getByLabelText("Notes"));
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith({ id: "d1", body: { name: "Lab Pi 2", notes: "" } });
    expect(screen.getByRole("alert")).toHaveTextContent("Cannot save device");
    expect(screen.getByLabelText("Name")).toHaveValue("Lab Pi 2");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(update).toHaveBeenCalledOnce();
  });

  it("blocks stale edits after the device is refreshed", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<DeviceDetailPage id="d1" />);
    await user.click(screen.getByRole("button", { name: "Edit device" }));
    await user.clear(screen.getByLabelText("Notes"));
    mockUseDevice.mockReturnValue({
      data: { ...mockDevice, updated_at: "2025-01-01T00:00:00Z" },
    } as ReturnType<typeof useDevice>);
    rerender(<DeviceDetailPage id="d1" />);
    expect(screen.getByRole("alert")).toHaveTextContent("This device changed");
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(update).not.toHaveBeenCalled();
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
      expect(screen.queryByRole("button", { name: "Edit device" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Detach 192.168.1.50" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /delete device/i })).not.toBeInTheDocument();
    },
  );

  it("shows an admin the device write controls", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<DeviceDetailPage id="d1" />);
    expect(screen.getByRole("button", { name: "Edit device" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Detach 192.168.1.50" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /delete device/i })).toBeInTheDocument();
  });
});

describe("DeviceDetailPage — merged devices", () => {
  const successor = "bbbbbbbb-0000-4000-8000-000000000002";

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    setupDefaultMocks();
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
  });

  function withDevice(fields: Record<string, unknown>) {
    mockUseDevice.mockReturnValue({
      data: { ...mockDevice, ...fields },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDevice>);
  }

  it("shows an absorbed device read-only with a link to its successor", async () => {
    const user = userEvent.setup();
    withDevice({ merged_into_device_id: successor.toUpperCase() });
    vi.mocked(useDeviceAssignments).mockReturnValue({
      data: {
        data: [{
          id: "a1", host_id: "h1", host_available: true, ip_address: "192.0.2.10", identity_revision: 0,
        }],
        pagination: { total_pages: 1 },
      },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDeviceAssignments>);
    await renderWithRouter(<DeviceDetailPage id="d1" />);

    const notice = screen.getByRole("note", { name: "Merged device" });
    expect(notice).toHaveTextContent("This device was merged into");
    expect(screen.getByRole("link", { name: successor })).toHaveAttribute("href", `/devices/${successor}`);
    expect(screen.queryByRole("button", { name: "Edit device" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Merge device" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Detach 192.168.1.50" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /delete device/i })).not.toBeInTheDocument();

    // The record and its history stay readable.
    expect(screen.getByText("AA:BB:CC:DD:EE:FF")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.50")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "IP assignment history" }));
    expect(screen.getByText("192.0.2.10")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Correct/ })).not.toBeInTheDocument();
  });

  it("keeps edits but hides Delete on a device holding merged history", async () => {
    withDevice({ holds_merged_history: true });
    await renderWithRouter(<DeviceDetailPage id="d1" />);
    expect(screen.queryByRole("note", { name: "Merged device" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Edit device" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Detach 192.168.1.50" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /delete device/i })).not.toBeInTheDocument();
    expect(screen.getByText(/holds history merged from other devices/)).toBeInTheDocument();
  });

  it("does not explain the missing Delete to sessions that could not delete anyway", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    withDevice({ holds_merged_history: true });
    await renderWithRouter(<DeviceDetailPage id="d1" />);
    expect(screen.queryByText(/holds history merged/)).not.toBeInTheDocument();
  });

  it("offers Delete when the merge fields are absent", async () => {
    withDevice({ merged_into_device_id: null, holds_merged_history: false });
    await renderWithRouter(<DeviceDetailPage id="d1" />);
    expect(screen.getByRole("button", { name: /delete device/i })).toBeInTheDocument();
    expect(screen.queryByRole("note")).not.toBeInTheDocument();
  });
});

describe("DeviceDetailPage — merge", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    setupDefaultMocks();
    vi.mocked(useDevices).mockReturnValue({
      data: [{ id: "d1", name: "Lab Pi" }, { id: "d2", name: "Spare Pi" }],
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDevices>);
  });

  it("opens the merge review with this device as the source", async () => {
    const user = userEvent.setup();
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    await renderWithRouter(<DeviceDetailPage id="D1" />);
    await user.click(screen.getByRole("button", { name: "Merge device" }));
    const dialog = screen.getByRole("dialog", { name: "Merge devices" });
    expect(dialog).toHaveTextContent("Merge this device into another");
    // The current device is not offered as its own counterpart.
    expect(screen.getByRole("radio", { name: /Spare Pi/ })).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: /Lab Pi/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close merge" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("does not offer a merge to a read-only session", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    await renderWithRouter(<DeviceDetailPage id="d1" />);
    expect(screen.queryByRole("button", { name: "Merge device" })).not.toBeInTheDocument();
  });
});
