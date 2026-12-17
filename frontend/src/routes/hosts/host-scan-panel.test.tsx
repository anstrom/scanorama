import { render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../../api/hooks/use-scans", () => ({
  useScan: vi.fn(),
  useScanResults: vi.fn(() => ({
    data: undefined,
    isLoading: false,
    isError: false,
  })),
  useStopScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));
vi.mock("../../api/hooks/use-profiles", () => ({
  useProfile: vi.fn(() => ({ data: undefined, isLoading: false })),
}));
const mockToastError = vi.fn();
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: mockToastError } }),
}));

import { HostScanPanel } from "./host-scan-panel";
import { useScan } from "../../api/hooks/use-scans";
import { createTestQueryClient } from "../../test/utils";

const mockUseScan = vi.mocked(useScan);

function renderPanel(onClose = vi.fn()) {
  const queryClient = createTestQueryClient();
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");
  const ui = () => (
    <QueryClientProvider client={queryClient}>
      <HostScanPanel scanId="scan-1" onClose={onClose} />
    </QueryClientProvider>
  );
  const view = render(ui());
  return { ...view, invalidate, rerenderPanel: () => view.rerender(ui()) };
}

function scanWithStatus(status: string) {
  mockUseScan.mockReturnValue({
    data: { ...runningScan, status },
    isError: false,
  } as unknown as ReturnType<typeof useScan>);
}

const runningScan = {
  id: "scan-1",
  name: "Host scan",
  status: "running",
  scan_type: "connect",
  targets: ["192.168.0.134"],
  created_at: new Date().toISOString(),
};

beforeEach(() => {
  vi.clearAllMocks();
});

describe("HostScanPanel", () => {
  it("shows the scan beside the host panel, without a backdrop of its own", () => {
    mockUseScan.mockReturnValue({
      data: runningScan,
    } as unknown as ReturnType<typeof useScan>);

    const { container } = renderPanel();

    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(dialog.className).toContain("lg:right-105");
    expect(screen.getByText("192.168.0.134")).toBeInTheDocument();
    expect(container.querySelector(".bg-black\\/40")).toBeNull();
    expect(mockUseScan).toHaveBeenCalledWith("scan-1");
  });

  it("renders nothing until the scan has loaded", () => {
    mockUseScan.mockReturnValue({
      data: undefined,
    } as unknown as ReturnType<typeof useScan>);

    renderPanel();

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("closes from its close button", async () => {
    mockUseScan.mockReturnValue({
      data: runningScan,
    } as unknown as ReturnType<typeof useScan>);
    const onClose = vi.fn();

    renderPanel(onClose);
    await userEvent.click(screen.getByRole("button", { name: /close/i }));

    expect(onClose).toHaveBeenCalled();
  });

  it("closes with a message when the scan cannot be loaded", () => {
    mockUseScan.mockReturnValue({
      data: undefined,
      isError: true,
    } as unknown as ReturnType<typeof useScan>);
    const onClose = vi.fn();

    const { rerenderPanel } = renderPanel(onClose);
    rerenderPanel();

    expect(mockToastError).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("refetches the results once when the scan finishes", () => {
    scanWithStatus("running");
    const { invalidate, rerenderPanel } = renderPanel();
    expect(invalidate).not.toHaveBeenCalled();

    scanWithStatus("completed");
    rerenderPanel();
    rerenderPanel();

    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: ["scans", "results", "scan-1"],
    });
  });

  it("does not refetch results for a scan that was already finished", () => {
    scanWithStatus("completed");
    const { invalidate, rerenderPanel } = renderPanel();
    rerenderPanel();

    expect(invalidate).not.toHaveBeenCalled();
  });
});
