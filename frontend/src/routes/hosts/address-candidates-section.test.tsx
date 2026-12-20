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
      data: {
        data: [{ ...candidate, incumbent_changed: true, incumbent_first_report: first }],
        pagination: { total_pages: 1 },
      },
    }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.getByText("Host identity changed since this comparison.")).toBeInTheDocument();
    const stored = screen.getByLabelText("Stored MAC evidence");
    expect(within(stored).getByText("Accepted sightings").nextElementSibling)
      .toHaveTextContent("Sightings unavailable after an identity change.");
    expect(within(stored).queryByText("Accepted sighting")).not.toBeInTheDocument();
  });

  describe("stored and reported evidence", () => {
    const sides = () => {
      const row = screen.getByRole("listitem");
      return {
        stored: within(within(row).getByLabelText("Stored MAC evidence")),
        reported: within(within(row).getByLabelText("Reported MAC evidence")),
      };
    };
    const withCandidate = (overrides: object) => mockCandidates.mockReturnValue(result({
      data: { data: [{ ...candidate, ...overrides }], pagination: { total_pages: 1 } },
    }));

    it("shows the stored MAC's first and latest accepted sightings beside the reports", async () => {
      withCandidate({
        incumbent_first_report: { ...first, run_id: "accepted-1", observer_name: "Original server" },
        incumbent_latest_report: { ...latest, run_id: "accepted-2", observer_name: "Office" },
      });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      const { stored, reported } = sides();
      expect(stored.getByText("Stored MAC at the time").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
      const firstLine = stored.getByText("First accepted").nextElementSibling as HTMLElement;
      expect(firstLine).toHaveTextContent("Original server");
      expect(firstLine).toHaveTextContent("scan");
      expect(firstLine.querySelector("time")).toHaveAttribute("datetime", first.observed_at);
      const latestLine = stored.getByText("Latest accepted").nextElementSibling as HTMLElement;
      expect(latestLine).toHaveTextContent("Office (agent)");
      expect(reported.getByText("lab-agent")).toBeInTheDocument();
      expect(latestLine.querySelector("time")).toHaveAttribute("datetime", latest.observed_at);
      expect(reported.getByText("Reported MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
      expect(reported.getByText("First report")).toBeInTheDocument();
      expect(reported.queryByText(/accepted/i)).not.toBeInTheDocument();
    });

    it("shows one accepted sighting when first and latest are the same run and kind", async () => {
      withCandidate({ incumbent_first_report: first, incumbent_latest_report: { ...first } });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      const { stored } = sides();
      expect(stored.getByText("Accepted sighting").nextElementSibling).toHaveTextContent("Scanorama server");
      expect(stored.queryByText("First accepted")).not.toBeInTheDocument();
      expect(stored.queryByText("Latest accepted")).not.toBeInTheDocument();
    });

    it("keeps two sightings from one run when the observation kind differs", async () => {
      withCandidate({
        incumbent_first_report: first,
        incumbent_latest_report: { ...first, observation_kind: "enrichment" },
      });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      const { stored } = sides();
      expect(stored.getByText("First accepted").nextElementSibling).toHaveTextContent("scan");
      expect(stored.getByText("Latest accepted").nextElementSibling).toHaveTextContent("enrichment");
    });

    it("says when the stored MAC has no matching sighting available", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      expect(sides().stored.getByText("Accepted sightings").nextElementSibling)
        .toHaveTextContent("No matching sighting available.");
    });

    it("says when there is no stored MAC to compare", async () => {
      withCandidate({ incumbent_mac: undefined });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      const { stored } = sides();
      expect(stored.getByText("Stored MAC at the time").nextElementSibling).toHaveTextContent("None");
      expect(stored.getByText("Accepted sightings").nextElementSibling).toHaveTextContent("No stored MAC to compare.");
    });

    it("marks the reporter unknown when no report details are available", async () => {
      withCandidate({ first_report: undefined, latest_report: undefined, report_count: 2 });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      expect(sides().reported.getByText("Reported by").nextElementSibling).toHaveTextContent("Unknown");
    });

    it("shows the latest report alone when only it is known", async () => {
      withCandidate({ first_report: undefined, latest_report: latest });
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      const { reported } = sides();
      expect(reported.getByText("Reported by").nextElementSibling).toHaveTextContent("lab-agent");
      expect(reported.queryByText("First report")).not.toBeInTheDocument();
    });
  });

  describe("current host settings", () => {
    const host = {
      id: "a",
      device_id: "device-uuid-9",
      device_name: "Edge box",
      custom_name: "Core router",
      tags: ["infra", "lab"],
      os_source: "manual" as const,
      os_name: "OpenWrt 23",
      device_type: "access_point" as const,
      device_type_source: "manual" as const,
      ignore_scanning: true,
    };
    const networks = [
      { id: "n1", cidr: "10.0.0.0/24", name: "dmz" },
      { id: "n2", cidr: "10.0.0.0/16" },
      { id: "n3", cidr: "10.0.0.0/8", name: "corp" },
      { id: "n4", cidr: "0.0.0.0/0", name: "all" },
    ];
    const context = () => within(screen.getByText("Current host settings").parentElement as HTMLElement);

    it("shows the loaded settings once, apart from the recorded evidence", async () => {
      mockCandidates.mockReturnValue(result({
        data: { data: [candidate, { ...candidate, id: "cand-2" }], pagination: { total_pages: 1 } },
      }));
      await renderWithRouter(<AddressCandidatesSection hostId="a" host={host} networks={networks} />);
      expect(screen.getAllByText("Current host settings")).toHaveLength(1);
      const c = context();
      expect(c.getByText(/settings may have changed since the reports arrived/)).toBeInTheDocument();
      expect(c.getByText("Networks").nextElementSibling)
        .toHaveTextContent("10.0.0.0/24 (dmz), 10.0.0.0/16, 10.0.0.0/8 (corp) and 1 more");
      expect(c.getByRole("link", { name: "Edge box" })).toHaveAttribute("href", "/devices/device-uuid-9");
      expect(c.getByText("Custom label").nextElementSibling).toHaveTextContent("Core router");
      expect(c.getByText("Tags").nextElementSibling).toHaveTextContent("infra, lab");
      expect(c.getByText("Manual OS").nextElementSibling).toHaveTextContent("OpenWrt 23");
      expect(c.getByText("Manual type").nextElementSibling).toHaveTextContent("access point");
      expect(c.getByText("Scans").nextElementSibling).toHaveTextContent("Excluded from automatic scans");
      for (const row of screen.getAllByRole("listitem")) {
        expect(within(row).queryByText("Custom label")).not.toBeInTheDocument();
      }
    });

    it.each(["Ubuntu", "Ubuntu 24.04"])("shows the manual version once for %s", async (name) => {
      await renderWithRouter(
        <AddressCandidatesSection
          hostId="a"
          host={{ ...host, os_name: name, os_version_detail: "24.04" }}
        />,
      );
      expect(context().getByText("Manual OS").nextElementSibling).toHaveTextContent(/^Ubuntu 24\.04$/);
    });

    it("leaves out unset and inferred settings", async () => {
      await renderWithRouter(
        <AddressCandidatesSection
          hostId="a"
          host={{ id: "a", os_source: undefined, os_name: "Linux", device_type: "router",
            device_type_source: "inferred", tags: [] }}
          networks={[]}
        />,
      );
      const c = context();
      expect(c.getByText("Networks").nextElementSibling).toHaveTextContent("None registered");
      expect(c.getByText("Device").nextElementSibling).toHaveTextContent("None");
      for (const label of ["Custom label", "Tags", "Manual OS", "Manual type", "Scans"]) {
        expect(c.queryByText(label)).not.toBeInTheDocument();
      }
    });

    it("is absent without loaded host details or networks", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId="a" />);
      expect(screen.queryByText("Current host settings")).not.toBeInTheDocument();
    });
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

  describe("replace", () => {
    const hostId = "a1111111-1111-4111-8111-111111111111";
    const replaceable = {
      ...candidate,
      evidence_version: "v1",
      merge_available: false,
      replace_available: true,
      replace_vendor: "New Vendor Ltd",
    };
    const show = (c: object) =>
      mockCandidates.mockReturnValue(result({ data: { data: [c], pagination: { total_pages: 1 } } }));
    const replaceButton = () =>
      screen.queryByRole("button", { name: "Replace this host with a new host for 02:00:00:00:00:02" });
    const confirm = () => screen.getByRole("button", { name: "Confirm replace" });
    const checkbox = () => screen.getByRole("checkbox", { name: /is a new device now using/ });
    const form = () => within(screen.getByRole("form", { name: "Replace this host with a new one at this address?" }));
    function Refreshing() {
      const [, refresh] = useState(0);
      return (
        <>
          <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
          <AddressCandidatesSection hostId={hostId} />
        </>
      );
    }
    const refresh = () => userEvent.click(screen.getByRole("button", { name: "Refresh" }));

    beforeEach(() => {
      mockCan.mockReturnValue(true);
      show(replaceable);
    });

    it("offers Replace beside Keep separate when the server allows it", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(replaceButton()).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Keep 02:00:00:00:00:02 separate" })).toBeInTheDocument();
    });

    it.each([
      ["the server does not offer it", { replace_available: false }],
      ["availability is not reported", { replace_available: undefined }],
      ["there is no reported MAC", { candidate_mac: undefined }],
      ["there is no version", { evidence_version: undefined }],
      ["the stored MAC or device link changed", { incumbent_changed: true }],
    ])("hides Replace when %s", async (_name, overrides) => {
      show({ ...replaceable, ...overrides });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      expect(screen.queryByRole("button", { name: /^Replace this host/ })).not.toBeInTheDocument();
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
      expect(!!replaceButton()).toBe(allowed);
    });

    it("shows the address, both MACs and the new vendor, and explains the outcome", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      const f = form();
      expect(f.getByText("Address").nextElementSibling).toHaveTextContent("192.0.2.10");
      expect(f.getByText("This host’s MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
      expect(f.getByText("New host’s MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
      expect(f.getByText("New host’s vendor").nextElementSibling).toHaveTextContent("New Vendor Ltd");
      expect(f.getByText(/Replace only if you know a different device now uses this address/)).toBeInTheDocument();
      const preview = f.getByRole("list").textContent;
      expect(preview).toMatch(/Retires this host as a read-only historical record/);
      expect(preview).toMatch(/device link, tags, manual settings and history stay with it/);
      expect(preview).toMatch(/new host at 192\.0\.2\.10 with MAC 02:00:00:00:00:02/);
      expect(preview).toMatch(/unknown status, no device link, and no services, history or tags carried over/);
      expect(preview).toMatch(/Scan opt-outs for this host stay in place/);
      expect(preview).toMatch(/Keeps all 4 reviewed reports as evidence for this decision\. Neither host gains new sightings/);
      // Merge's wording does not leak into the replacement.
      expect(f.queryByText(/Creates no new host/)).not.toBeInTheDocument();
    });

    it("shows an unknown vendor when the server reports none", async () => {
      show({ ...replaceable, replace_vendor: undefined });
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      expect(form().getByText("New host’s vendor").nextElementSibling).toHaveTextContent("Unknown");
    });

    it("requires the confirmation box, then sends the shown version and exact MAC", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      expect(checkbox()).not.toBeChecked();
      expect(confirm()).toBeDisabled();
      await userEvent.click(confirm());
      expect(mutateAsync).not.toHaveBeenCalled();

      await userEvent.click(checkbox());
      expect(confirm()).toBeEnabled();
      await userEvent.click(confirm());
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId,
        candidateId: "cand-1",
        action: "replace",
        evidenceVersion: "v1",
        confirmedMac: "02:00:00:00:00:02",
      });
      expect(await screen.findByText("Host replaced. This record is now historical.")).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
    });

    it("cancels without deciding and forgets the confirmation", async () => {
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      await userEvent.click(checkbox());
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      await userEvent.click(replaceButton()!);
      expect(checkbox()).not.toBeChecked();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it.each([
      ["the comparison changes", { evidence_version: "v2" }],
      ["the server stops offering it", { replace_available: false }],
      ["the reported MAC changes", { candidate_mac: "02:00:00:00:00:03" }],
      ["the stored MAC changes", { incumbent_changed: true }],
    ])("withdraws an open replacement when %s", async (_name, overrides) => {
      await renderWithRouter(<Refreshing />);
      await userEvent.click(replaceButton()!);
      await userEvent.click(checkbox());
      show({ ...replaceable, ...overrides });
      await refresh();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      // The original evidence coming back does not reopen it.
      show(replaceable);
      await refresh();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("This report changed while you were reviewing it.");
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it.each([409, 404])("closes and asks for another look on a %i", async (status) => {
      mutateAsync.mockRejectedValue(new ApiError(status, { message: "changed" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      await userEvent.click(checkbox());
      await userEvent.click(confirm());
      expect(await screen.findByText(/This report changed\. Check the latest details/)).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.queryByText(/Host replaced/)).not.toBeInTheDocument();
    });

    it("keeps the confirmation open with the server's message on another failure", async () => {
      mutateAsync.mockRejectedValue(new ApiError(500, { message: "database unavailable" }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      await userEvent.click(checkbox());
      await userEvent.click(confirm());
      expect(await form().findByRole("alert")).toHaveTextContent("database unavailable");
      expect(checkbox()).toBeChecked();
    });

    it("sends one replacement for a double click", async () => {
      let resolve!: () => void;
      mutateAsync.mockReturnValue(new Promise<void>((done) => { resolve = done; }));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      await userEvent.click(checkbox());
      await userEvent.dblClick(confirm());
      expect(mutateAsync).toHaveBeenCalledOnce();
      resolve();
      expect(await screen.findByText("Host replaced. This record is now historical.")).toBeInTheDocument();
    });

    it("disables the confirmation, box and cancel while pending", async () => {
      mockDecide.mockReturnValue(decideResult(true));
      await renderWithRouter(<AddressCandidatesSection hostId={hostId} />);
      await userEvent.click(replaceButton()!);
      expect(confirm()).toBeDisabled();
      expect(checkbox()).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    });
  });
});
