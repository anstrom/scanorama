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
