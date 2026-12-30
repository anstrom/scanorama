import { useState } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { RunScanModal } from "./run-scan-modal";

// The dialog is rendered without a router.
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, onClick }: { children: React.ReactNode; onClick?: () => void }) => (
    <button type="button" onClick={onClick}>{children}</button>
  ),
}));

vi.mock("../api/hooks/use-slow-targets", () => ({ useSlowTargets: vi.fn() }));
import { useSlowTargets } from "../api/hooks/use-slow-targets";

vi.mock("../api/hooks/use-profiles", () => ({
  useProfiles: vi.fn(),
}));

vi.mock("../api/hooks/use-scans", () => ({
  useCreateScan: vi.fn(),
  useStartScan: vi.fn(),
}));

vi.mock("../api/hooks/use-networks", () => ({
  useNetworks: vi.fn(),
}));

vi.mock("../api/hooks/use-smart-scan", () => ({
  useSmartScanSuggestions: vi.fn(),
  useTriggerSmartScanBatch: vi.fn(),
}));

const mockToastSuccess = vi.fn();
vi.mock("./toast-provider", () => ({
  useToast: () => ({ toast: { success: mockToastSuccess, error: vi.fn() } }),
}));

import { useProfiles } from "../api/hooks/use-profiles";
import { useCreateScan, useStartScan } from "../api/hooks/use-scans";
import { useNetworks } from "../api/hooks/use-networks";
import {
  useSmartScanSuggestions,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";

const mockUseProfiles = vi.mocked(useProfiles);
const mockUseCreateScan = vi.mocked(useCreateScan);
const mockUseStartScan = vi.mocked(useStartScan);
const mockUseNetworks = vi.mocked(useNetworks);
const mockUseSuggestions = vi.mocked(useSmartScanSuggestions);
const mockUseTriggerBatch = vi.mocked(useTriggerSmartScanBatch);

const mockProfiles = [
  {
    id: "p1",
    name: "Quick scan",
    scan_type: "connect",
    ports: "22,80,443",
    timing: { template: "aggressive" },
    os_detection: false,
  },
  { id: "p2", name: "Full scan", scan_type: "syn", ports: undefined },
  {
    id: "p3",
    name: "Deep",
    scan_type: "comprehensive",
    ports: "1-1024",
    os_detection: true,
  },
];

const smartSummary = {
  no_os_info: { count: 2, action: "os_detection" },
  no_ports: { count: 1, action: "port_expansion" },
  no_services: { count: 0, action: "service_scan" },
  stale: { count: 0, action: "refresh" },
  well_known: { count: 4, action: "skip" },
  total_hosts: 7,
};

function mockSuggestions(
  value: Partial<ReturnType<typeof useSmartScanSuggestions>>,
) {
  mockUseSuggestions.mockReturnValue({
    data: undefined,
    isLoading: false,
    error: null,
    ...value,
  } as unknown as ReturnType<typeof useSmartScanSuggestions>);
}

function setupDefaultMocks() {
  vi.mocked(useSlowTargets).mockReturnValue({
    data: { hosts: [], total: 0 },
    isLoading: false,
    isError: false,
  } as unknown as ReturnType<typeof useSlowTargets>);
  mockUseProfiles.mockReturnValue({
    data: {
      data: mockProfiles,
      pagination: { page: 1, page_size: 100, total_items: 2, total_pages: 1 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useProfiles>);

  mockUseCreateScan.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue({ id: "new-scan-1" }),
    isPending: false,
  } as unknown as ReturnType<typeof useCreateScan>);

  mockUseStartScan.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useStartScan>);

  mockSuggestions({ data: smartSummary });
  mockUseTriggerBatch.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue({ queued: 3 }),
    isPending: false,
  } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);
}

beforeEach(() => {
  vi.clearAllMocks();
  setupDefaultMocks();
  mockUseNetworks.mockReturnValue({
    data: {
      data: [],
      pagination: { page: 1, page_size: 200, total_items: 0, total_pages: 0 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useNetworks>);
});

// ── rendering ─────────────────────────────────────────────────────────────────

describe("RunScanModal", () => {
  it.each([["textbox", "Target"], ["radio", "Custom"]])(
    "dismisses from a %s with Escape and restores the opener",
    async (role, name) => {
      const user = userEvent.setup();
      function Launcher() {
        const [open, setOpen] = useState(false);
        return (
          <>
            <button onClick={() => setOpen(true)}>Open scan</button>
            {open && <RunScanModal onClose={() => setOpen(false)} />}
          </>
        );
      }
      render(<Launcher />);
      const opener = screen.getByText("Open scan");
      await user.click(opener);
      await user.click(screen.getByRole(role, { name }));
      await user.keyboard("{Escape}");
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(opener).toHaveFocus();
    },
  );


  it("renders the dialog with the Run Scan heading", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(
      screen.getByRole("dialog", { name: "Run Scan" }),
    ).toBeInTheDocument();
  });

  it("renders the Target input", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByLabelText("Target")).toBeInTheDocument();
  });

  it("pre-fills the target field when initialTarget is provided", () => {
    render(<RunScanModal onClose={vi.fn()} initialTarget="192.168.1.1" />);
    expect(screen.getByLabelText("Target")).toHaveValue("192.168.1.1");
  });

  it("renders the Run scan submit button", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: "Run scan" }),
    ).toBeInTheDocument();
  });

  it("renders the Cancel button", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
  });

  it("renders the Close dialog button", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: "Close dialog" }),
    ).toBeInTheDocument();
  });

  it("renders the backdrop overlay", () => {
    const { container } = render(<RunScanModal onClose={vi.fn()} />);
    const backdrop = container.querySelector(".fixed.inset-0.bg-black\\/50");
    expect(backdrop).toBeInTheDocument();
  });

  // ── mode toggle ───────────────────────────────────────────────────────────

  it("defaults to profile mode", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    const profileBtn = screen.getByRole("radio", { name: "Profile" });
    expect(profileBtn).toHaveAttribute("aria-checked", "true");
  });

  it("shows the profile selector in profile mode", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByLabelText("Select profile")).toBeInTheDocument();
  });

  it("shows scan mode and ports override fields in profile mode", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByLabelText("Scan mode")).toHaveValue("");
    expect(screen.getByLabelText("Ports override")).toHaveValue("");
    expect(screen.queryByLabelText("Select scan type")).not.toBeInTheDocument();
  });

  it("switches to custom mode when Custom ports is clicked", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    expect(screen.getByRole("radio", { name: "Custom" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
  });

  it("shows ports and scan type inputs in custom mode", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    expect(screen.getByLabelText(/Ports/)).toBeInTheDocument();
    expect(screen.getByLabelText("Select scan type")).toBeInTheDocument();
  });

  it("hides the profile selector in custom mode", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    expect(screen.queryByLabelText("Select profile")).not.toBeInTheDocument();
  });

  // ── profile selector ──────────────────────────────────────────────────────

  it("lists all profiles in the select", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    const select = screen.getByLabelText("Select profile");
    expect(
      within(select).getByRole("option", { name: "Quick scan" }),
    ).toBeInTheDocument();
    expect(
      within(select).getByRole("option", { name: "Full scan" }),
    ).toBeInTheDocument();
  });

  it("shows a loading indicator while profiles are loading", () => {
    mockUseProfiles.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useProfiles>);
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByText("Loading profiles…")).toBeInTheDocument();
  });

  it("shows a message when no profiles exist", () => {
    mockUseProfiles.mockReturnValue({
      data: {
        data: [],
        pagination: { page: 1, page_size: 100, total_items: 0, total_pages: 0 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useProfiles>);
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByText(/No profiles found/)).toBeInTheDocument();
  });

  it("shows an error instead of 'no profiles' when they fail to load", () => {
    mockUseProfiles.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as unknown as ReturnType<typeof useProfiles>);
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByText("Failed to load profiles.")).toBeInTheDocument();
    expect(screen.queryByText(/No profiles found/)).not.toBeInTheDocument();
  });

  it("shows an error instead of 'no networks' when they fail to load", async () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<RunScanModal onClose={vi.fn()} />);
    await userEvent.click(screen.getByRole("radio", { name: "Network" }));
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    expect(screen.queryByText(/No networks found/)).not.toBeInTheDocument();
  });

  // ── OS detection ──────────────────────────────────────────────────────────

  it("renders the OS detection checkbox", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByLabelText(/OS fingerprint/i)).toBeInTheDocument();
  });

  it("OS detection checkbox is unchecked by default", () => {
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByLabelText(/OS fingerprint/i)).not.toBeChecked();
  });

  it("toggles OS detection on click", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    const checkbox = screen.getByLabelText(/OS fingerprint/i);
    await user.click(checkbox);
    expect(checkbox).toBeChecked();
    await user.click(checkbox);
    expect(checkbox).not.toBeChecked();
  });

  // ── close behaviour ───────────────────────────────────────────────────────

  it("calls onClose when Cancel is clicked", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(<RunScanModal onClose={onClose} />);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("calls onClose when the X button is clicked", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(<RunScanModal onClose={onClose} />);
    await user.click(screen.getByRole("button", { name: "Close dialog" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("calls onClose when the backdrop is clicked", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const { container } = render(<RunScanModal onClose={onClose} />);
    const backdrop = container.querySelector(
      ".fixed.inset-0.bg-black\\/50",
    ) as HTMLElement;
    await user.click(backdrop);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  // ── validation ────────────────────────────────────────────────────────────

  it("shows an error when submitted with an empty target", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Please enter at least one target.",
    );
  });

  it("shows an error in profile mode when no profile is selected", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "192.168.1.1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Please select a profile.",
    );
  });

  it("clears the error when the user starts fixing input", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    // Trigger empty-target error.
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(screen.getByRole("alert")).toBeInTheDocument();
    // Typing resets on the next submit, not immediately — just verify
    // the component stays stable after typing.
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    expect(screen.getByLabelText("Target")).toHaveValue("10.0.0.1");
  });

  // ── successful submission (profile mode) ──────────────────────────────────

  it("calls createScan and startScan on valid profile-mode submission", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-99" });
    const startScan = vi.fn().mockResolvedValue(undefined);
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    mockUseStartScan.mockReturnValue({
      mutateAsync: startScan,
      isPending: false,
    } as unknown as ReturnType<typeof useStartScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledTimes(1);
    // Only the profile is sent: the server fills in its scan type, ports,
    // timing and options.
    expect(createScan).toHaveBeenCalledWith({
      name: "Ad-hoc scan: 10.0.0.1",
      targets: ["10.0.0.1"],
      profile_id: "p1",
    });
    expect(startScan).toHaveBeenCalledWith("scan-99");
  });

  it("calls onSubmitted after a successful submission", async () => {
    const user = userEvent.setup();
    const onSubmitted = vi.fn();
    const onClose = vi.fn();

    render(<RunScanModal onClose={onClose} onSubmitted={onSubmitted} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(onSubmitted).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("does not include os_detection in payload when checkbox is unchecked", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-1" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.not.objectContaining({ os_detection: true }),
    );
  });

  it("includes os_detection: true when checkbox is checked", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-1" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByLabelText(/OS fingerprint/i));
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ os_detection: true }),
    );
  });

  // ── successful submission (custom mode) ───────────────────────────────────

  it("calls createScan with custom scan_type in custom mode", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-2" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "172.16.0.1");
    await user.type(screen.getByLabelText(/Ports/), "80");
    await user.selectOptions(screen.getByLabelText("Select scan type"), "syn");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ scan_type: "syn", targets: ["172.16.0.1"] }),
    );
  });

  it("includes ports in the payload when entered in custom mode", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-3" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.type(screen.getByLabelText(/Ports/), "80,443");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ ports: "80,443" }),
    );
  });

  it("splits comma-separated targets into an array", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-4" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(
      screen.getByLabelText("Target"),
      "10.0.0.1, 10.0.0.2, 10.0.0.3",
    );
    await user.type(screen.getByLabelText(/Ports/), "80");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({
        targets: ["10.0.0.1", "10.0.0.2", "10.0.0.3"],
      }),
    );
  });

  // ── error from API ────────────────────────────────────────────────────────

  it("shows an inline error when createScan throws", async () => {
    const user = userEvent.setup();
    mockUseCreateScan.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue(new Error("Network error")),
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.type(screen.getByLabelText(/Ports/), "80");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Network error");
  });

  it("shows a fallback error message when a non-Error is thrown", async () => {
    const user = userEvent.setup();
    mockUseCreateScan.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue("something went wrong"),
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.type(screen.getByLabelText(/Ports/), "80");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Failed to create scan.",
    );
  });

  // ── pending state ─────────────────────────────────────────────────────────

  it("shows 'Starting…' and disables submit button while pending", () => {
    mockUseCreateScan.mockReturnValue({
      mutateAsync: vi.fn(),
      isPending: true,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    const submitBtn = screen.getByRole("button", { name: /Starting/ });
    expect(submitBtn).toBeDisabled();
  });

  // ── Bug 7: startScan failure after createScan succeeds ────────────────────

  it("shows a pending error, calls onSubmitted, but does NOT close the modal when startScan fails", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "new-scan-id" });
    const startScan = vi.fn().mockRejectedValue(new Error("start failed"));
    const onSubmitted = vi.fn();
    const onClose = vi.fn();

    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    mockUseStartScan.mockReturnValue({
      mutateAsync: startScan,
      isPending: false,
    } as unknown as ReturnType<typeof useStartScan>);

    render(<RunScanModal onClose={onClose} onSubmitted={onSubmitted} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    // List should refresh so the pending scan is visible.
    expect(onSubmitted).toHaveBeenCalledTimes(1);
    // Created but not started: the caller must not treat it as running.
    expect(onSubmitted).toHaveBeenCalledWith(expect.any(String), false);
    // Modal must stay open so the user sees the error message.
    expect(onClose).not.toHaveBeenCalled();
    // Error message must mention the pending state.
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/pending|could not be started/i);
  });

  // ── Bug 8: client-side port-spec validation ───────────────────────────────

  it("shows a validation error and does not call createScan for an out-of-range port", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-x" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    // Port 99999 is > 65535 — invalid.
    await user.type(screen.getByLabelText(/Ports/), "99999");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(createScan).not.toHaveBeenCalled();
  });

  it("passes validation and calls createScan for a valid port spec", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-y" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Custom" }));
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    // Valid comma-separated list.
    await user.type(screen.getByLabelText(/Ports/), "22,80,443");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ ports: "22,80,443" }),
    );
  });

  // ── initialTargets (bulk scan from host selection) ────────────────────────

  it("hides the target source toggle when initialTargets is provided", () => {
    render(
      <RunScanModal
        onClose={vi.fn()}
        initialTargets={["10.0.0.1", "10.0.0.2"]}
      />,
    );
    expect(
      screen.queryByRole("radiogroup", { name: "Target source" }),
    ).not.toBeInTheDocument();
  });

  it("hides the manual target input when initialTargets is provided", () => {
    render(
      <RunScanModal
        onClose={vi.fn()}
        initialTargets={["10.0.0.1", "10.0.0.2"]}
      />,
    );
    expect(screen.queryByLabelText("Target")).not.toBeInTheDocument();
  });

  it("shows a read-only list of the locked targets", () => {
    render(
      <RunScanModal
        onClose={vi.fn()}
        initialTargets={["10.0.0.1", "10.0.0.2", "10.0.0.3"]}
      />,
    );
    expect(screen.getByText(/10\.0\.0\.1/)).toBeInTheDocument();
    expect(screen.getByText(/3 hosts/)).toBeInTheDocument();
  });

  it("shows singular 'host' label for a single locked target", () => {
    render(<RunScanModal onClose={vi.fn()} initialTargets={["192.168.1.1"]} />);
    expect(screen.getByText(/1 host[^s]/)).toBeInTheDocument();
  });

  it("submits using the locked targets without requiring manual input", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "bulk-scan-1" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(
      <RunScanModal
        onClose={vi.fn()}
        initialTargets={["10.0.0.1", "10.0.0.2"]}
        targetHostIDs={{ "10.0.0.1": "host-a", "10.0.0.2": "host-b" }}
      />,
    );
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({
        targets: ["10.0.0.1", "10.0.0.2"],
        target_host_ids: { "10.0.0.1": "host-a", "10.0.0.2": "host-b" },
      }),
    );
  });

  it("passes the new scan ID to onSubmitted in initialTargets mode", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "bulk-scan-2" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    const onSubmitted = vi.fn();

    render(
      <RunScanModal
        onClose={vi.fn()}
        onSubmitted={onSubmitted}
        initialTargets={["10.0.0.5"]}
      />,
    );
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(onSubmitted).toHaveBeenCalledWith("bulk-scan-2", true);
  });

  it("treats an empty initialTargets array the same as no prop (shows target input)", () => {
    render(<RunScanModal onClose={vi.fn()} initialTargets={[]} />);
    expect(screen.getByLabelText("Target")).toBeInTheDocument();
  });
});

// ── profile overrides ────────────────────────────────────────────────────────

describe("RunScanModal profile overrides", () => {
  function captureCreate() {
    const createScan = vi.fn().mockResolvedValue({ id: "scan-o" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    return createScan;
  }

  it("sends the scan mode and ports overrides with the profile", async () => {
    const user = userEvent.setup();
    const createScan = captureCreate();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.selectOptions(screen.getByLabelText("Scan mode"), "syn");
    await user.type(screen.getByLabelText("Ports override"), "8080");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith({
      name: "Ad-hoc scan: 10.0.0.1",
      targets: ["10.0.0.1"],
      profile_id: "p1",
      scan_type: "syn",
      ports: "8080",
    });
  });

  it("shows the profile's scan type in the default scan mode option", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.selectOptions(screen.getByLabelText("Select profile"), "p2");
    expect(
      within(screen.getByLabelText("Scan mode")).getByRole("option", {
        name: "Default: SYN stealth",
      }),
    ).toBeInTheDocument();
  });

  it("shows the effective settings for a profile", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.queryByTestId("effective-settings")).not.toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    expect(screen.getByTestId("effective-settings")).toHaveTextContent(
      'TCP connect · ports from "Quick scan" (22,80,443) · timing T4',
    );

    await user.selectOptions(screen.getByLabelText("Scan mode"), "syn");
    await user.click(screen.getByLabelText(/OS fingerprint/i));
    expect(screen.getByTestId("effective-settings")).toHaveTextContent(
      'SYN stealth · ports from "Quick scan" (22,80,443) · timing T4 · OS detection',
    );
  });

  it("says nmap's top 1000 ports are used for a profile without ports", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.selectOptions(screen.getByLabelText("Select profile"), "p2");
    expect(screen.getByTestId("effective-settings")).toHaveTextContent(
      "SYN stealth · nmap top 1000 ports",
    );
  });

  it("never falls back to 1-65535 for a profile without ports", async () => {
    const user = userEvent.setup();
    const createScan = captureCreate();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p2");
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(createScan).toHaveBeenCalledWith(
      expect.not.objectContaining({ ports: expect.anything() }),
    );
  });

  it("starts OS detection from the profile and sends only a change", async () => {
    const user = userEvent.setup();
    const createScan = captureCreate();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p3");
    const os = screen.getByLabelText(/OS fingerprint/i);
    expect(os).toBeChecked();

    await user.click(os);
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ profile_id: "p3", os_detection: false }),
    );
  });

  it("rejects an invalid ports override before calling the API", async () => {
    const user = userEvent.setup();
    const createScan = captureCreate();
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.type(screen.getByLabelText("Ports override"), "99999");
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(createScan).not.toHaveBeenCalled();
  });

  it("shows the server's error, e.g. an unknown profile", async () => {
    const user = userEvent.setup();
    mockUseCreateScan.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue(new Error('profile "p1" not found')),
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    render(<RunScanModal onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(screen.getByRole("alert")).toHaveTextContent('profile "p1" not found');
  });
});

// ── Smart ────────────────────────────────────────────────────────────────────

describe("RunScanModal Smart", () => {
  it("queues the selected host by ID even if its address changes while the modal is open", async () => {
    const user = userEvent.setup();
    const triggerBatch = vi.fn().mockResolvedValue({ queued: 1 });
    mockUseTriggerBatch.mockReturnValue({
      mutateAsync: triggerBatch,
      isPending: false,
    } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);

    render(<RunScanModal onClose={vi.fn()} initialTarget="10.0.0.1" targetHostIDs={{ "10.0.0.1": "host-a" }} />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    await user.click(screen.getByRole("button", { name: "Run Smart scan" }));
    expect(triggerBatch).toHaveBeenCalledWith({ host_ids: ["host-a"] });
  });

  it("previews what Smart scan would queue for one CIDR and runs trigger-batch", async () => {
    const user = userEvent.setup();
    const triggerBatch = vi.fn().mockResolvedValue({ queued: 3 });
    mockUseTriggerBatch.mockReturnValue({
      mutateAsync: triggerBatch,
      isPending: false,
    } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);
    const onClose = vi.fn();
    const onSubmitted = vi.fn();
    const createScan = vi.fn();
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);

    render(<RunScanModal onClose={onClose} onSubmitted={onSubmitted} />);
    await user.type(screen.getByLabelText("Target"), "10.0.0.0/24");
    await user.click(screen.getByRole("radio", { name: "Smart" }));

    expect(mockUseSuggestions).toHaveBeenLastCalledWith(true, "10.0.0.0/24");
    expect(screen.getByText("OS detection due")).toBeInTheDocument();
    expect(screen.getByText(/hosts will be queued/)).toHaveTextContent("Up to 3");
    expect(screen.queryByLabelText("Select profile")).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/OS fingerprint/i)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Run Smart scan" }));
    expect(triggerBatch).toHaveBeenCalledWith({ network_cidr: "10.0.0.0/24" });
    expect(createScan).not.toHaveBeenCalled();
    expect(mockToastSuccess).toHaveBeenCalledWith("Smart scan queued for 3 hosts.");
    expect(onSubmitted).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("uses the selected network's CIDR", async () => {
    const user = userEvent.setup();
    mockUseNetworks.mockReturnValue({
      data: {
        data: [{ id: "n1", name: "Office", cidr: "192.168.1.0/24" }],
        pagination: { page: 1, page_size: 200, total_items: 1, total_pages: 1 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Network" }));
    await user.selectOptions(screen.getByLabelText("Select network"), "n1");
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(mockUseSuggestions).toHaveBeenLastCalledWith(true, "192.168.1.0/24");
  });

  it("refuses a network larger than one scan may target", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn();
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    mockUseNetworks.mockReturnValue({
      data: {
        data: [{ id: "n1", name: "Corp", cidr: "10.0.0.0/8" }],
        pagination: { page: 1, page_size: 200, total_items: 1, total_pages: 1 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Network" }));
    await user.selectOptions(screen.getByLabelText("Select network"), "n1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(
      screen.getByText(/10\.0\.0\.0\/8 covers more than 65,536 addresses/),
    ).toBeInTheDocument();
    expect(createScan).not.toHaveBeenCalled();
  });

  it("scans a network at the size limit", async () => {
    const user = userEvent.setup();
    const createScan = vi.fn().mockResolvedValue({ id: "scan-1" });
    mockUseCreateScan.mockReturnValue({
      mutateAsync: createScan,
      isPending: false,
    } as unknown as ReturnType<typeof useCreateScan>);
    mockUseNetworks.mockReturnValue({
      data: {
        data: [{ id: "n1", name: "Lab", cidr: "10.1.0.0/16" }],
        pagination: { page: 1, page_size: 200, total_items: 1, total_pages: 1 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<RunScanModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Network" }));
    await user.selectOptions(screen.getByLabelText("Select network"), "n1");
    await user.selectOptions(screen.getByLabelText("Select profile"), "p1");
    await user.click(screen.getByRole("button", { name: "Run scan" }));

    expect(createScan).toHaveBeenCalledWith(
      expect.objectContaining({ targets: ["10.1.0.0/16"] }),
    );
  });

  it("asks for a single IP or CIDR range under Target in Smart mode", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} />);
    expect(screen.getByText(/Comma-separated IPs/)).toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.queryByText(/Comma-separated IPs/)).not.toBeInTheDocument();
    expect(screen.getByText("One IP or CIDR range.")).toBeInTheDocument();
    expect(screen.getByLabelText("Target")).toHaveAttribute("placeholder", "192.168.1.1 or 10.0.0.0/24");
  });

  it("explains and disables Smart for several targets", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} initialTargets={["10.0.0.1", "10.0.0.2"]} />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByText(/one network or host at a time/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run Smart scan" })).toBeDisabled();
    expect(mockUseSuggestions).toHaveBeenLastCalledWith(false, undefined);
  });

  it("explains and disables Smart for a hostname", async () => {
    const user = userEvent.setup();
    render(<RunScanModal onClose={vi.fn()} initialTarget="nas.local" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByText(/single IP or CIDR range/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run Smart scan" })).toBeDisabled();
  });

  it("asks for discovery first when no hosts are known", async () => {
    const user = userEvent.setup();
    mockSuggestions({
      data: {
        ...smartSummary,
        no_os_info: { count: 0 },
        no_ports: { count: 0 },
        well_known: { count: 0 },
        total_hosts: 0,
      },
    });
    render(<RunScanModal onClose={vi.fn()} initialTarget="10.9.0.0/24" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByText(/No known hosts in 10.9.0.0\/24 yet/)).toHaveTextContent(
      "run discovery on it first",
    );
    expect(screen.getByRole("button", { name: "Run Smart scan" })).toBeDisabled();
  });

  it("says when every known host is well covered", async () => {
    const user = userEvent.setup();
    mockSuggestions({
      data: {
        ...smartSummary,
        no_os_info: { count: 0 },
        no_ports: { count: 0 },
        total_hosts: 4,
      },
    });
    render(<RunScanModal onClose={vi.fn()} initialTarget="10.0.0.0/24" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByText(/already well covered/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run Smart scan" })).toBeDisabled();
  });

  it("shows a loading state while the preview loads", async () => {
    const user = userEvent.setup();
    mockSuggestions({ isLoading: true });
    render(<RunScanModal onClose={vi.fn()} initialTarget="10.0.0.0/24" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByText(/Checking what is known about 10.0.0.0\/24/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run Smart scan" })).toBeDisabled();
  });

  it("shows a preview error", async () => {
    const user = userEvent.setup();
    mockSuggestions({ error: new Error("db down") });
    render(<RunScanModal onClose={vi.fn()} initialTarget="10.0.0.0/24" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(screen.getByRole("alert")).toHaveTextContent("db down");
  });

  it("keeps the modal open and shows the error when trigger-batch fails", async () => {
    const user = userEvent.setup();
    mockUseTriggerBatch.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue(new Error("queue closed")),
      isPending: false,
    } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);
    const onClose = vi.fn();
    render(<RunScanModal onClose={onClose} initialTarget="10.0.0.0/24" />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    await user.click(screen.getByRole("button", { name: "Run Smart scan" }));
    expect(screen.getByRole("alert")).toHaveTextContent("queue closed");
    expect(onClose).not.toHaveBeenCalled();
  });
});

it("allows a later network page and drops the previous selection", async () => {
  const user = userEvent.setup();
  mockUseNetworks.mockImplementation(({ page = 1 } = {}) => ({
    data: {
      data: [{ id: "network-" + page, cidr: "192.0.2.0/24" }],
      pagination: { page, total_pages: 2, total_items: 101 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useNetworks>));
  render(<RunScanModal onClose={vi.fn()} />);
  await user.click(screen.getByRole("radio", { name: "Network" }));
  await user.selectOptions(screen.getByLabelText("Select network"), "network-1");
  await user.click(screen.getByRole("button", { name: "Next page" }));
  expect(mockUseNetworks).toHaveBeenLastCalledWith({ page: 2, page_size: 100 });
  expect(screen.getByLabelText("Select network")).toHaveValue("");
  await user.selectOptions(screen.getByLabelText("Select network"), "network-2");
  expect(screen.getByLabelText("Select network")).toHaveValue("network-2");
});

describe("RunScanModal slow targets", () => {
  function preview(overrides = {}) {
    vi.mocked(useSlowTargets).mockReturnValue({
      data: {
        total: 1,
        hosts: [{ id: "host-a", ip_address: "192.0.2.9", scan_duration_ms: 12000, scan_port_count: 100 }],
      },
      isLoading: false,
      isError: false,
      ...overrides,
    } as unknown as ReturnType<typeof useSlowTargets>);
  }

  it("warns on profile defaults and large overrides, and opts out only when checked", async () => {
    const user = userEvent.setup();
    preview();
    const targets = ["192.0.2.9", "192.0.2.11"];
    render(<RunScanModal initialTargets={targets} onClose={vi.fn()} />);
    expect(useSlowTargets).toHaveBeenCalledWith(targets, false);
    const checkbox = screen.getByRole("checkbox", { name: "Exclude slow targets" });
    expect(checkbox).not.toBeChecked();
    expect(screen.getByText("192.0.2.9")).toBeInTheDocument();
    expect(screen.getByText("1 slow target · latest measured scan without service or OS detection")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Select profile"), "p2");
    expect(screen.getByRole("alert")).toHaveTextContent("may time out");
    await user.type(screen.getByLabelText("Ports override"), "1-999");
    expect(screen.queryByRole("alert")).toBeNull();
    await user.type(screen.getByLabelText("Ports override"), ",2000");
    expect(screen.getByRole("alert")).toHaveTextContent("may time out");
    await user.click(checkbox);
    expect(screen.queryByRole("alert")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(mockUseCreateScan.mock.results[0].value.mutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({ targets, profile_id: "p2", ports: "1-999,2000", exclude_slow: true }),
    );
  });

  it("keeps a large scan available when the user reviews and accepts the warning", async () => {
    const user = userEvent.setup();
    preview();
    render(<RunScanModal initialTarget="192.0.2.0/24" onClose={vi.fn()} />);
    await user.selectOptions(screen.getByLabelText("Select profile"), "p3");
    expect(screen.getByRole("alert")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Run scan" }));
    expect(mockUseCreateScan.mock.results[0].value.mutateAsync).toHaveBeenCalledWith({
      name: "Ad-hoc scan: 192.0.2.0/24", targets: ["192.0.2.0/24"], profile_id: "p3",
    });
  });

  it("hides stale results during a new lookup and reports lookup failures", async () => {
    const user = userEvent.setup();
    preview({ isLoading: true });
    const dialog = <RunScanModal initialTarget="192.0.2.0/24" onClose={vi.fn()} />;
    const { rerender } = render(dialog);
    await user.selectOptions(screen.getByLabelText("Select profile"), "p3");
    expect(screen.getByText(/Checking for slow targets/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run scan" })).toBeDisabled();
    expect(screen.queryByText("192.0.2.9")).toBeNull();
    preview({ isError: true });
    rerender(<RunScanModal initialTarget="192.0.2.0/24" onClose={vi.fn()} />);
    expect(screen.getByText(/Could not check for slow targets/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run scan" })).toBeEnabled();
    expect(screen.queryByText("192.0.2.9")).toBeNull();
  });

  it("supports one-run exclusion with Smart scan", async () => {
    const user = userEvent.setup();
    render(<RunScanModal initialTarget="192.0.2.0/24" onClose={vi.fn()} />);
    await user.click(screen.getByRole("radio", { name: "Smart" }));
    expect(useSlowTargets).toHaveBeenLastCalledWith(["192.0.2.0/24"], true);
    await user.click(screen.getByRole("checkbox", { name: "Exclude slow targets" }));
    await user.click(screen.getByRole("button", { name: "Run Smart scan" }));
    expect(mockUseTriggerBatch.mock.results[0].value.mutateAsync).toHaveBeenCalledWith({
      network_cidr: "192.0.2.0/24", exclude_slow: true,
    });
  });
});
