import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../api/hooks/use-scans", () => ({
  useScanResults: vi.fn(() => ({
    data: undefined,
    isLoading: false,
    isError: false,
  })),
  useStopScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));
vi.mock("../api/hooks/use-profiles", () => ({
  useProfile: vi.fn(() => ({ data: undefined, isLoading: false })),
}));
vi.mock("./toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

import { ScanDetailPanel } from "./scan-detail-panel";
import { useScanResults } from "../api/hooks/use-scans";
import { markSignedIn, resetAuthForTests } from "../lib/auth";

type PanelScan = React.ComponentProps<typeof ScanDetailPanel>["scan"];

function makeScan(overrides: Record<string, unknown> = {}): PanelScan {
  return {
    id: "scan-1",
    status: "completed",
    targets: ["10.0.0.1", "10.0.0.2"],
    created_at: new Date().toISOString(),
    ...overrides,
  } as unknown as PanelScan;
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
});

describe("ScanDetailPanel Rescan targets", () => {
  it("passes the scan's targets to onScanAgain", async () => {
    const onScanAgain = vi.fn();
    render(
      <ScanDetailPanel
        scan={makeScan()}
        onClose={vi.fn()}
        onScanAgain={onScanAgain}
      />,
    );
    await userEvent.click(
      screen.getByRole("button", { name: /rescan targets/i }),
    );
    expect(onScanAgain).toHaveBeenCalledWith(["10.0.0.1", "10.0.0.2"]);
  });

  it("is hidden for a running scan", () => {
    render(
      <ScanDetailPanel
        scan={makeScan({ status: "running" })}
        onClose={vi.fn()}
        onScanAgain={vi.fn()}
      />,
    );
    expect(
      screen.queryByRole("button", { name: /rescan targets/i }),
    ).not.toBeInTheDocument();
  });

  it.each([
    ["no targets", undefined],
    ["an empty target list", []],
    ["only empty targets", [""]],
  ])("is hidden for a scan with %s", (_label, targets) => {
    render(
      <ScanDetailPanel
        scan={makeScan({ targets })}
        onClose={vi.fn()}
        onScanAgain={vi.fn()}
      />,
    );
    expect(
      screen.queryByRole("button", { name: /rescan targets/i }),
    ).not.toBeInTheDocument();
  });

  it("is hidden when onScanAgain is not passed", () => {
    render(<ScanDetailPanel scan={makeScan()} onClose={vi.fn()} />);
    expect(
      screen.queryByRole("button", { name: /rescan targets/i }),
    ).not.toBeInTheDocument();
  });
});

describe("ScanDetailPanel per role", () => {
  function renderPanel(status: string) {
    render(
      <ScanDetailPanel
        scan={makeScan({ status })}
        onClose={vi.fn()}
        onScanAgain={vi.fn()}
      />,
    );
  }

  it("shows a reader no Stop scan on a running scan", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    renderPanel("running");
    expect(
      screen.queryByRole("button", { name: /stop scan/i }),
    ).not.toBeInTheDocument();
  });

  it("shows a reader no Rescan targets or Delete on a finished scan", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    renderPanel("completed");
    expect(
      screen.queryByRole("button", { name: /rescan targets/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /delete/i }),
    ).not.toBeInTheDocument();
  });

  it("shows an operator Stop scan on a running scan", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    renderPanel("running");
    expect(
      screen.getByRole("button", { name: /stop scan/i }),
    ).toBeInTheDocument();
  });

  it("shows an operator Rescan targets and Delete on a finished scan", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    renderPanel("completed");
    expect(
      screen.getByRole("button", { name: /rescan targets/i }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });
});

vi.mock("../api/hooks/use-slow-targets", () => ({ useSlowTargets: vi.fn() }));
import { useSlowTargets } from "../api/hooks/use-slow-targets";

describe("Timeout review", () => {
  const scan = makeScan({ status: "failed", error_message: "scan operation timed out" });
  it("shows measured candidates without claiming a cause", () => {
    vi.mocked(useSlowTargets).mockReturnValue({
      isLoading: false, isError: false,
      data: { total: 1, hosts: [{id: "h1", ip_address: "192.0.2.8", scan_duration_ms: 16000, scan_port_count: 100}] },
    });
    render(<ScanDetailPanel scan={scan} onClose={vi.fn()} />);
    expect(useSlowTargets).toHaveBeenCalledWith([], false, "scan-1");
    expect(screen.getByRole("link", {name: "192.0.2.8"})).toHaveAttribute("href", "/hosts?hostId=h1");
    expect(screen.getByText("16.0 s · 160 ms/port")).toBeInTheDocument();
    expect(screen.getByText(/cannot establish/)).toBeInTheDocument();
    expect(screen.getByText(/Exclude slow targets/)).toBeInTheDocument();
  });

  it("distinguishes missing evidence from a lookup error", () => {
    const mock = vi.mocked(useSlowTargets);
    mock.mockReturnValue({data: undefined, isLoading: true, isError: false});
    const { container, rerender } = render(<ScanDetailPanel scan={scan} onClose={vi.fn()} />);
    expect(container.querySelector(".animate-pulse")).toBeTruthy();
    mock.mockReturnValue({data: undefined, isLoading: false, isError: true});
    rerender(<ScanDetailPanel scan={scan} onClose={vi.fn()} />);
    expect(screen.getByText(/Could not load target timings/)).toBeInTheDocument();
    mock.mockReturnValue({data: {hosts: [], total: 0}, isLoading: false, isError: false});
    rerender(<ScanDetailPanel scan={scan} onClose={vi.fn()} />);
    expect(screen.getByText(/No matching hosts/)).toBeInTheDocument();
    rerender(<ScanDetailPanel scan={makeScan({status: "failed", error_message: "stopped"})} onClose={vi.fn()} />);
    expect(screen.queryByText("Timeout review")).not.toBeInTheDocument();
  });
});

describe("ScanDetailPanel nmap version", () => {
  it("shows the nmap that ran the scan", () => {
    render(
      <ScanDetailPanel
        scan={makeScan({ nmap_version: "7.94SVN" })}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText("nmap")).toBeInTheDocument();
    expect(screen.getByText("7.94SVN")).toBeInTheDocument();
  });

  it("leaves the row out for a scan that did not record it", () => {
    render(<ScanDetailPanel scan={makeScan()} onClose={vi.fn()} />);
    expect(screen.queryByText("nmap")).not.toBeInTheDocument();
  });
});

function mockResults(overrides: Record<string, unknown> = {}) {
  vi.mocked(useScanResults).mockReturnValue({
    data: { results: [] },
    isLoading: false,
    isError: false,
    ...overrides,
  } as unknown as ReturnType<typeof useScanResults>);
}

function renderScan(overrides: Record<string, unknown> = {}) {
  render(<ScanDetailPanel scan={makeScan(overrides)} onClose={vi.fn()} />);
}

describe("ScanDetailPanel header", () => {
  it("keeps the status badge from stretching", () => {
    mockResults();
    renderScan();
    expect(screen.getByText("completed")).toHaveClass("self-start");
  });
});
