import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { IPHistorySection } from "./ip-history-section";
import { MACConflictsSection } from "./mac-conflicts-section";
import { DuplicatesSection } from "./duplicates-section";

const mockNavigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, ...props }: { children: React.ReactNode }) => (
    <a {...props}>{children}</a>
  ),
  useNavigate: () => mockNavigate,
}));

const mockToastSuccess = vi.fn();
const mockToastError = vi.fn();
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({
    toast: { success: mockToastSuccess, error: mockToastError },
  }),
}));

vi.mock("../../lib/permissions", () => ({
  useCan: () => true,
}));

const mockUseHostIPHistory = vi.fn();
const mockUseHostMACConflicts = vi.fn();
const mockResolveConflict = vi.fn();
const mockUseHostDuplicates = vi.fn();
const mockMergeHosts = vi.fn();
const mockDismissDuplicate = vi.fn();

vi.mock("../../api/hooks/use-host-dhcp-identity", () => ({
  useHostIPHistory: (...args: unknown[]) => mockUseHostIPHistory(...args),
  useHostMACConflicts: (...args: unknown[]) => mockUseHostMACConflicts(...args),
  useResolveHostMACConflict: () => ({
    mutateAsync: mockResolveConflict,
    isPending: false,
  }),
  useHostDuplicates: (...args: unknown[]) => mockUseHostDuplicates(...args),
  useMergeHosts: () => ({ mutateAsync: mockMergeHosts, isPending: false }),
  useDismissHostDuplicate: () => ({
    mutateAsync: mockDismissDuplicate,
    isPending: false,
  }),
}));

beforeEach(() => {
  vi.clearAllMocks();
});

describe("IPHistorySection", () => {
  it("renders current and previous IPs", () => {
    mockUseHostIPHistory.mockReturnValue({
      data: [
        {
          id: "e1",
          host_id: "h1",
          ip_address: "192.168.1.50",
          is_current: true,
          last_seen: new Date().toISOString(),
        },
        {
          id: "e2",
          host_id: "h1",
          ip_address: "192.168.1.42",
          is_current: false,
          last_seen: new Date().toISOString(),
        },
      ],
      isLoading: false,
      isError: false,
    });

    render(<IPHistorySection hostId="h1" />);
    expect(screen.getByText("IP History (2)")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.50")).toBeInTheDocument();
    expect(screen.getByText("Current")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.42")).toBeInTheDocument();
    expect(screen.getByText("Previous")).toBeInTheDocument();
  });

  it("renders loading and error states", () => {
    mockUseHostIPHistory.mockReturnValue({
      data: [],
      isLoading: true,
      isError: false,
    });
    const { container, rerender } = render(<IPHistorySection hostId="h1" />);
    expect(container.querySelector(".animate-pulse")).toBeTruthy();

    mockUseHostIPHistory.mockReturnValue({
      data: [],
      isLoading: false,
      isError: true,
    });
    rerender(<IPHistorySection hostId="h1" />);
    expect(screen.getByText("Failed to load IP history.")).toBeInTheDocument();
  });
});

describe("MACConflictsSection", () => {
  it("resolves same_host and new_host conflicts", async () => {
    const user = userEvent.setup();
    mockUseHostMACConflicts.mockReturnValue({
      data: [
        {
          host_id: "h1",
          reported_mac: "11:22:33:44:55:66",
          vendor: "Raspberry Pi",
          last_seen: new Date().toISOString(),
        },
      ],
    });
    mockResolveConflict.mockResolvedValueOnce({
      action: "same_host",
      host_id: "h1",
    });

    render(
      <MACConflictsSection
        hostId="h1"
        ipAddress="192.168.1.42"
        storedMac="aa:bb:cc:dd:ee:01"
      />,
    );

    expect(screen.getByText("11:22:33:44:55:66")).toBeInTheDocument();
    expect(screen.getByText("Raspberry Pi")).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /same host \(update mac\)/i }),
    );
    expect(mockResolveConflict).toHaveBeenCalledWith({
      hostId: "h1",
      mac: "11:22:33:44:55:66",
      action: "same_host",
    });

    mockResolveConflict.mockResolvedValueOnce({
      action: "new_host",
      host_id: "h1",
      new_host_id: "h-new",
    });
    await user.click(
      screen.getByRole("button", { name: /new host took this ip/i }),
    );
    expect(mockResolveConflict).toHaveBeenCalledWith({
      hostId: "h1",
      mac: "11:22:33:44:55:66",
      action: "new_host",
    });
    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({ to: "/hosts", search: expect.any(Function) }),
    );
    const navArg = mockNavigate.mock.calls[0]?.[0] as {
      search: (prev: Record<string, unknown>) => Record<string, unknown>;
    };
    expect(navArg.search({ page: 2 })).toEqual({ page: 2, hostId: "h-new" });
  });
});

describe("DuplicatesSection", () => {
  it("names the values that are compared and which hosts are left out", () => {
    mockUseHostDuplicates.mockReturnValue({
      data: [{ host_id: "h2", ip_address: "192.0.2.99", signals: [] }],
      isLoading: false,
      isError: false,
    });

    render(<DuplicatesSection hostId="h1" />);
    expect(
      screen.getByText(
        /sharing a MAC address, mDNS or reverse-DNS name, SSH host key, or TLS certificate\. A host seen during the same period as this one is listed only when both have the same MAC address\./,
      ),
    ).toBeInTheDocument();
  });

  it.each([
    {
      case: "the display name",
      match: {
        hostname: "old.example.test",
        display_name: "new.example.test",
        display_name_source: "ptr",
      },
      rowName: "new.example.test",
      merged: "Merged new.example.test into this host.",
    },
    {
      case: "only the address",
      match: {
        hostname: "unusable",
        display_name: "192.0.2.99",
        display_name_source: "ip",
      },
      rowName: undefined,
      merged: "Merged 192.0.2.99 into this host.",
    },
  ])("shows $case in the row and merge message", async ({ match, rowName, merged }) => {
    const user = userEvent.setup();
    mockUseHostDuplicates.mockReturnValue({
      data: [
        {
          host_id: "h2",
          ip_address: "192.0.2.99",
          signals: [{ kind: "name", values: ["shared.example.test"] }],
          ...match,
        },
      ],
      isLoading: false,
      isError: false,
    });
    mockMergeHosts.mockResolvedValueOnce({});

    render(<DuplicatesSection hostId="h1" />);
    // Exactly one: the address is not repeated as a name.
    expect(screen.getByText("192.0.2.99")).toBeInTheDocument();
    if (rowName) expect(screen.getByText(rowName)).toBeInTheDocument();
    expect(screen.queryByText(match.hostname)).not.toBeInTheDocument();
    expect(screen.getByText("Name: shared.example.test")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /merge into this host/i }));
    await user.click(screen.getByRole("button", { name: /confirm merge/i }));
    expect(mockToastSuccess).toHaveBeenCalledWith(merged);
  });

  it("shows IP vacated badge, multi-value signal count, and confirms merge/dismiss", async () => {
    const user = userEvent.setup();
    mockUseHostDuplicates.mockReturnValue({
      data: [
        {
          host_id: "h2",
          ip_address: "192.168.1.99",
          ip_vacated: true,
          hostname: "nas.local",
          status: "gone",
          signals: [
            { kind: "ssh_key", values: ["SHA256:xyz", "MD5:aa:bb"] },
          ],
          last_seen: new Date().toISOString(),
        },
      ],
      isLoading: false,
      isError: false,
    });
    mockMergeHosts.mockResolvedValueOnce({
      target_host_id: "h1",
      source_host_id: "h2",
    });

    render(<DuplicatesSection hostId="h1" />);
    expect(screen.getByText("Possible Duplicates (1)")).toBeInTheDocument();
    expect(screen.getByText("IP vacated")).toBeInTheDocument();
    expect(screen.getByText("SSH key: SHA256:xyz +1")).toBeInTheDocument();
    expect(
      screen.getByLabelText("SSH key: SHA256:xyz, MD5:aa:bb"),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /merge into this host/i }),
    );
    await user.click(screen.getByRole("button", { name: /confirm merge/i }));
    expect(mockMergeHosts).toHaveBeenCalledWith({
      targetHostId: "h1",
      sourceHostId: "h2",
    });

    mockDismissDuplicate.mockResolvedValueOnce(undefined);
    await user.click(screen.getByRole("button", { name: /not the same/i }));
    await user.click(screen.getByRole("button", { name: /confirm separate/i }));
    expect(mockDismissDuplicate).toHaveBeenCalledWith({
      hostId: "h1",
      otherId: "h2",
    });
  });
});
