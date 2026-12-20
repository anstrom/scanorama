import { useState } from "react";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/errors";
import {
  useHostAddressCandidates,
  useDecideHostAddressCandidate,
} from "../../api/hooks/use-host-address-candidates";
import { useCan } from "../../lib/permissions";
import { renderWithRouter } from "../../test/utils";
import { AddressCandidatesSection } from "./address-candidates-section";

vi.mock("../../api/hooks/use-host-address-candidates", () => ({
  useHostAddressCandidates: vi.fn(),
  useDecideHostAddressCandidate: vi.fn(),
}));
vi.mock("../../lib/permissions", () => ({ useCan: vi.fn() }));
const mockCandidates = vi.mocked(useHostAddressCandidates);
const mockDecide = vi.mocked(useDecideHostAddressCandidate);
const mockCan = vi.mocked(useCan);
const mutateAsync = vi.fn();
const decideResult = (isPending = false) =>
  ({ mutateAsync, isPending }) as unknown as ReturnType<typeof useDecideHostAddressCandidate>;

const first = {
  observation_kind: "scan",
  run_id: "run-1",
  observer_kind: "server",
  observer_id: "server-id-123",
  observer_name: "Scanorama server",
  observed_at: "2026-01-01T01:00:00Z",
};
const latest = {
  observation_kind: "discovery",
  run_id: "run-2",
  observer_kind: "agent",
  observer_id: "agent-id-456",
  observer_name: "lab-agent",
  observed_at: "2026-03-01T02:30:00Z",
};
const candidate = {
  id: "cand-1",
  ip_address: "192.0.2.10",
  incumbent_mac: "02:00:00:00:00:01",
  candidate_mac: "02:00:00:00:00:02",
  incumbent_device_id: "device-uuid-1",
  incumbent_changed: false,
  report_count: 4,
  first_report: first,
  latest_report: latest,
};

function result(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
    data: { data: [candidate], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useHostAddressCandidates>;
}

const region = () => screen.getByRole("region", { name: "Conflicting MAC reports" });

describe("AddressCandidatesSection", () => {
  beforeEach(() => {
    mockCandidates.mockReset().mockReturnValue(result());
    mockCan.mockReset().mockReturnValue(false);
    mutateAsync.mockReset().mockResolvedValue(undefined);
    mockDecide.mockReset().mockReturnValue(decideResult());
  });

  it("shows both MACs, the report count and the first and latest observers", async () => {
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 1);
    const section = within(region());
    expect(section.getByText(/held separately/)).toBeInTheDocument();
    expect(section.getByText(/does not prove that another device took over/)).toBeInTheDocument();
    const row = within(section.getByRole("listitem"));
    expect(row.getByText("192.0.2.10")).toBeInTheDocument();
    expect(row.getByText("Stored MAC at the time").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
    expect(row.getByText("Reported MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
    expect(row.getByText("Reports").nextElementSibling).toHaveTextContent("4");
    const firstLine = row.getByText("First report").nextElementSibling as HTMLElement;
    expect(firstLine).toHaveTextContent("Scanorama server");
    expect(firstLine).toHaveTextContent("scan");
    expect(firstLine.querySelector("time")).toHaveAttribute("datetime", first.observed_at);
    expect(firstLine.querySelector("time")).toHaveTextContent(new Date(first.observed_at).toLocaleString());
    const latestLine = row.getByText("Latest report").nextElementSibling as HTMLElement;
    expect(latestLine).toHaveTextContent("lab-agent (agent)");
    expect(latestLine).toHaveTextContent("discovery");
    expect(latestLine.querySelector("time")).toHaveAttribute("datetime", latest.observed_at);
    expect(row.queryByText(/changed since this comparison/)).not.toBeInTheDocument();
  });

  it("is read-only without hosts write access and exposes no raw IDs", async () => {
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    const section = region();
    expect(within(section).queryByRole("link")).not.toBeInTheDocument();
    expect(within(section).queryByRole("button")).not.toBeInTheDocument();
    for (const id of ["cand-1", "device-uuid-1", "run-1", "run-2", "server-id-123", "agent-id-456"]) {
      expect(section.innerHTML).not.toContain(id);
    }
  });

  it("shows a single report once", async () => {
    mockCandidates.mockReturnValue(result({
      data: {
        data: [{ ...candidate, report_count: 1, first_report: first, latest_report: first }],
        pagination: { total_pages: 1 },
      },
    }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText("Reported by").nextElementSibling).toHaveTextContent("Scanorama server");
    expect(row.queryByText("First report")).not.toBeInTheDocument();
    expect(row.queryByText("Latest report")).not.toBeInTheDocument();
    expect(row.getAllByText("Scanorama server")).toHaveLength(1);
  });

  it("warns when the host's identity changed since the report", async () => {
    mockCandidates.mockReturnValue(result({
      data: { data: [{ ...candidate, incumbent_changed: true }], pagination: { total_pages: 1 } },
    }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.getByText("Host identity changed since this comparison.")).toBeInTheDocument();
  });

  it("renders nothing when the first page is empty", async () => {
    mockCandidates.mockReturnValue(result({ data: { data: [], pagination: { total_pages: 0 } } }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.queryByRole("region", { name: "Conflicting MAC reports" })).not.toBeInTheDocument();
  });

  it("shows a skeleton while loading", async () => {
    mockCandidates.mockReturnValue(result({ isLoading: true, data: undefined }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(region().querySelector(".animate-pulse")).toBeInTheDocument();
  });

  it("reports an error and retries", async () => {
    const refetch = vi.fn();
    mockCandidates.mockReturnValue(result({ isError: true, data: undefined, refetch }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(within(region()).getByRole("alert")).toHaveTextContent("Could not load conflicting MAC reports.");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalled();
  });

  it("pages through candidates and returns to page one if the results shrink", async () => {
    mockCandidates.mockImplementation((_host, page) =>
      result({
        data: page === 1
          ? { data: [candidate], pagination: { total_pages: 2 } }
          : { data: [], pagination: { total_pages: 1 } },
      }),
    );
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 2);
    expect(screen.getByText(/This page has no reports/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Return to first page" }));
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 1);
    expect(screen.getByRole("listitem")).toHaveTextContent("192.0.2.10");
  });

  describe("keep separate", () => {
    const hostId = "a1111111-1111-4111-8111-111111111111";
    const versioned = { ...candidate, evidence_version: "v1" };
    const show = (c: object) =>
      mockCandidates.mockReturnValue(result({ data: { data: [c], pagination: { total_pages: 1 } } }));
    const keepButton = () => screen.queryByRole("button", { name: "Keep 02:00:00:00:00:02 separate" });
    const confirm = () => screen.getByRole("button", { name: "Confirm keep separate" });

    beforeEach(() => {
      mockCan.mockReturnValue(true);
      show(versioned);
    });

    it.each([
      ["admin", true],
      ["operator", false],
      ["readonly", false],
    ])("asks for hosts write access, which %s has: %s", async (role, allowed) => {
      const { roleAllows } = await vi.importActual<typeof import("../../lib/permissions")>(
        "../../lib/permissions",
      );
      mockCan.mockImplementation((method, path) => roleAllows(role, method, path));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(mockCan).toHaveBeenCalledWith("POST", `/hosts/${hostId}/address-candidates`);
      expect(!!keepButton()).toBe(allowed);
    });

    it.each([
      ["the stored MAC or device link changed", { incumbent_changed: true }],
      ["there is no version", { evidence_version: undefined }],
      ["there is no ID", { id: undefined }],
    ])("offers no action when %s", async (_name, overrides) => {
      show({ ...versioned, merge_available: true, ...overrides });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(within(region()).queryByRole("button")).not.toBeInTheDocument();
    });

    it("previews the address and both MACs, states what stays, and sends the shown version", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      const form = within(screen.getByRole("form", { name: "Keep this report separate?" }));
      expect(form.getByText("Address").nextElementSibling).toHaveTextContent("192.0.2.10");
      expect(form.getByText("Stored MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
      expect(form.getByText("Reported MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
      const text = form.getByText(/stored host/).textContent;
      expect(text).toMatch(/stored host, its manual settings and its device link stay as they are/);
      expect(text).toMatch(/keeps reports of this MAC separate/);
      expect(text).toMatch(/creates no second host at this address/);
      expect(text).toMatch(/asked again about this MAC unless the stored MAC or device link changes/);
      // The evidence stays visible while confirming.
      expect(screen.getByText("Latest report")).toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();

      await userEvent.click(confirm());
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId, candidateId: "cand-1", action: "keep_separate", evidenceVersion: "v1",
      });
      expect(await screen.findByText("Report kept separate.")).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
    });

    it("cancels without deciding", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it("withdraws an open confirmation when a refresh changes the comparison", async () => {
      function Refreshing() {
        const [, refresh] = useState(0);
        return (
          <>
            <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
            <AddressCandidatesSection hostId={hostId} />
          </>
        );
      }
      await renderWithRouter(<Refreshing />);
      const refresh = () => userEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await userEvent.click(keepButton()!);
      await refresh();
      expect(screen.getByRole("form")).toBeInTheDocument();

      show({ ...versioned, evidence_version: "v2" });
      await refresh();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("This report changed while you were reviewing it.");

      // The original evidence coming back does not reopen the form.
      show(versioned);
      await refresh();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();

      show({ ...versioned, evidence_version: "v2" });
      await refresh();
      await userEvent.click(keepButton()!);
      await userEvent.click(confirm());
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ evidenceVersion: "v2" }));
    });

    it("withdraws an open confirmation when the stored MAC changes", async () => {
      function Refreshing() {
        const [, refresh] = useState(0);
        return (
          <>
            <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
            <AddressCandidatesSection hostId={hostId} />
          </>
        );
      }
      await renderWithRouter(<Refreshing />);
      await userEvent.click(keepButton()!);
      show({ ...versioned, incumbent_changed: true });
      await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(keepButton()).not.toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it.each([409, 404])("closes and asks for another look on a %i", async (status) => {
      mutateAsync.mockRejectedValue(new ApiError(status, { message: "changed" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      await userEvent.click(confirm());
      expect(await screen.findByText(/This report changed\. Check the latest details/)).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.queryByText("Report kept separate.")).not.toBeInTheDocument();
    });

    it("keeps the confirmation open with the server's message on another failure", async () => {
      mutateAsync.mockRejectedValue(new ApiError(500, { message: "database unavailable" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      await userEvent.click(confirm());
      expect(await within(screen.getByRole("form")).findByRole("alert")).toHaveTextContent("database unavailable");
      expect(screen.queryByText("Report kept separate.")).not.toBeInTheDocument();
    });

    it("sends one decision for a double click and blocks submits while saving", async () => {
      let resolve!: () => void;
      mutateAsync.mockReturnValue(new Promise<void>((done) => { resolve = done; }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      await userEvent.dblClick(confirm());
      expect(mutateAsync).toHaveBeenCalledOnce();
      resolve();
      expect(await screen.findByText("Report kept separate.")).toBeInTheDocument();
    });

    it("disables the confirmation while the decision is pending", async () => {
      mockDecide.mockReturnValue(decideResult(true));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(keepButton()!);
      expect(confirm()).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    });
  });
  describe("merge", () => {
    const hostId = "a1111111-1111-4111-8111-111111111111";
    const mergeable = {
      ...candidate,
      evidence_version: "v1",
      merge_available: true,
      incumbent_vendor: "Old Vendor Inc",
      merge_vendor: "New Vendor Ltd",
    };
    const show = (c: object) =>
      mockCandidates.mockReturnValue(result({ data: { data: [c], pagination: { total_pages: 1 } } }));
    const mergeButton = () => screen.queryByRole("button", { name: "Merge 02:00:00:00:00:02 into this host" });
    const keepButton = () => screen.queryByRole("button", { name: "Keep 02:00:00:00:00:02 separate" });
    const confirm = () => screen.getByRole("button", { name: "Confirm merge" });
    const form = () => within(screen.getByRole("form", { name: "Merge this report into this host?" }));

    beforeEach(() => {
      mockCan.mockReturnValue(true);
      show(mergeable);
    });

    it("offers Merge beside Keep separate when the server allows it", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(mergeButton()).toBeInTheDocument();
      expect(keepButton()).toBeInTheDocument();
      expect(screen.queryByText(/can’t be merged/)).not.toBeInTheDocument();
    });

    it("offers neither action without hosts write access", async () => {
      mockCan.mockReturnValue(false);
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(within(region()).queryByRole("button")).not.toBeInTheDocument();
    });

    it("keeps Keep separate and explains why when merging is unavailable", async () => {
      show({ ...mergeable, merge_available: false });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(mergeButton()).not.toBeInTheDocument();
      expect(screen.getByText(/This reported MAC can’t be merged into this host/)).toBeInTheDocument();
      await userEvent.click(keepButton()!);
      await userEvent.click(screen.getByRole("button", { name: "Confirm keep separate" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ action: "keep_separate" }));
    });

    it("hides Merge without a reported availability", async () => {
      show({ ...mergeable, merge_available: undefined });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(mergeButton()).not.toBeInTheDocument();
      expect(keepButton()).toBeInTheDocument();
    });

    it("previews both MACs, the vendor outcome, the device and what the merge keeps", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      const f = form();
      expect(f.getByText("Address").nextElementSibling).toHaveTextContent("192.0.2.10");
      expect(f.getByText("Stored MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
      expect(f.getByText("Reported MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
      expect(f.getByText("Vendor now").nextElementSibling).toHaveTextContent("Old Vendor Inc");
      expect(f.getByText("Vendor after merge").nextElementSibling).toHaveTextContent("New Vendor Ltd");
      expect(f.getByRole("link", { name: "Linked device" })).toHaveAttribute("href", "/devices/device-uuid-1");
      const preview = f.getByRole("list").textContent;
      expect(preview).toMatch(/same device as this host and updates this host’s MAC/);
      expect(preview).toMatch(/Accepts all 4 reviewed reports, with their original observers and times/);
      expect(preview).toMatch(/Keeps this host’s ID, manual settings, confirmed device link and other history/);
      expect(preview).toMatch(/linked device also remembers 02:00:00:00:00:02/);
      expect(preview).toMatch(/Creates no new host or device/);
      expect(mutateAsync).not.toHaveBeenCalled();

      await userEvent.click(confirm());
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId, candidateId: "cand-1", action: "merge", evidenceVersion: "v1",
      });
      expect(await screen.findByText("Reported MAC merged into this host.")).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
    });

    it("shows an unknown vendor and no device when the server reports none", async () => {
      show({
        ...mergeable,
        report_count: 1,
        incumbent_vendor: undefined,
        merge_vendor: undefined,
        incumbent_device_id: undefined,
      });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      const f = form();
      expect(f.getByText("Vendor now").nextElementSibling).toHaveTextContent("Unknown");
      expect(f.getByText("Vendor after merge").nextElementSibling).toHaveTextContent("Unknown");
      expect(f.queryByText("Device")).not.toBeInTheDocument();
      const preview = f.getByRole("list").textContent;
      expect(preview).toMatch(/Accepts the 1 reviewed report,/);
      expect(preview).not.toMatch(/device link/);
      expect(preview).not.toMatch(/linked device/);
    });

    it("withdraws an open merge when the server stops offering it", async () => {
      function Refreshing() {
        const [, refresh] = useState(0);
        return (
          <>
            <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
            <AddressCandidatesSection hostId={hostId} />
          </>
        );
      }
      await renderWithRouter(<Refreshing />);
      await userEvent.click(mergeButton()!);
      show({ ...mergeable, merge_available: false });
      await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("This report changed while you were reviewing it.");
      expect(mergeButton()).not.toBeInTheDocument();
      expect(keepButton()).toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it("withdraws an open merge when a refresh changes the comparison", async () => {
      function Refreshing() {
        const [, refresh] = useState(0);
        return (
          <>
            <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
            <AddressCandidatesSection hostId={hostId} />
          </>
        );
      }
      await renderWithRouter(<Refreshing />);
      await userEvent.click(mergeButton()!);
      show({ ...mergeable, evidence_version: "v2" });
      await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      show(mergeable);
      await userEvent.click(screen.getByRole("button", { name: "Refresh" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it.each([409, 404])("closes and asks for another look on a %i", async (status) => {
      mutateAsync.mockRejectedValue(new ApiError(status, { message: "changed" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      await userEvent.click(confirm());
      expect(await screen.findByText(/This report changed\. Check the latest details/)).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.queryByText("Reported MAC merged into this host.")).not.toBeInTheDocument();
    });

    it("keeps the confirmation open with the server's message on another failure", async () => {
      mutateAsync.mockRejectedValue(new ApiError(500, { message: "database unavailable" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      await userEvent.click(confirm());
      expect(await within(screen.getByRole("form")).findByRole("alert")).toHaveTextContent("database unavailable");
    });

    it("sends one merge for a double click", async () => {
      let resolve!: () => void;
      mutateAsync.mockReturnValue(new Promise<void>((done) => { resolve = done; }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      await userEvent.dblClick(confirm());
      expect(mutateAsync).toHaveBeenCalledOnce();
      resolve();
      expect(await screen.findByText("Reported MAC merged into this host.")).toBeInTheDocument();
    });

    it("disables the merge confirmation while pending", async () => {
      mockDecide.mockReturnValue(decideResult(true));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(mergeButton()!);
      expect(confirm()).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    });
  });
});
