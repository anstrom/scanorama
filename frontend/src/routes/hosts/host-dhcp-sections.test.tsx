import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ApiError } from "../../api/errors";
import { identityCase } from "../../test/identity";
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

const mockPreview = vi.fn();
const mockUseHostIPHistory = vi.fn();
const mockUseHostMACConflicts = vi.fn();
const mockResolveConflict = vi.fn();
const mockUseHostDuplicates = vi.fn();
const mockMergeHosts = vi.fn();
const mockDismissDuplicate = vi.fn();

vi.mock("../../api/hooks/use-host-dhcp-identity", () => ({
  useHostDecisionPreview: (...args: unknown[]) => mockPreview(...args),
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
  mockPreview.mockImplementation((_id, { action, mac }) => ({ data: {
    current: { ip_address: "192.0.2.10", vendor: "Current maker", mac_source: "interface" },
    duplicate: action === "merge" ? { ip_address: "192.0.2.11", vendor: "Other maker" } : undefined,
    report: mac && { reported_mac: mac, vendor: "Reported maker" },
    result: { ip_address: "192.0.2.10", vendor: "Result maker" },
    vacated: action === "new_host" ? { ip_address: "192.0.2.10", ip_vacated: true, status: "gone" } : undefined,
  } }));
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
  it("cannot confirm while loading or after an error, and can cancel", async () => {
    mockUseHostMACConflicts.mockReturnValue({ data: [{ reported_mac: "02:00:00:00:01:02" }] });
    mockPreview.mockReturnValue({ isLoading: true });
    const { container, rerender } = render(<MACConflictsSection hostId="h1" />);
    await userEvent.click(screen.getByRole("button", { name: /Review MAC/ }));
    await userEvent.click(screen.getByRole("button", { name: /same host/i }));
    expect(container.querySelector(".animate-pulse")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /confirm/i })).toBeNull();
    mockPreview.mockReturnValue({ isError: true, error: new Error("MAC belongs to another host") });
    rerender(<MACConflictsSection hostId="h1" />);
    expect(screen.getByText(/MAC belongs to another host/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /confirm/i })).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(mockResolveConflict).not.toHaveBeenCalled();
  });

  it.each([400, 404, 409, 500, 503])("keeps confirmation unavailable for an ordinary %i", async (status) => {
    mockUseHostMACConflicts.mockReturnValue({ data: [{ reported_mac: "02:00:00:00:01:02" }] });
    mockPreview.mockReturnValue({ isError: true, error: new ApiError(status, { message: "Unavailable" }) });
    render(<MACConflictsSection hostId="h1" />);
    await userEvent.click(screen.getByRole("button", { name: /Review MAC/ }));
    await userEvent.click(screen.getByRole("button", { name: /same host/i }));
    expect(screen.getByRole("alert")).toHaveTextContent("Unavailable");
    expect(screen.queryByRole("button", { name: /confirm/i })).toBeNull();
  });

  it("offers retry and explicit confirmation when the host is busy", async () => {
    const mac = "02:00:00:00:01:02";
    const refetch = vi.fn();
    mockUseHostMACConflicts.mockReturnValue({ data: [{ reported_mac: mac }] });
    mockPreview.mockReturnValue({
      isError: true, refetch,
      error: new ApiError(503, { message: "The host is being updated. Try again.", can_confirm: true }),
    });
    render(<MACConflictsSection hostId="h1" />);
    await userEvent.click(screen.getByRole("button", { name: /Review MAC/ }));
    await userEvent.click(screen.getByRole("button", { name: /same host/i }));
    expect(screen.getByRole("alert")).toHaveTextContent("The host is being updated.");
    expect(screen.getByRole("alert")).toHaveTextContent(/could not be previewed/i);
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
    expect(mockResolveConflict).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Confirm MAC update" }));
    expect(mockResolveConflict).toHaveBeenCalledWith({ hostId: "h1", mac, action: "same_host" });
  });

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

    await user.click(screen.getByRole("button", { name: /Review MAC/ }));
    expect(screen.getByText("11:22:33:44:55:66")).toBeInTheDocument();
    expect(screen.getByText("Raspberry Pi")).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: /same host \(update mac\)/i }),
    );
    expect(mockResolveConflict).not.toHaveBeenCalled();
    expect(screen.getByText(/Current maker.*scanner.s own network interface/)).toBeInTheDocument();
    expect(screen.getByText("Reported maker")).toBeInTheDocument();
    expect(screen.getByText("Result maker")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Confirm MAC update" }));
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
    expect(screen.getByText("gone · IP vacated")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Confirm new host" }));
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
  it("keeps the maker, type and both conflicting device reports in the merge preview", async () => {
    const identity = identityCase("hint-only");
    const suggestion = identity.hardware.suggestions[0]!;
    const hardware = {
      ...identity.hardware, state: "unidentified", label: null, description: "Example Audio · TV / media",
      suggestion_state: "conflicting",
      suggestions: [
        { ...suggestion, product_id: "example-player", label: "Example Player", source: "observed" },
        { ...suggestion, product_id: null, label: "Example Receiver", source: "observed" },
      ],
    };
    mockUseHostDuplicates.mockReturnValue({ data: [{ host_id: "h2", ip_address: "192.0.2.22" }] });
    mockPreview.mockReturnValue({ data: {
      current: { ip_address: "192.0.2.10" },
      duplicate: { ip_address: "192.0.2.22" },
      result: { ip_address: "192.0.2.10", identity: { ...identity, hardware } },
    } });
    render(<DuplicatesSection hostId="h1" />);
    await userEvent.click(screen.getByRole("button", { name: /merge into this host/i }));
    expect(screen.getByText("Example Audio · TV / media")).toBeVisible();
    expect(screen.getByText("Conflicting evidence")).toBeVisible();
    expect(screen.getByText("Example Player")).toBeVisible();
    expect(screen.getByText("Example Receiver")).toBeVisible();
    expect(mockMergeHosts).not.toHaveBeenCalled();
  });

  it("can still merge after a preview timeout and warns about deletion", async () => {
    mockUseHostDuplicates.mockReturnValue({ data: [{ host_id: "h2", ip_address: "192.0.2.22" }] });
    mockPreview.mockReturnValue({
      isError: true,
      error: new ApiError(503, { message: "The preview timed out. Try again.", can_confirm: true }),
    });
    render(<DuplicatesSection hostId="h1" />);
    await userEvent.click(screen.getByRole("button", { name: /merge into this host/i }));
    expect(screen.getByRole("alert")).toHaveTextContent("The preview timed out.");
    expect(screen.getByRole("alert")).toHaveTextContent(/delete the duplicate/i);
    expect(mockMergeHosts).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
    expect(mockMergeHosts).toHaveBeenCalledWith({ targetHostId: "h1", sourceHostId: "h2" });
  });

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
    expect(mockMergeHosts).not.toHaveBeenCalled();
    expect(screen.getByText("Other maker")).toBeInTheDocument();
    expect(screen.getByText("Result maker")).toBeInTheDocument();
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
