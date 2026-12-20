import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostIdentityDecisions } from "../../api/hooks/use-host-identity-matches";
import { renderWithRouter } from "../../test/utils";
import { IdentityDecisionHistory } from "./identity-decision-history";

vi.mock("../../api/hooks/use-host-identity-matches", () => ({
  useHostIdentityDecisions: vi.fn(),
}));

const mockDecisions = vi.mocked(useHostIdentityDecisions);
const merged = {
  id: "d1",
  action: "merge",
  actor_kind: "oidc",
  decided_at: "2026-03-02T10:15:00Z",
  created_device: false,
  result_device_id: "device-1",
  result_device_name: "Office printer",
  selected: { host_id: "host-a", ip_address: "192.0.2.5" },
  other: {
    host_id: "host-b",
    ip_address: "192.0.2.10",
    device_id: "device-1",
    device_name: "Office printer",
  },
  shared: [{ kind: "name", values: ["printer.local"] }],
  differences: [
    { kind: "mac", values: ["02:00:00:00:01:23"], other_values: ["02:00:00:00:02:34"] },
  ],
};
const keptSeparate = {
  id: "d2",
  action: "keep_separate",
  actor_kind: "api_key",
  decided_at: "2026-02-01T08:00:00Z",
  superseded_at: "2026-03-02T10:15:00Z",
  created_device: false,
  selected: { host_id: "host-a", ip_address: "192.0.2.5", device_id: "device-2", device_name: "Lab switch" },
  other: { host_id: "host-c", ip_address: "192.0.2.30", device_id: "device-3" },
  shared: [{ kind: "ssh_key", values: ["SHA256:abc"] }],
  differences: [],
};

function historyResult(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    data: { data: [merged], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useHostIdentityDecisions>;
}
const show = (...decisions: object[]) =>
  mockDecisions.mockReturnValue(historyResult({ data: { data: decisions } }));
const toggle = () => screen.getByRole("button", { name: "Address decision history" });

async function openHistory() {
  const view = await renderWithRouter(<IdentityDecisionHistory hostId="host-a" />);
  await userEvent.click(toggle());
  return view;
}

describe("IdentityDecisionHistory", () => {
  beforeEach(() => {
    mockDecisions.mockReset().mockReturnValue(historyResult());
  });

  it("stays collapsed and unfetched until opened, and collapses again", async () => {
    await renderWithRouter(<IdentityDecisionHistory hostId="host-a" />);
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    expect(mockDecisions).not.toHaveBeenCalled();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();

    await userEvent.click(toggle());
    expect(toggle()).toHaveAttribute("aria-expanded", "true");
    expect(mockDecisions).toHaveBeenCalledWith("host-a", 1);
    expect(screen.getByRole("list", { name: "Address decisions" })).toBeInTheDocument();

    await userEvent.click(toggle());
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });

  it("shows a merge's outcome, both addresses with their prior owners, the reviewer type and the time", async () => {
    await openHistory();
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText(/^Merged into/)).toHaveTextContent("Merged into device Office printer");
    expect(row.getByText("Before this decision")).toBeInTheDocument();
    expect(row.getByText("This host", { selector: "dl.grid > dt" }).nextElementSibling)
      .toHaveTextContent("192.0.2.5, no device");
    expect(row.getByText("Other host").nextElementSibling)
      .toHaveTextContent("192.0.2.10, device Office printer");
    expect(row.getByText(/Reviewer type/)).toHaveTextContent("Reviewer type OIDC user");
    const times = screen.getByRole("listitem").querySelectorAll("time");
    expect(times).toHaveLength(1);
    expect(times[0]).toHaveAttribute("datetime", merged.decided_at);
    expect(times[0]).toHaveTextContent(new Date(merged.decided_at).toLocaleString());
  });

  it("shows shared evidence and each side of a difference", async () => {
    await openHistory();
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText("Shared name").nextElementSibling).toHaveTextContent("printer.local");
    const difference = row.getByText("MAC address differs").parentElement!;
    expect(within(difference).getByText("This host").parentElement)
      .toHaveTextContent("02:00:00:00:01:23");
    expect(within(difference).getByText("192.0.2.10").parentElement)
      .toHaveTextContent("02:00:00:00:02:34");
  });

  it("says when a merge created the device", async () => {
    show(
      { ...merged, created_device: true, result_device_name: "Lab printer", other: { ip_address: "192.0.2.10" } },
      { ...merged, id: "d3", created_device: true, result_device_id: undefined, result_device_name: undefined },
      { ...merged, id: "d4", result_device_name: undefined },
      { ...merged, id: "d5", result_device_id: undefined, result_device_name: undefined },
    );
    await openHistory();
    const rows = screen.getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Merged into new device Lab printer");
    expect(within(rows[0]).getByText("Other host").nextElementSibling)
      .toHaveTextContent("192.0.2.10, no device");
    expect(within(rows[1]).getByText("Merged into a new device")).toBeInTheDocument();
    expect(rows[2]).toHaveTextContent("Merged into device device-1");
    expect(within(rows[3]).getByText("Merged")).toBeInTheDocument();
  });

  it("marks a superseded decision without calling any other decision current", async () => {
    show(merged, keptSeparate);
    await openHistory();
    const [latest, superseded] = screen.getAllByRole("listitem");
    expect(within(superseded).getByText("Kept separate")).toBeInTheDocument();
    expect(within(superseded).getByText("This host").nextElementSibling)
      .toHaveTextContent("192.0.2.5, device Lab switch");
    // A device without a recorded name falls back to its ID.
    expect(within(superseded).getByText("Other host").nextElementSibling)
      .toHaveTextContent("192.0.2.30, device device-3");
    expect(within(superseded).getByText("Shared SSH key fingerprint")).toBeInTheDocument();
    expect(within(superseded).queryByText(/differs/)).not.toBeInTheDocument();
    const note = within(superseded).getByText(/Reviewer type/);
    expect(note).toHaveTextContent("Reviewer type API key · Superseded");
    expect(note.querySelector("time")).toHaveAttribute("datetime", keptSeparate.superseded_at);

    expect(latest).not.toHaveTextContent(/superseded/i);
    expect(screen.getByRole("list")).not.toHaveTextContent(/current|active|in effect/i);
  });

  it("distinguishes devices with the same saved name", async () => {
    const one = "12345678-0000-4000-8000-000000000001";
    const two = "87654321-0000-4000-8000-000000000002";
    show({
      ...keptSeparate,
      selected: { ...keptSeparate.selected, device_id: one, device_name: "Printer" },
      other: { ...keptSeparate.other, device_id: two, device_name: "Printer" },
    });
    await openHistory();
    expect(screen.getAllByText("Printer")).toHaveLength(2);
    expect(screen.getByTitle(one)).toHaveTextContent("12345678");
    expect(screen.getByTitle(two)).toHaveTextContent("87654321");
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("tolerates a record with missing fields", async () => {
    show({ id: "d9" });
    await openHistory();
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText("This host").nextElementSibling).toHaveTextContent("—, no device");
    expect(row.getByText("Other host").nextElementSibling).toHaveTextContent("—, no device");
    expect(row.getByText(/Reviewer type/)).toHaveTextContent("Reviewer type unknown");
    expect(screen.getByRole("listitem").querySelector("time")).not.toBeInTheDocument();
  });

  it("is read-only: no links to hosts or devices and no actions", async () => {
    show(merged, keptSeparate);
    await openHistory();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button")).toEqual([toggle()]);
  });

  it("displays recorded text without interpreting markup", async () => {
    const name = "<img src=x onerror=alert(1)>";
    show({ ...merged, result_device_name: name, other: { ...merged.other, device_name: name } });
    await openHistory();
    expect(screen.getAllByText(name)).toHaveLength(2);
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
  });

  it("pages through decisions and returns to page one if the results shrink", async () => {
    mockDecisions.mockImplementation((_host, page) =>
      historyResult({
        data: page === 1
          ? { data: [merged], pagination: { total_pages: 2 } }
          : { data: [], pagination: { total_pages: 1 } },
      }),
    );
    await openHistory();
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockDecisions).toHaveBeenLastCalledWith("host-a", 2);
    expect(screen.getByText("This page has no decisions.")).toBeInTheDocument();
    expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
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
    expect(screen.queryByText("No address decisions recorded.")).not.toBeInTheDocument();
  });

  it("shows an empty state without pagination", async () => {
    show();
    await openHistory();
    expect(screen.getByText("No address decisions recorded.")).toBeInTheDocument();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
    expect(screen.getAllByRole("button")).toEqual([toggle()]);
  });

  it("offers a retry when loading fails", async () => {
    const refetch = vi.fn();
    mockDecisions.mockReturnValue(historyResult({ isError: true, data: undefined, refetch }));
    await openHistory();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load address decisions.");
    expect(screen.queryByText("No address decisions recorded.")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });
});
