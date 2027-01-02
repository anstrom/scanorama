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
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";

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
  markSessionKnown();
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

describe("Stopped scan", () => {
  it("reads as stopped, with the reason not shown as an error", () => {
    render(<ScanDetailPanel
      scan={makeScan({ status: "failed", stopped: true, error_message: "stopped by user" })}
      onClose={vi.fn()} />);
    expect(screen.getByText("stopped")).toBeInTheDocument();
    expect(screen.queryByText("failed")).not.toBeInTheDocument();
    expect(screen.getByText("stopped by user")).not.toHaveClass("text-danger");
    expect(screen.queryByText("Error")).not.toBeInTheDocument();
  });
});

describe("Timeout review", () => {
  const scan = makeScan({ status: "failed", error_message: "scan operation timed out" });
  it("shows measured candidates without claiming a cause", () => {
    vi.mocked(useSlowTargets).mockReturnValue({
      isLoading: false, isError: false,
      data: {
        total: 1,
        hosts: [{ id: "h1", ip_address: "192.0.2.8", scan_duration_ms: 16000, scan_port_count: 100 }],
      },
    });
    render(<ScanDetailPanel scan={scan} onClose={vi.fn()} />);
    expect(useSlowTargets).toHaveBeenCalledWith([], false, "scan-1");
    expect(screen.getByRole("link", {name: "192.0.2.8"})).toHaveAttribute("href", "/hosts?hostId=h1");
    expect(screen.getByText("16.0 s · 160 ms/port")).toBeInTheDocument();
    expect(screen.getByText(/latest measured scan without service or OS detection/)).toBeInTheDocument();
    expect(screen.getByText(/cannot establish/)).toBeInTheDocument();
    expect(screen.getByText(/Exclude slow targets/)).toBeInTheDocument();
  });

  it("is hidden when only the name of a rejected target mentions a timeout", () => {
    const error =
      "[SCAN_FAILED] nmap scanned no targets: timeout.example (host name does not resolve)";
    render(<ScanDetailPanel scan={makeScan({ status: "failed", error_message: error })} onClose={vi.fn()} />);
    expect(screen.getByText(error)).toBeInTheDocument();
    expect(screen.queryByText("Timeout review")).not.toBeInTheDocument();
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
    expect(screen.getByText(/No matching hosts/)).toHaveTextContent("Scans with service or OS detection do not count");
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

describe("ScanDetailPanel skipped targets", () => {
  it("shows each skipped target with its reason", () => {
    render(
      <ScanDetailPanel
        scan={makeScan({
          skipped_targets: [
            { target: "nosuch.example", reason: "host name does not resolve" },
            { target: "2001:db8::1", reason: "IPv6 targets are not supported" },
          ],
          skipped_target_count: 2,
        })}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText("Skipped targets")).toBeInTheDocument();
    const items = screen.getAllByRole("listitem").map((li) => li.textContent);
    expect(items).toEqual([
      "nosuch.example: host name does not resolve",
      "2001:db8::1: IPv6 targets are not supported",
    ]);
  });

  it("collapses a long list and says how many it leaves out", () => {
    const skipped = Array.from({ length: 100 }, (_, i) => ({
      target: `h${i}.example`,
      reason: "host name does not resolve",
    }));
    render(
      <ScanDetailPanel
        scan={makeScan({ skipped_targets: skipped, skipped_target_count: 120 })}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText("120 targets").closest("details")).not.toHaveAttribute("open");
    expect(screen.getByText("h99.example")).toBeInTheDocument();
    expect(screen.getByText("Showing the first 100 of 120.")).toBeInTheDocument();
  });

  it.each([
    ["an empty list", { skipped_targets: [], skipped_target_count: 0 }],
    ["no list", {}],
  ])("leaves the row out for a scan with %s", (_label, overrides) => {
    render(<ScanDetailPanel scan={makeScan(overrides)} onClose={vi.fn()} />);
    expect(screen.queryByText("Skipped targets")).not.toBeInTheDocument();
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

// The value cell beside a metadata label.
function metaValue(label: string) {
  return screen.getByText(label, { selector: "span" }).nextElementSibling;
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

describe("ScanDetailPanel ports", () => {
  beforeEach(() => mockResults());

  it.each([
    ["mixed protocols", "T:21,22,3389,U:53,123", "TCP: 21, 22, 3389; UDP: 53, 123"],
    ["lowercase prefixes", "t:22,u:53", "TCP: 22; UDP: 53"],
    ["a plain list", "22,80,443", "22, 80, 443"],
    ["a range", "1-1024", "1-1024"],
    ["ports before a prefix", "80,U:53", "80; UDP: 53"],
    ["an SCTP list", "S:36412", "SCTP: 36412"],
  ])("formats %s", (_label, ports, expected) => {
    renderScan({ ports });
    expect(metaValue("Ports")).toHaveTextContent(expected, {
      normalizeWhitespace: false,
    });
  });

  it.each([undefined, ""])("shows no port text for %j", (ports) => {
    renderScan({ ports });
    expect(metaValue("Ports")).toHaveTextContent("—");
  });

  it("wraps values between words, not inside numbers", () => {
    renderScan({ ports: "22,80" });
    expect(metaValue("Ports")).not.toHaveClass("break-all");
    expect(metaValue("Ports")).toHaveClass("min-w-0", "wrap-break-word");
  });

  it("does not repeat the port list when there are no port counts", () => {
    renderScan({ ports: "T:22,U:53", ports_scanned: "T:22,U:53" });
    expect(screen.queryByText("Ports scanned")).not.toBeInTheDocument();
  });

  it("formats ports_scanned when it differs from ports", () => {
    renderScan({ ports: "1-1024", ports_scanned: "22,80" });
    expect(metaValue("Ports scanned")).toHaveTextContent("22, 80");
  });
});

describe("ScanDetailPanel responding hosts", () => {
  // nmap folds many closed ports into one line, so a host that answered can
  // leave no result rows; only the scan's own stats can say how many did.
  it.each([0, 1])("shows the scan's hosts_up of %i with no results", (up) => {
    mockResults();
    renderScan({ hosts_up: up });
    expect(metaValue("Hosts")).toHaveTextContent(`${up} responding`);
  });

  it("claims no count without hosts_up or results", () => {
    mockResults();
    renderScan();
    expect(metaValue("Hosts")).toHaveTextContent("—");
  });

  it("counts result hosts when the scan has no hosts_up", () => {
    mockResults({ data: { results: [{ host_ip: "10.0.0.1" }] } });
    renderScan();
    expect(metaValue("Hosts")).toHaveTextContent("1 responding");
  });
});

describe("ScanDetailPanel origin and result", () => {
  it.each([
    [{ source: "auto" }, "Smart scan"],
    [{ source: "scheduled" }, "Scheduled"],
    [{ source: "api", network_id: "n1" }, "Network"],
    [{ source: "api" }, "Manual"],
  ])("shows the origin of %j", (overrides, label) => {
    mockResults();
    renderScan(overrides);
    expect(metaValue("Origin")).toHaveTextContent(label);
  });

  it("shows the scan's hosts_up over the hosts that have result rows", () => {
    mockResults({
      data: { results: [], summary: { total_ports: 2, total_hosts: 2 } },
    });
    renderScan({ hosts_up: 3 });
    expect(metaValue("Hosts")).toHaveTextContent("3 responding");
  });

  it("shows the scan's open ports when the results fail to load", () => {
    mockResults({ data: undefined, isError: true });
    renderScan({ open_ports: 5 });
    expect(screen.getByText("Open Ports (5)")).toBeInTheDocument();
  });
});

describe("ScanDetailPanel keyboard", () => {
  it("takes focus and closes on Escape", async () => {
    const onClose = vi.fn();
    render(<ScanDetailPanel scan={makeScan()} onClose={onClose} />);
    expect(screen.getByRole("dialog", { name: "Scan details" })).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("ScanDetailPanel result host names", () => {
  it("shows the display name, and a dash for a host without one", () => {
    mockResults({
      data: {
        results: [
          { id: "r1", host_ip: "10.0.0.1", port: 22, display_name: "Front desk", display_name_source: "custom" },
          { id: "r2", host_ip: "10.0.0.2", port: 22, display_name: "10.0.0.2", display_name_source: "ip" },
        ],
      },
    });
    renderScan();
    expect(screen.getByRole("row", { name: /10\.0\.0\.1/ })).toHaveTextContent("Front desk");
    const unnamed = screen.getByRole("row", { name: /10\.0\.0\.2/ });
    expect(unnamed.querySelectorAll("td")[1]).toHaveTextContent("—");
  });
});
