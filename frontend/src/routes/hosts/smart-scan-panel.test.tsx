import { useState } from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/errors";
import { portsDone, smartRun, smartStages, START } from "../../test/smart-scan-run";

vi.mock("../../api/hooks/use-smart-scan-run", () => ({
  useSmartScanRun: vi.fn(),
  useStartSmartScanRun: vi.fn(),
  useStopSmartScanRun: vi.fn(),
}));
vi.mock("../../api/hooks/use-hosts", () => ({ useHost: vi.fn(() => ({ data: undefined })) }));
vi.mock("./full-tcp-scan", () => ({ FullTCPScan: () => <p>Full TCP scan</p> }));
vi.mock("../../lib/permissions", () => ({ useCan: vi.fn(() => true) }));
const mockToastError = vi.fn();
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: mockToastError } }),
}));

import { useSmartScanRun, useStartSmartScanRun, useStopSmartScanRun } from "../../api/hooks/use-smart-scan-run";
import { useCan } from "../../lib/permissions";
import { SmartScanPanel } from "./smart-scan-panel";

const start = vi.fn();
const stop = vi.fn();
const refetch = vi.fn();
const onClose = vi.fn();
const host = { id: "host-1", ip_address: "192.0.2.20", display_name: "media.example", display_name_source: "mdns" as const };

function mockRun(run: unknown, rest: object = {}) {
  vi.mocked(useSmartScanRun).mockReturnValue({ data: run, refetch, ...rest } as unknown as ReturnType<typeof useSmartScanRun>);
}

function renderPanel(run: unknown, rest?: object) {
  mockRun(run, rest);
  const view = render(<SmartScanPanel host={host} onClose={onClose} onScanStarted={vi.fn()} />);
  return { show: (next: unknown) => { mockRun(next); view.rerender(<SmartScanPanel host={host} onClose={onClose} onScanStarted={vi.fn()} />); } };
}

const stage = (question: string) => screen.getByRole("heading", { name: question }).closest("li")!;
const PORTS = "Which ports are open?";
const SERVICES = "What runs on them?";
const NAME = "What is it called?";
const FINISHED = "2027-01-01T14:00:07Z";

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(useCan).mockReturnValue(true);
  start.mockResolvedValue({});
  stop.mockResolvedValue({});
  vi.mocked(useStartSmartScanRun).mockReturnValue({ mutateAsync: start, isPending: false } as unknown as ReturnType<typeof useStartSmartScanRun>);
  vi.mocked(useStopSmartScanRun).mockReturnValue({ mutateAsync: stop, isPending: false } as unknown as ReturnType<typeof useStopSmartScanRun>);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("SmartScanPanel while running", () => {
  it("shows the host, best answer, reason and progress, beside the host panel", () => {
    vi.useFakeTimers({ now: Date.parse(START) + 14_000 });
    renderPanel(smartRun());
    const dialog = screen.getByRole("dialog", { name: "Smart Scan" });
    expect(dialog.className).toContain("lg:right-105");
    expect(dialog).toHaveTextContent("media.example at 192.0.2.20");
    expect(screen.getByRole("heading", { name: "Server" })).toBeInTheDocument();
    expect(screen.getAllByText("You started this Smart Scan.")).toHaveLength(1);
    expect(dialog).toHaveTextContent("Question 2 of 3, 14 s so far.");
    act(() => vi.advanceTimersByTime(2_000));
    expect(dialog).toHaveTextContent("16 s so far.");
    expect(screen.queryByRole("region", { name: "What changed" })).not.toBeInTheDocument();
  });

  it("shows each stage's state, reason, result and duration in order", () => {
    renderPanel(smartRun());
    expect(screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent)).toEqual([PORTS, SERVICES, NAME]);
    expect(stage(PORTS)).toHaveTextContent("2.1 s");
    expect(stage(PORTS)).toHaveTextContent("Changed");
    expect(stage(SERVICES)).toHaveTextContent("Running");
    expect(stage(SERVICES)).toHaveTextContent("Port 9330/tcp is newly open.");
    expect(stage(SERVICES)).toHaveAttribute("aria-current", "step");
    expect(stage(NAME)).toHaveTextContent("Waiting");
  });

  it("says whether a stage changed anything only when the API does", () => {
    renderPanel(smartRun({ stages: smartStages({ ...portsDone, change: undefined }, { state: "done", change: "same" }) }));
    expect(stage(PORTS)).not.toHaveTextContent(/Changed|Same as before/);
    expect(stage(SERVICES)).toHaveTextContent("Same as before");
  });

  it("announces a new stage but not the clock", () => {
    vi.useFakeTimers({ now: Date.parse(START) });
    const { show } = renderPanel(smartRun());
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("Question 2 of 3: What runs on them?");
    const before = status.textContent;
    act(() => vi.advanceTimersByTime(5_000));
    show(smartRun());
    expect(status.textContent).toBe(before);
    show(smartRun({ state: "done", finished_at: FINISHED }));
    expect(status).toHaveTextContent("Smart Scan finished. Server");
  });

  it("stops the run", async () => {
    renderPanel(smartRun());
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(stop).toHaveBeenCalledExactlyOnceWith({ hostId: "host-1", runId: "run-1" });
  });

  it("reports a failed stop", async () => {
    stop.mockRejectedValue(new ApiError(500, { message: "db down" }));
    renderPanel(smartRun());
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(mockToastError).toHaveBeenCalledWith("db down");
  });

  it("does not stop the run when closed", async () => {
    renderPanel(smartRun());
    await userEvent.click(screen.getByRole("button", { name: "Close panel" }));
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(2);
    expect(stop).not.toHaveBeenCalled();
  });

  it("offers no Stop to a session that may not use it", () => {
    vi.mocked(useCan).mockReturnValue(false);
    renderPanel(smartRun());
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
  });
});

describe("SmartScanPanel and the host panel", () => {
  /** matchMedia of a window that the run panel does or doesn't cover. */
  function stubWindow(docked: boolean) {
    const listeners = new Set<() => void>();
    const media = {
      matches: docked,
      addEventListener: (_: string, listener: () => void) => listeners.add(listener),
      removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
    };
    vi.stubGlobal("matchMedia", vi.fn(() => media));
    return { cover: () => act(() => { media.matches = false; listeners.forEach((listener) => listener()); }) };
  }

  function Page() {
    const [open, setOpen] = useState(false);
    return (
      <>
        <button onClick={() => setOpen(true)}>Open run</button>
        {open && <SmartScanPanel host={host} onClose={() => setOpen(false)} onScanStarted={vi.fn()} />}
      </>
    );
  }
  async function open() {
    mockRun(smartRun());
    render(<Page />);
    await userEvent.click(screen.getByRole("button", { name: "Open run" }));
    return screen.getByRole("dialog", { name: "Smart Scan" });
  }
  const opener = () => screen.getByRole("button", { name: "Open run" });

  it("keeps the focus while it covers the host panel, and returns it on close", async () => {
    stubWindow(false);
    const dialog = await open();
    expect(dialog).toHaveAttribute("aria-modal", "true");
    for (const shift of [true, true, true, true, false, false, false, false]) {
      await userEvent.tab({ shift });
      expect(dialog).toContainElement(document.activeElement as HTMLElement);
    }
    await userEvent.keyboard("{Escape}");
    expect(dialog).not.toBeInTheDocument();
    expect(opener()).toHaveFocus();
  });

  it("lets the focus move to the host panel when docked beside it", async () => {
    stubWindow(true);
    const dialog = await open();
    expect(dialog).not.toHaveAttribute("aria-modal");
    await userEvent.tab({ shift: true });
    expect(opener()).toHaveFocus();
  });

  it("takes the focus back when a narrower window makes it cover the host panel", async () => {
    const view = stubWindow(true);
    const dialog = await open();
    opener().focus();
    view.cover();
    expect(dialog).toHaveFocus();
  });
});

describe("SmartScanPanel ports and checks", () => {
  it("counts TCP and UDP apart and marks new ports", () => {
    renderPanel(smartRun());
    expect(stage(PORTS)).toHaveTextContent("TCP: 76 checked. Open: 22, 9330 (new)");
    expect(stage(PORTS)).toHaveTextContent("UDP: 12 checked.");
    expect(within(stage(PORTS)).getByTestId("port-blocks").children).toHaveLength(76);
  });

  it("gives new ports one color in text and blocks, and their blocks another height", () => {
    renderPanel(smartRun({ stages: smartStages({ ...portsDone, change: "new" }) }));
    const [fresh, known] = within(stage(PORTS)).getByTestId("port-blocks").children;
    expect(fresh).toHaveClass("bg-map-new", "h-4");
    expect(known).toHaveClass("bg-map-host", "h-3");
    expect(within(stage(PORTS)).getByText("9330 (new)")).toHaveClass("text-map-new");
    expect(within(stage(PORTS)).getByText("New.")).toHaveClass("text-map-new");
  });

  it("draws no blocks for a very long port list", () => {
    renderPanel(smartRun({ stages: smartStages({ ...portsDone, tcp: { checked: 5000, open: [22], new: [] } }) }));
    expect(stage(PORTS)).toHaveTextContent("TCP: 5000 checked. Open: 22");
    expect(screen.queryByTestId("port-blocks")).not.toBeInTheDocument();
  });

  it("keeps checks folded and keeps them open across updates", async () => {
    const { show } = renderPanel(smartRun());
    const details = stage(PORTS).querySelector("details")!;
    expect(details.open).toBe(false);
    await userEvent.click(within(details).getByText("How this was checked"));
    show(smartRun());
    expect(details.open).toBe(true);
    expect(details).toHaveTextContent("TCP connectionAnsweredTries a TCP connection.Found 2 open TCP ports.");
    expect(within(details).getAllByText(/No reply/)).toHaveLength(1);
  });

  it("shows results per port and why a check was not asked", () => {
    renderPanel(smartRun({
      stages: smartStages(portsDone, {
        state: "done",
        checks: [
          { id: "greeting", name: "Greeting", outcome: "asked", ports: [
            { port: 22, protocol: "tcp", outcome: "answered", result: "OpenSSH 9.2" },
            { port: 161, protocol: "udp", outcome: "no_reply", result: "" },
          ] },
          { id: "printer", name: "Printer", outcome: "not_asked", reason: "TCP port 631 is closed." },
          { id: "device_clue_1", name: "Web page title", outcome: "known", result: "Media library" },
        ],
      }),
    }));
    expect(stage(SERVICES)).toHaveTextContent("22/tcpOpenSSH 9.2");
    expect(stage(SERVICES)).toHaveTextContent("161/udpNo reply");
    expect(stage(SERVICES)).toHaveTextContent("PrinterNot askedTCP port 631 is closed.");
    expect(stage(SERVICES)).toHaveTextContent("Web page titleAlready knownMedia library");
  });
});

describe("SmartScanPanel after the run", () => {
  const finished = (overrides = {}) => smartRun({ state: "done", finished_at: FINISHED, ...overrides });

  it("lists new, changed and removed values, and folds what stayed the same", () => {
    renderPanel(finished({
      changes: [
        { label: "Ports", value: "9330/tcp open" },
        { label: "Ports", value: "445/tcp closed", old_value: "445/tcp open" },
        { label: "Software", value: "", old_value: "Roon Server" },
      ],
      unchanged: [{ label: "Name", value: "media.example", old_value: "media.example" }],
    }));
    expect(screen.getByRole("dialog")).toHaveTextContent("Finished in 7.0 s");
    const changes = screen.getByRole("region", { name: "What changed" });
    expect(within(changes).getByRole("heading")).toHaveTextContent("3 things changed");
    expect(within(changes).getAllByText("Ports")).toHaveLength(1);
    expect(changes).toHaveTextContent("9330/tcp open new");
    expect(changes).toHaveTextContent("445/tcp closed was 445/tcp open");
    expect(changes).toHaveTextContent("Gone was Roon Server");
    expect(changes.querySelector("details")!.open).toBe(false);
    expect(within(changes).getByText("1 stayed the same")).toBeInTheDocument();
  });

  it("says nothing changed only when something was compared", () => {
    const { show } = renderPanel(finished({ unchanged: [{ label: "Name", value: "media.example" }] }));
    expect(screen.getByRole("heading", { name: "Nothing changed" })).toBeInTheDocument();
    show(finished());
    expect(screen.queryByRole("region", { name: "What changed" })).not.toBeInTheDocument();
  });

  it("shows a failed stage and a skipped one with its reason", () => {
    renderPanel(finished({
      stages: smartStages(
        { state: "failed", started_at: START, duration_ms: 62, result: "The check ran out of time." },
        { state: "skipped", reason: "You named this host media.example.", checks: [{ id: "dns", name: "DNS", outcome: "not_asked" }] },
      ),
    }));
    expect(within(stage(SERVICES)).getByText("What this step checks")).toBeInTheDocument();
    expect(stage(PORTS)).toHaveTextContent("Failed after 62 ms");
    expect(stage(PORTS)).toHaveTextContent("The check ran out of time.");
    expect(stage(SERVICES)).toHaveTextContent("SkippedYou named this host media.example.");
  });

  it("shows the address the run scanned, not the one the host holds now", () => {
    renderPanel(finished({ address: "192.0.2.99" }));
    expect(screen.getByRole("dialog")).toHaveTextContent("media.example at 192.0.2.99");
    expect(screen.getByRole("dialog")).not.toHaveTextContent(host.ip_address);
  });

  it("shows the stopped stage and the ones not started, without a sentence", () => {
    renderPanel(finished({
      state: "stopped", end_reason: "The run was stopped.",
      stages: smartStages(
        { state: "failed", started_at: START, duration_ms: 62 },
        { state: "stopped", started_at: START, duration_ms: 31 },
        { state: "not_started", checks: [{ id: "dns", name: "DNS", outcome: "not_asked" }] },
      ),
    }));
    expect(screen.getByRole("dialog")).toHaveTextContent("Stopped after 7.0 s");
    expect(screen.queryByText("The run was stopped.")).not.toBeInTheDocument();
    expect(stage(PORTS)).toHaveTextContent("Failed after 62 ms");
    expect(stage(SERVICES).textContent).toBe(`${SERVICES}Stopped`);
    expect(stage(NAME).textContent).toBe(`${NAME}Not started`);
  });

  it("does not guess that a stage was stopped", () => {
    renderPanel(finished({
      state: "stopped",
      stages: smartStages({ state: "failed", started_at: START, duration_ms: 31, result: "The check did not finish." }),
    }));
    expect(stage(PORTS)).toHaveTextContent("Failed after 31 ms");
  });

  it.each([
    ["failed", "Ended early after 7.0 s"],
    ["interrupted", "Interrupted after 7.0 s"],
  ])("says why a run %s", (state, label) => {
    renderPanel(finished({ state, end_reason: "The server stopped before the run finished." }));
    expect(screen.getByRole("dialog")).toHaveTextContent(label);
    expect(screen.getByText("The server stopped before the run finished.")).toBeInTheDocument();
  });

  it("offers the full TCP scan only once the run has ended", () => {
    const { show } = renderPanel(smartRun());
    expect(screen.queryByText("Full TCP scan")).not.toBeInTheDocument();
    show(finished());
    expect(screen.getByText("Full TCP scan")).toBeInTheDocument();
  });

  it("scans again, and shows the reason when that is refused", async () => {
    start.mockRejectedValue(new ApiError(409, { message: "A network exclusion covers this address." }));
    renderPanel(finished());
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Scan again" }));
    expect(start).toHaveBeenCalledExactlyOnceWith("host-1");
    expect(mockToastError).toHaveBeenCalledWith("A network exclusion covers this address.");
  });
});

describe("SmartScanPanel for a past run", () => {
  it("offers no Stop, and leaves for the new run after Scan again", async () => {
    const onRunStarted = vi.fn();
    mockRun(smartRun({ id: "run-0", state: "done", finished_at: FINISHED }));
    render(<SmartScanPanel host={host} runId="run-0" onRunStarted={onRunStarted} onClose={onClose} onScanStarted={vi.fn()} />);
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
    expect(screen.getByRole("dialog")).toHaveTextContent("Finished in");
    await userEvent.click(screen.getByRole("button", { name: "Scan again" }));
    expect(start).toHaveBeenCalledWith("host-1");
    expect(onRunStarted).toHaveBeenCalledOnce();
  });
});

describe("SmartScanPanel without a run", () => {
  it("shows a skeleton while loading", () => {
    renderPanel(undefined, { isLoading: true });
    expect(screen.getByRole("dialog").querySelector(".animate-pulse")).not.toBeNull();
  });

  it("says a host has no run", () => {
    renderPanel(null);
    expect(screen.getByText("This host has no Smart Scan yet.")).toBeInTheDocument();
  });

  it("says that the report of a given run is gone", () => {
    mockRun(null);
    render(<SmartScanPanel host={host} runId="run-0" onClose={onClose} onScanStarted={vi.fn()} />);
    expect(useSmartScanRun).toHaveBeenCalledWith("host-1", "run-0");
    expect(screen.getByText("The report of this Smart Scan is no longer stored.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /stop|try again/i })).toBeNull();
  });

  it("offers another try when loading failed", async () => {
    renderPanel(undefined, { isError: true, error: new ApiError(500, { message: "db down" }) });
    expect(screen.getByText("Could not load this Smart Scan. db down")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(refetch).toHaveBeenCalled();
  });

  it("keeps the last report when an update failed", () => {
    renderPanel(smartRun(), { isError: true, error: new ApiError(500, { message: "db down" }) });
    expect(screen.getByText("Could not update this Smart Scan. db down")).toBeInTheDocument();
    expect(stage(PORTS)).toBeInTheDocument();
  });
});
