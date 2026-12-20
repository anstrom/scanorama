import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostAddressDecisions } from "../../api/hooks/use-host-address-candidates";
import { renderWithRouter } from "../../test/utils";
import { AddressDecisionHistory } from "./address-decision-history";

vi.mock("../../api/hooks/use-host-address-candidates", () => ({
  useHostAddressDecisions: vi.fn(),
}));

const mockDecisions = vi.mocked(useHostAddressDecisions);
const keptSeparate = {
  candidate_id: "cand-1",
  ip_address: "192.0.2.10",
  incumbent_device_id: "12345678-0000-4000-8000-000000000001",
  action: "keep_separate",
  incumbent_mac: "02:00:00:00:00:01",
  candidate_mac: "02:00:00:00:00:02",
  report: {
    observation_kind: "discovery",
    run_id: "run-2",
    observer_kind: "agent",
    observer_id: "agent-id-456",
    observer_name: "lab-agent",
    observed_at: "2026-03-01T02:30:00Z",
  },
  actor_kind: "oidc",
  decided_at: "2026-03-02T10:15:00Z",
};

function historyResult(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
    data: { data: [keptSeparate], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useHostAddressDecisions>;
}
const show = (...decisions: object[]) =>
  mockDecisions.mockReturnValue(historyResult({ data: { data: decisions } }));
const toggle = () => screen.getByRole("button", { name: "MAC decision history" });
const term = (row: HTMLElement, label: string) =>
  within(row).getByText(label, { selector: "dt" }).nextElementSibling;

async function openHistory() {
  const view = await renderWithRouter(<AddressDecisionHistory hostId="host-a" />);
  await userEvent.click(toggle());
  return view;
}

describe("AddressDecisionHistory", () => {
  beforeEach(() => {
    mockDecisions.mockReset().mockReturnValue(historyResult());
  });

  it("stays collapsed and unfetched until opened, and collapses again", async () => {
    await renderWithRouter(<AddressDecisionHistory hostId="host-a" />);
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    expect(mockDecisions).not.toHaveBeenCalled();

    await userEvent.click(toggle());
    expect(toggle()).toHaveAttribute("aria-expanded", "true");
    expect(mockDecisions).toHaveBeenCalledWith("host-a", 1);
    expect(screen.getByRole("list", { name: "MAC decisions" })).toBeInTheDocument();

    await userEvent.click(toggle());
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });

  it("shows the action, address, both MACs, the device, the report and the decision", async () => {
    await openHistory();
    const row = screen.getByRole("listitem");
    expect(within(row).getByText("Kept separate")).toBeInTheDocument();
    expect(term(row, "Address")).toHaveTextContent("192.0.2.10");
    expect(term(row, "Stored MAC at the time")).toHaveTextContent("02:00:00:00:00:01");
    expect(term(row, "Reported MAC")).toHaveTextContent("02:00:00:00:00:02");
    expect(term(row, "Device at the time")).toHaveTextContent(keptSeparate.incumbent_device_id);

    const report = term(row, "Reported by")!;
    expect(report).toHaveTextContent("lab-agent (agent) · discovery");
    expect(report.querySelector("time")).toHaveAttribute("datetime", keptSeparate.report.observed_at);

    // The decision time is kept apart from the report time.
    const decided = within(row).getByText(/^Decided/);
    expect(decided.querySelector("time")).toHaveAttribute("datetime", keptSeparate.decided_at);
    expect(decided).toHaveTextContent(new Date(keptSeparate.decided_at).toLocaleString());
    expect(within(row).getByText(/Reviewer type/)).toHaveTextContent("Reviewer type OIDC user");
  });

  it("names every recorded action", async () => {
    show(
      keptSeparate,
      { ...keptSeparate, candidate_id: "cand-2", action: "merge" },
      { ...keptSeparate, candidate_id: "cand-3", action: "replace" },
    );
    await openHistory();
    const rows = screen.getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Kept separate");
    expect(rows[1]).toHaveTextContent("Merged into this host");
    expect(rows[2]).toHaveTextContent("Replaced this host at the address");
  });

  it("shows the replacement host as recorded text, never a link", async () => {
    const replacementId = "33333333-4444-4555-8666-777777777777";
    show(
      { ...keptSeparate, candidate_id: "cand-3", action: "replace", replacement_host_id: replacementId },
      keptSeparate,
    );
    await openHistory();
    const [replaced, kept] = screen.getAllByRole("listitem");
    expect(term(replaced, "New host at the time")).toHaveTextContent(replacementId);
    expect(within(replaced).queryByRole("link")).not.toBeInTheDocument();
    expect(within(kept).queryByText("New host at the time")).not.toBeInTheDocument();
  });

  it("keeps separate snapshots for different candidates at the same address", async () => {
    show(keptSeparate, { ...keptSeparate, candidate_id: "cand-2", decided_at: "2026-01-01T00:00:00Z", incumbent_mac: "" });
    await openHistory();
    const rows = screen.getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(term(rows[1], "Stored MAC at the time")).toHaveTextContent("Unknown");
  });

  it("tolerates a record with missing fields", async () => {
    show({ candidate_id: "cand-9" });
    await openHistory();
    const row = screen.getByRole("listitem");
    expect(within(row).getByText("Unknown decision")).toBeInTheDocument();
    expect(term(row, "Address")).toHaveTextContent("—");
    expect(term(row, "Stored MAC at the time")).toHaveTextContent("Unknown");
    expect(term(row, "Reported MAC")).toHaveTextContent("—");
    expect(within(row).queryByText("Device at the time")).not.toBeInTheDocument();
    expect(within(row).queryByText("Reported by")).not.toBeInTheDocument();
    expect(within(row).getByText(/Reviewer type/)).toHaveTextContent("Reviewer type unknown");
    expect(row.querySelector("time")).not.toBeInTheDocument();
  });

  it("is read-only: no links and no actions", async () => {
    await openHistory();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button")).toEqual([toggle()]);
  });

  it("displays recorded text without interpreting markup", async () => {
    const name = "<img src=x onerror=alert(1)>";
    show({ ...keptSeparate, report: { ...keptSeparate.report, observer_name: name } });
    await openHistory();
    expect(screen.getByText(name)).toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
  });

  it("pages through decisions and returns to page one if the results shrink", async () => {
    mockDecisions.mockImplementation((_host, page) =>
      historyResult({
        data: page === 1
          ? { data: [keptSeparate], pagination: { total_pages: 2 } }
          : { data: [], pagination: { total_pages: 1 } },
      }),
    );
    await openHistory();
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockDecisions).toHaveBeenLastCalledWith("host-a", 2);
    expect(screen.getByText("This page has no decisions.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Return to first page" }));
    expect(mockDecisions).toHaveBeenLastCalledWith("host-a", 1);
    expect(screen.getByRole("listitem")).toBeInTheDocument();
  });

  it("hides pagination when everything fits on one page", async () => {
    await openHistory();
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
  });

  it("shows a skeleton without an empty state while loading", async () => {
    mockDecisions.mockReturnValue(historyResult({ isLoading: true, data: undefined }));
    const { container } = await openHistory();
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByText("No MAC decisions recorded.")).not.toBeInTheDocument();
  });

  it("shows an empty state without pagination", async () => {
    show();
    await openHistory();
    expect(screen.getByText("No MAC decisions recorded.")).toBeInTheDocument();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button")).toEqual([toggle()]);
  });

  it("offers a retry when loading fails", async () => {
    const refetch = vi.fn();
    mockDecisions.mockReturnValue(historyResult({ isError: true, data: undefined, refetch }));
    await openHistory();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load MAC decisions.");
    expect(screen.queryByText("No MAC decisions recorded.")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });
});
