import { act, fireEvent, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expectTablePagination } from "../../test/pagination";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderWithRouter, expectHighlighted, refetchable, tabTo } from "../../test/utils";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { DNSZonesSection } from "./dns-zones-section";
import { buildDNSZoneRequest } from "./dns-zone-form";
import type { DNSZone } from "../../api/hooks/use-dns-zones";

vi.mock("../../api/hooks/use-dns-zones", () => ({
  useDNSZones: vi.fn(),
  useDNSZoneRecords: vi.fn(),
  useCreateDNSZone: vi.fn(),
  useUpdateDNSZone: vi.fn(),
  useDeleteDNSZone: vi.fn(),
  useSyncDNSZone: vi.fn(),
}));

vi.mock("../../api/hooks/use-networks", () => ({
  useAllNetworks: vi.fn(),
}));

import {
  useDNSZones,
  useDNSZoneRecords,
  useCreateDNSZone,
  useUpdateDNSZone,
  useDeleteDNSZone,
  useSyncDNSZone,
} from "../../api/hooks/use-dns-zones";
import { useAllNetworks } from "../../api/hooks/use-networks";

const mockUseDNSZones = vi.mocked(useDNSZones);
const mockUseDNSZoneRecords = vi.mocked(useDNSZoneRecords);
const mockUseCreateDNSZone = vi.mocked(useCreateDNSZone);
const mockUseUpdateDNSZone = vi.mocked(useUpdateDNSZone);
const mockUseDeleteDNSZone = vi.mocked(useDeleteDNSZone);
const mockUseSyncDNSZone = vi.mocked(useSyncDNSZone);
const mockUseAllNetworks = vi.mocked(useAllNetworks);

// ── Fixtures ──────────────────────────────────────────────────────────────────

const hourAgo = new Date(Date.now() - 3_600_000).toISOString();

const axfrZone: DNSZone = {
  id: "zone-1",
  name: "Home LAN",
  zone_name: "home.lan",
  provider: "axfr",
  network_id: "net-1",
  config: { server: "10.0.0.53", tsig_name: "xfr-key", tsig_algorithm: "hmac-sha512" },
  has_secret: true,
  enabled: true,
  sync_interval_minutes: 60,
  last_synced_at: hourAgo,
  last_record_count: 42,
  last_matched_hosts: 7,
};

const azureZone: DNSZone = {
  id: "zone-2",
  name: "Corp Private",
  zone_name: "corp.internal",
  provider: "azure_private_dns",
  config: {
    tenant_id: "tenant-1",
    client_id: "client-1",
    subscription_id: "sub-1",
    resource_group: "rg-dns",
  },
  has_secret: true,
  enabled: false,
  sync_interval_minutes: 0,
  last_record_count: 0,
  last_matched_hosts: 0,
  last_error: "dial tcp 10.0.0.53:53: connection refused",
};

const records = [
  {
    id: "r1",
    fqdn: "k8s-node-1.home.lan",
    record_type: "A",
    value: "10.0.0.5",
    resolved_ip: "10.0.0.5",
    ttl: 300,
    host_id: "host-1",
  },
  {
    id: "r2",
    fqdn: "grafana.home.lan",
    record_type: "CNAME",
    value: "k8s-node-1.home.lan",
    resolved_ip: "10.0.0.5",
    ttl: 300,
    host_id: "host-1",
  },
  {
    id: "r3",
    fqdn: "printer.home.lan",
    record_type: "A",
    value: "10.0.0.99",
    resolved_ip: "10.0.0.99",
    ttl: 3600,
  },
];

// ── Mock wiring ───────────────────────────────────────────────────────────────

const syncMutate = vi.fn();
const deleteMutate = vi.fn();
const createMutate = vi.fn();
const updateMutate = vi.fn();

function mutation(fn: ReturnType<typeof vi.fn>, isPending = false) {
  return { mutateAsync: fn, isPending } as never;
}

function setupDefaultMocks(zones: DNSZone[] = [axfrZone, azureZone]) {
  mockUseDNSZones.mockReturnValue({
    data: zones,
    isLoading: false,
    isError: false,
  } as never);
  mockUseAllNetworks.mockReturnValue({
    data: [
      { id: "net-1", name: "Office LAN", cidr: "10.0.0.0/24", is_active: true },
      { id: "net-2", name: "Old Lab", cidr: "10.9.0.0/24", is_active: false },
    ],
    isLoading: false,
  } as never);
  mockUseDNSZoneRecords.mockReturnValue({
    data: {
      data: records,
      pagination: { page: 1, page_size: 25, total_items: 3, total_pages: 1 },
    },
    isLoading: false,
    isError: false,
  } as never);
  mockUseSyncDNSZone.mockReturnValue(mutation(syncMutate));
  mockUseDeleteDNSZone.mockReturnValue(mutation(deleteMutate));
  mockUseCreateDNSZone.mockReturnValue(mutation(createMutate));
  mockUseUpdateDNSZone.mockReturnValue(mutation(updateMutate));
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  markSessionKnown();
  setupDefaultMocks();
});

afterEach(() => {
  resetAuthForTests();
});

function zoneRow(name: string) {
  const row = screen.getByText(name).closest("tr");
  if (!row) throw new Error(`no row for ${name}`);
  return row;
}

// ── List ──────────────────────────────────────────────────────────────────────

describe("DNSZonesSection list", () => {
  it("pages zones independently of their records", async () => {
    const zones = Array.from({ length: 32 }, (_, i) => ({
      ...axfrZone, id: String(i), name: "Zone " + i,
    }));
    setupDefaultMocks(zones);
    await renderWithRouter(<DNSZonesSection />);
    await expectTablePagination(zones.length);
  });

  it("shows skeleton rows while loading", async () => {
    mockUseDNSZones.mockReturnValue({ isLoading: true } as never);
    const { container } = await renderWithRouter(<DNSZonesSection />);
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(0);
  });

  it("keeps the hidden Actions label inside the table's scroll wrapper", async () => {
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByText("Actions").closest(".overflow-x-auto")).toHaveClass("relative");
  });

  it("shows the empty state", async () => {
    setupDefaultMocks([]);
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByText(/No DNS zones configured/)).toBeInTheDocument();
  });

  it("shows a load error", async () => {
    mockUseDNSZones.mockReturnValue({
      isLoading: false,
      isError: true,
      error: new Error("db down"),
    } as never);
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByText("Failed to load DNS zones: db down")).toBeInTheDocument();
  });

  it("keeps the zones when a background refresh fails", async () => {
    mockUseDNSZones.mockReturnValue({
      data: [axfrZone],
      isLoading: false,
      isError: true,
      error: new Error("db down"),
    } as never);
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByText("Home LAN")).toBeInTheDocument();
    expect(screen.queryByText(/Failed to load DNS zones/)).toBeNull();
  });

  it("names an inactive network a zone is scoped to", async () => {
    setupDefaultMocks([{ ...axfrZone, network_id: "net-2" }]);
    await renderWithRouter(<DNSZonesSection />);
    expect(within(zoneRow("Home LAN")).getByText("Old Lab")).toBeInTheDocument();
  });

  it("renders provider, scope, sync status, interval and enabled state", async () => {
    await renderWithRouter(<DNSZonesSection />);

    const home = within(zoneRow("Home LAN"));
    expect(home.getByText("home.lan")).toBeInTheDocument();
    expect(home.getByText("AXFR")).toBeInTheDocument();
    expect(home.getByText("Office LAN")).toBeInTheDocument();
    expect(home.getByText(/1h ago/)).toBeInTheDocument();
    expect(home.getByText(/42 records · 7 hosts/)).toBeInTheDocument();
    expect(home.getByText("Every 60m")).toBeInTheDocument();
    expect(home.getByText("enabled")).toBeInTheDocument();

    const corp = within(zoneRow("Corp Private"));
    expect(corp.getByText("Azure Private DNS")).toBeInTheDocument();
    expect(corp.getByText("Global")).toBeInTheDocument();
    expect(corp.getByText("Never succeeded")).toBeInTheDocument();
    expect(corp.getByText("Manual only")).toBeInTheDocument();
    expect(corp.getByText("disabled")).toBeInTheDocument();
  });

  it("announces a zone's last sync error as text", async () => {
    await renderWithRouter(<DNSZonesSection />);
    const corp = within(zoneRow("Corp Private"));
    expect(
      corp.getByText("Last sync failed: dial tcp 10.0.0.53:53: connection refused"),
    ).toHaveClass("sr-only");
    expect(within(zoneRow("Home LAN")).queryByText(/Last sync failed/)).toBeNull();
  });

  it("describes a zone's button by its last sync error", async () => {
    await renderWithRouter(<DNSZonesSection />);
    const failed = screen.getByRole("button", { name: "View records of Corp Private" });
    expect(failed).toHaveAccessibleDescription(
      "Last sync failed: dial tcp 10.0.0.53:53: connection refused",
    );
    const healthy = screen.getByRole("button", { name: "View records of Home LAN" });
    expect(healthy).not.toHaveAccessibleDescription();
    expect(healthy).not.toHaveAttribute("aria-describedby");
  });
});

// ── RBAC ──────────────────────────────────────────────────────────────────────

describe("DNSZonesSection permissions", () => {
  it("shows every action without a role (API key or auth off)", async () => {
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByRole("button", { name: "Add zone" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sync Home LAN now" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Edit Home LAN" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete Home LAN" })).toBeInTheDocument();
  });

  it("lets an operator sync but not add, edit or delete", async () => {
    act(() => markSignedIn({ display_name: "Op", auth_method: "oidc", role: "operator" }));
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByRole("button", { name: "Sync Home LAN now" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add zone" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit Home LAN" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete Home LAN" })).toBeNull();
  });

  it("gives a reader no actions", async () => {
    act(() => markSignedIn({ display_name: "Ro", auth_method: "oidc", role: "readonly" }));
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.queryByRole("button", { name: "Sync Home LAN now" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add zone" })).toBeNull();
    // Reading records stays open.
    expect(
      screen.getByRole("button", { name: "View records of Home LAN" }),
    ).toBeInTheDocument();
  });
});

// ── Sync ──────────────────────────────────────────────────────────────────────

describe("DNSZonesSection sync", () => {
  it("syncs a zone and reports what it synced", async () => {
    syncMutate.mockResolvedValue({ record_count: 42, matched_hosts: 7 });
    await renderWithRouter(<DNSZonesSection />);

    await userEvent.click(screen.getByRole("button", { name: "Sync Home LAN now" }));

    expect(syncMutate).toHaveBeenCalledWith("zone-1");
    expect(
      await screen.findByText('Synced "Home LAN": 42 records, 7 hosts matched'),
    ).toBeInTheDocument();
    // Syncing from the row does not open the panel.
    expect(screen.queryByRole("dialog", { name: "DNS zone details" })).toBeNull();
  });

  it("reports a failed sync", async () => {
    syncMutate.mockRejectedValue(new Error("connection refused"));
    await renderWithRouter(<DNSZonesSection />);

    await userEvent.click(screen.getByRole("button", { name: "Sync Home LAN now" }));

    expect(
      await screen.findByText('Sync of "Home LAN" failed: connection refused'),
    ).toBeInTheDocument();
  });

  it("shows a pending sync on its own button", async () => {
    mockUseSyncDNSZone.mockReturnValue(mutation(syncMutate, true));
    await renderWithRouter(<DNSZonesSection />);
    expect(screen.getByRole("button", { name: "Syncing Home LAN" })).toBeDisabled();
  });
});

// ── Delete ────────────────────────────────────────────────────────────────────

describe("DNSZonesSection delete", () => {
  it("asks before deleting, then deletes", async () => {
    deleteMutate.mockResolvedValue(undefined);
    await renderWithRouter(<DNSZonesSection />);

    await userEvent.click(screen.getByRole("button", { name: "Delete Home LAN" }));
    expect(deleteMutate).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Confirm delete Home LAN" }));

    expect(deleteMutate).toHaveBeenCalledWith("zone-1");
    expect(await screen.findByText('Zone "Home LAN" deleted')).toBeInTheDocument();
  });

  it("cancels a delete", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "Delete Home LAN" }));
    await userEvent.click(screen.getByRole("button", { name: "No" }));
    expect(deleteMutate).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Delete Home LAN" })).toBeInTheDocument();
  });
});

// ── Detail panel ──────────────────────────────────────────────────────────────

describe("DNSZoneDetailPanel", () => {
  async function openPanel(name = "Home LAN") {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: `View records of ${name}` }));
    return screen.getByRole("dialog", { name: "DNS zone details" });
  }

  it("shows the zone's settings and records", async () => {
    const panel = within(await openPanel());

    expect(panel.getByText("10.0.0.53")).toBeInTheDocument();
    expect(panel.getByText("xfr-key")).toBeInTheDocument();
    expect(panel.getByText("hmac-sha512")).toBeInTheDocument();
    expect(panel.getByText("Records (3)")).toBeInTheDocument();
    const alias = panel.getByText("grafana.home.lan").closest("tr") as HTMLElement;
    expect(within(alias).getByText("CNAME")).toBeInTheDocument();
    expect(within(alias).getByText("k8s-node-1.home.lan")).toBeInTheDocument();
    const printer = panel.getByText("printer.home.lan").closest("tr") as HTMLElement;
    expect(within(printer).getByText("Unmatched")).toBeInTheDocument();
    const hostLinks = panel.getAllByRole("link", { name: /Open host/ });
    expect(hostLinks).toHaveLength(2);
    expect(hostLinks[0]).toHaveAttribute("href", "/hosts?hostId=host-1");
  });

  it("shows the last sync error", async () => {
    const panel = within(await openPanel("Corp Private"));
    expect(panel.getByText("Last sync error")).toBeInTheDocument();
    expect(panel.getAllByText(/connection refused/).length).toBeGreaterThan(0);
    expect(panel.getByText("tenant-1")).toBeInTheDocument();
    expect(panel.getByText("rg-dns")).toBeInTheDocument();
  });

  it("filters records by match and type", async () => {
    const panel = within(await openPanel());

    await userEvent.selectOptions(
      panel.getByRole("combobox", { name: "Filter records by host match" }),
      "unmatched",
    );
    await userEvent.selectOptions(
      panel.getByRole("combobox", { name: "Filter records by type" }),
      "CNAME",
    );

    expect(mockUseDNSZoneRecords).toHaveBeenLastCalledWith("zone-1", {
      page: 1,
      page_size: 25,
      matched: false,
      type: "CNAME",
    });
  });

  it("debounces the record search", async () => {
    const panel = within(await openPanel());

    await userEvent.type(panel.getByRole("searchbox", { name: "Search records" }), "graf");

    await waitFor(() =>
      expect(mockUseDNSZoneRecords).toHaveBeenLastCalledWith(
        "zone-1",
        expect.objectContaining({ search: "graf" }),
      ),
    );
    const searched = mockUseDNSZoneRecords.mock.calls.filter(([, p]) => p?.search);
    expect(searched.every(([, p]) => p?.search === "graf")).toBe(true);
  });

  it("says when filters match nothing", async () => {
    mockUseDNSZoneRecords.mockReturnValue({
      data: { data: [], pagination: { total_items: 0, total_pages: 1 } },
      isLoading: false,
      isError: false,
    } as never);
    const panel = within(await openPanel());
    await userEvent.selectOptions(
      panel.getByRole("combobox", { name: "Filter records by type" }),
      "SRV",
    );
    expect(panel.getByText("No records match these filters.")).toBeInTheDocument();
  });

  it("shows a failed sync in the panel", async () => {
    syncMutate.mockRejectedValue(new Error("TSIG verification failed"));
    const panel = within(await openPanel());

    await userEvent.click(panel.getByRole("button", { name: /Sync now/ }));

    expect(
      await panel.findByText("Sync failed: TSIG verification failed"),
    ).toBeInTheDocument();
  });

  it("goes to the table after a delete, before and after the list refetches", async () => {
    const zones = (data: DNSZone[]) => ({ data, isLoading: false, isError: false }) as never;
    const list = refetchable(zones([axfrZone]), zones([]));
    mockUseDNSZones.mockImplementation(list.useList);
    deleteMutate.mockResolvedValue(undefined);
    const panel = within(await openPanel());
    await userEvent.click(panel.getByRole("button", { name: "Delete" }));

    await userEvent.click(panel.getByRole("button", { name: "Yes, delete" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const table = screen.getByRole("group", { name: "DNS zones table" });
    expect(table).toHaveFocus();
    list.arrive();
    expect(screen.queryByRole("button", { name: "View records of Home LAN" })).toBeNull();
    expect(table).toHaveFocus();
  });

  it("deletes from the panel after confirming and closes it", async () => {
    deleteMutate.mockResolvedValue(undefined);
    const panel = within(await openPanel());

    await userEvent.click(panel.getByRole("button", { name: "Delete" }));
    await userEvent.click(panel.getByRole("button", { name: "Yes, delete" }));

    expect(deleteMutate).toHaveBeenCalledWith("zone-1");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "DNS zone details" })).toBeNull(),
    );
  });
});

describe("DNSZoneDetailPanel record pages", () => {
  function pageOf(totalItems: number) {
    const totalPages = Math.ceil(totalItems / 25);
    mockUseDNSZoneRecords.mockImplementation(
      (_id, params) =>
        ({
          data: {
            data: (params?.page ?? 1) <= totalPages ? records : [],
            pagination: {
              page: params?.page,
              page_size: 25,
              total_items: totalItems,
              total_pages: totalPages,
            },
          },
          isLoading: false,
          isError: false,
        }) as never,
    );
  }

  async function openLastOfThreePages() {
    pageOf(60);
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    const panel = within(screen.getByRole("dialog", { name: "DNS zone details" }));
    await userEvent.click(panel.getByRole("button", { name: /next/i }));
    await userEvent.click(panel.getByRole("button", { name: /next/i }));
    expect(mockUseDNSZoneRecords.mock.lastCall?.[1]?.page).toBe(3);
    return panel;
  }

  // Any state change in the panel re-renders it with the new totals.
  async function syncTo(panel: ReturnType<typeof within>, totalItems: number) {
    syncMutate.mockResolvedValue({ record_count: totalItems, matched_hosts: 0 });
    pageOf(totalItems);
    await userEvent.click(panel.getByRole("button", { name: /Sync now/ }));
    await userEvent.type(panel.getByRole("searchbox", { name: "Search records" }), " ");
  }

  it("requests the first page of records at the chosen size", async () => {
    const panel = await openLastOfThreePages();
    await userEvent.selectOptions(panel.getByLabelText("Rows per page"), "100");
    expect(mockUseDNSZoneRecords.mock.lastCall?.[1]).toMatchObject({ page: 1, page_size: 100 });
  });

  it("goes to the last page left when a sync drops records", async () => {
    const panel = await openLastOfThreePages();
    await syncTo(panel, 30);
    expect(mockUseDNSZoneRecords.mock.lastCall?.[1]?.page).toBe(2);
    expect(panel.getByText("grafana.home.lan")).toBeInTheDocument();
    expect(panel.getByRole("button", { name: /previous/i })).toBeEnabled();
  });

  it("goes to page 1 when no records are left", async () => {
    const panel = await openLastOfThreePages();
    await syncTo(panel, 0);
    expect(mockUseDNSZoneRecords.mock.lastCall?.[1]?.page).toBe(1);
    expect(panel.getByText("No records synced yet.")).toBeInTheDocument();
  });

  it("keeps the records when a background refresh fails", async () => {
    mockUseDNSZoneRecords.mockReturnValue({
      data: { data: records, pagination: { total_items: 3, total_pages: 1 } },
      isLoading: false,
      isError: true,
      error: new Error("db down"),
    } as never);
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    expect(screen.getByText("printer.home.lan")).toBeInTheDocument();
    expect(screen.queryByText("db down")).toBeNull();
  });
});

describe("zone dialogs and the keyboard", () => {
  const details = () => screen.getByRole("dialog", { name: "DNS zone details" });

  it("moves focus into the panel, keeps Tab in it and returns focus on Escape", async () => {
    await renderWithRouter(<DNSZonesSection />);
    const opener = screen.getByRole("button", { name: "View records of Home LAN" });
    await userEvent.click(opener);

    expect(details()).toHaveFocus();
    expect(details()).toHaveAttribute("aria-modal", "true");
    await userEvent.tab({ shift: true });
    const last = document.activeElement;
    expect(details()).toContainElement(last as HTMLElement);
    await userEvent.tab();
    expect(within(details()).getByRole("button", { name: "Close panel" })).toHaveFocus();
    await userEvent.tab({ shift: true });
    expect(last).toHaveFocus();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(opener).toHaveFocus();
  });

  it("closes only the editor on Escape and returns to the panel's Edit button", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    const edit = within(details()).getByRole("button", { name: "Edit" });
    await userEvent.click(edit);
    const editor = screen.getByRole("dialog", { name: "Edit DNS Zone" });
    within(editor).getByRole("button", { name: "Save changes" }).focus();
    await userEvent.tab();
    expect(within(editor).getByRole("button", { name: "Close dialog" })).toHaveFocus();

    await userEvent.keyboard("{Escape}");

    expect(screen.queryByRole("dialog", { name: "Edit DNS Zone" })).toBeNull();
    expect(edit).toHaveFocus();
  });

  it("focuses Cancel when asked to confirm a delete", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    await userEvent.click(within(details()).getByRole("button", { name: "Delete" }));
    expect(within(details()).getByRole("button", { name: "Cancel" })).toHaveFocus();
  });

  it("starts the panel afresh for another zone", async () => {
    syncMutate.mockResolvedValue({ record_count: 42, matched_hosts: 7 });
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    await userEvent.click(within(details()).getByRole("button", { name: /Sync now/ }));
    await within(details()).findByText(/^Synced:/);
    await userEvent.click(within(details()).getByRole("button", { name: "Delete" }));

    await userEvent.click(screen.getByRole("button", { name: "View records of Corp Private" }));

    expect(within(details()).getByText("corp.internal")).toBeInTheDocument();
    expect(within(details()).queryByText(/^Synced:/)).toBeNull();
    expect(within(details()).queryByRole("button", { name: "Yes, delete" })).toBeNull();
  });

  it("starts the editor afresh for another zone", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "Edit Home LAN" }));
    await userEvent.type(screen.getByLabelText("Display name"), " edited");
    await userEvent.click(screen.getByRole("button", { name: "Edit Corp Private" }));
    expect(screen.getByLabelText("Display name")).toHaveValue("Corp Private");
    expect(screen.getByLabelText("Tenant ID")).toHaveValue("tenant-1");
    await userEvent.click(screen.getByRole("button", { name: "Add zone" }));
    expect(screen.getByLabelText("Display name")).toHaveValue("");
  });
});

// ── Add / edit modal ──────────────────────────────────────────────────────────

describe("DNSZoneModal", () => {
  async function openAdd() {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "Add zone" }));
    return within(screen.getByRole("dialog", { name: "Add DNS Zone" }));
  }

  async function openEdit(name: string) {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: `Edit ${name}` }));
    return within(screen.getByRole("dialog", { name: "Edit DNS Zone" }));
  }

  it("creates an AXFR zone with a TSIG key", async () => {
    createMutate.mockResolvedValue({ id: "zone-9" });
    const dialog = await openAdd();

    await userEvent.type(dialog.getByLabelText("Display name"), "Lab");
    await userEvent.type(dialog.getByLabelText("Zone name"), "Lab.Local");
    await userEvent.selectOptions(dialog.getByLabelText("Network scope"), "net-1");
    await userEvent.type(dialog.getByLabelText("Server"), "ns1.lab.local:5353");
    await userEvent.type(dialog.getByLabelText(/TSIG key name/), "xfr-key");
    await userEvent.selectOptions(dialog.getByLabelText("TSIG algorithm"), "hmac-sha384");
    await userEvent.type(dialog.getByLabelText("TSIG secret"), "c2VjcmV0");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));

    expect(createMutate).toHaveBeenCalledWith({
      name: "Lab",
      zone_name: "lab.local",
      provider: "axfr",
      network_id: "net-1",
      enabled: true,
      sync_interval_minutes: 60,
      config: {
        server: "ns1.lab.local:5353",
        tsig_name: "xfr-key",
        tsig_algorithm: "hmac-sha384",
      },
      secret: "c2VjcmV0",
    });
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Add DNS Zone" })).toBeNull());
  });

  it("offers only active networks for a new zone", async () => {
    const dialog = await openAdd();
    const scope = dialog.getByLabelText("Network scope");
    expect(within(scope).getByRole("option", { name: "Global (all networks)" })).toBeInTheDocument();
    expect(within(scope).getByRole("option", { name: /Office LAN/ })).toBeInTheDocument();
    expect(within(scope).queryByRole("option", { name: /Old Lab/ })).toBeNull();
  });

  it("keeps and labels a scope on an inactive network", async () => {
    setupDefaultMocks([{ ...axfrZone, network_id: "net-2" }]);
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");
    const scope = dialog.getByLabelText("Network scope");
    expect(scope).toHaveValue("net-2");
    expect(scope).toHaveDisplayValue("Old Lab (10.9.0.0/24) – inactive");

    await userEvent.selectOptions(scope, "net-1");
    await userEvent.selectOptions(scope, "net-2");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(updateMutate).toHaveBeenCalledWith({
      id: "zone-1",
      body: expect.objectContaining({ network_id: "net-2" }),
    });
  });

  it.each([
    [true, "Loading network…"],
    [false, "Unknown network"],
  ])("never shows a scope it cannot name as Global (loading: %s)", async (isLoading, label) => {
    mockUseAllNetworks.mockReturnValue({ data: undefined, isLoading } as never);
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");
    expect(dialog.getByLabelText("Network scope")).toHaveDisplayValue(label);

    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(updateMutate).toHaveBeenCalledWith({
      id: "zone-1",
      body: expect.objectContaining({ network_id: "net-1" }),
    });
  });

  it("drops a typed TSIG secret with its key name", async () => {
    createMutate.mockResolvedValue({ id: "zone-9" });
    const dialog = await openAdd();
    await userEvent.type(dialog.getByLabelText("Display name"), "Lab");
    await userEvent.type(dialog.getByLabelText("Zone name"), "lab.local");
    await userEvent.type(dialog.getByLabelText("Server"), "ns1");
    await userEvent.type(dialog.getByLabelText(/TSIG key name/), "xfr-key");
    await userEvent.type(dialog.getByLabelText("TSIG secret"), "c2VjcmV0");

    await userEvent.clear(dialog.getByLabelText(/TSIG key name/));
    expect(dialog.queryByLabelText("TSIG secret")).toBeNull();
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));

    expect(dialog.queryByRole("alert")).toBeNull();
    expect(createMutate).toHaveBeenCalledWith({
      name: "Lab",
      zone_name: "lab.local",
      provider: "axfr",
      enabled: true,
      sync_interval_minutes: 60,
      config: { server: "ns1" },
    });
  });

  it("keeps the stored secret when the TSIG key name is retyped", async () => {
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");
    await userEvent.type(dialog.getByLabelText("TSIG secret"), "bmV3");
    await userEvent.clear(dialog.getByLabelText(/TSIG key name/));
    expect(dialog.getByLabelText("TSIG secret")).toHaveValue("");
    await userEvent.type(dialog.getByLabelText(/TSIG key name/), "new-key");
    expect(dialog.getByRole("checkbox", { name: "Clear stored secret" })).not.toBeChecked();
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));

    const { body } = updateMutate.mock.lastCall?.[0] ?? {};
    expect(body.config.tsig_name).toBe("new-key");
    expect(body).not.toHaveProperty("secret");
    expect(body).not.toHaveProperty("clear_secret");
  });

  it("validates before sending", async () => {
    const dialog = await openAdd();

    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("Display name is required.");

    await userEvent.type(dialog.getByLabelText("Display name"), "Lab");
    await userEvent.type(dialog.getByLabelText("Zone name"), "lab.local");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("Server is required");

    await userEvent.type(dialog.getByLabelText("Server"), "ns1:99999");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("port must be between 1 and 65535");

    await userEvent.clear(dialog.getByLabelText("Server"));
    await userEvent.type(dialog.getByLabelText("Server"), "ns1");
    await userEvent.type(dialog.getByLabelText(/TSIG key name/), "xfr-key");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("TSIG secret is required");

    await userEvent.clear(dialog.getByLabelText(/Sync interval/));
    await userEvent.type(dialog.getByLabelText(/Sync interval/), "3");
    await userEvent.type(dialog.getByLabelText("TSIG secret"), "c2VjcmV0");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("Sync interval must be 0");

    expect(createMutate).not.toHaveBeenCalled();
  });

  it("shows the server's validation error in the modal", async () => {
    createMutate.mockRejectedValue(new Error("a zone with this name exists"));
    const dialog = await openAdd();

    await userEvent.type(dialog.getByLabelText("Display name"), "Lab");
    await userEvent.type(dialog.getByLabelText("Zone name"), "lab.local");
    await userEvent.type(dialog.getByLabelText("Server"), "ns1");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));

    expect(await dialog.findByRole("alert")).toHaveTextContent("a zone with this name exists");
    expect(screen.getByRole("dialog", { name: "Add DNS Zone" })).toBeInTheDocument();
  });

  it("creates an Azure DNS zone and requires its client secret", async () => {
    createMutate.mockResolvedValue({ id: "zone-9" });
    const dialog = await openAdd();

    await userEvent.type(dialog.getByLabelText("Display name"), "Public");
    await userEvent.type(dialog.getByLabelText("Zone name"), "example.com");
    await userEvent.selectOptions(dialog.getByLabelText("Provider"), "azure_dns");
    expect(dialog.queryByLabelText("Server")).toBeNull();
    await userEvent.type(dialog.getByLabelText("Tenant ID"), "t-1");
    await userEvent.type(dialog.getByLabelText("Client ID"), "c-1");
    await userEvent.type(dialog.getByLabelText("Subscription ID"), "s-1");
    await userEvent.type(dialog.getByLabelText("Resource group"), "rg");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("Client secret is required.");

    await userEvent.type(dialog.getByLabelText("Client secret"), "s3cret");
    await userEvent.click(dialog.getByRole("button", { name: "Add zone" }));

    expect(createMutate).toHaveBeenCalledWith({
      name: "Public",
      zone_name: "example.com",
      provider: "azure_dns",
      enabled: true,
      sync_interval_minutes: 60,
      config: {
        tenant_id: "t-1",
        client_id: "c-1",
        subscription_id: "s-1",
        resource_group: "rg",
      },
      secret: "s3cret",
    });
  });

  it("edits an AXFR zone keeping its stored TSIG secret", async () => {
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");

    expect(dialog.getByLabelText("Display name")).toHaveValue("Home LAN");
    expect(dialog.getByLabelText("Server")).toHaveValue("10.0.0.53");
    expect(dialog.getByLabelText("TSIG algorithm")).toHaveValue("hmac-sha512");
    expect(dialog.getByLabelText("TSIG secret")).toHaveValue("");
    expect(dialog.getByText("Secret stored — leave blank to keep.")).toBeInTheDocument();

    await userEvent.clear(dialog.getByLabelText(/Sync interval/));
    await userEvent.type(dialog.getByLabelText(/Sync interval/), "0");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));

    expect(updateMutate).toHaveBeenCalledWith({
      id: "zone-1",
      body: {
        name: "Home LAN",
        zone_name: "home.lan",
        provider: "axfr",
        network_id: "net-1",
        enabled: true,
        sync_interval_minutes: 0,
        config: { server: "10.0.0.53", tsig_name: "xfr-key", tsig_algorithm: "hmac-sha512" },
      },
    });
  });

  it("makes clearing the secret and typing a new one exclusive", async () => {
    const dialog = await openEdit("Home LAN");
    const clear = dialog.getByRole("checkbox", { name: "Clear stored secret" });
    const secret = dialog.getByLabelText("TSIG secret");

    await userEvent.click(clear);
    expect(secret).toBeDisabled();
    await userEvent.click(clear);
    await userEvent.type(secret, "bmV3");
    expect(clear).toBeDisabled();
  });

  it("clears the stored secret when the TSIG key name is removed", async () => {
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");

    await userEvent.clear(dialog.getByLabelText(/TSIG key name/));
    const clear = dialog.getByRole("checkbox", { name: "Clear stored secret" });
    expect(clear).toBeChecked();
    expect(clear).toBeDisabled();
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));

    expect(updateMutate).toHaveBeenCalledWith({
      id: "zone-1",
      body: expect.objectContaining({
        config: { server: "10.0.0.53" },
        clear_secret: true,
      }),
    });
  });

  it("refuses to clear the secret while a TSIG key name remains", async () => {
    const dialog = await openEdit("Home LAN");
    await userEvent.click(dialog.getByRole("checkbox", { name: "Clear stored secret" }));
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("A TSIG key name needs a secret");
    expect(updateMutate).not.toHaveBeenCalled();
  });

  it("can rename and disable a zone while the key is missing", async () => {
    const message = "SCANORAMA_SECRET_KEY is not configured.";
    setupDefaultMocks([{ ...axfrZone, credential_error: message }]);
    updateMutate.mockResolvedValue(axfrZone);
    const dialog = await openEdit("Home LAN");
    expect(dialog.getByText(message)).toBeInTheDocument();
    await userEvent.type(dialog.getByLabelText("Display name"), " (paused)");
    await userEvent.click(dialog.getByRole("checkbox", { name: /Enabled/ }));
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    const { body } = updateMutate.mock.calls[0][0];
    expect(body).toMatchObject({ name: "Home LAN (paused)", enabled: false });
    expect(body).not.toHaveProperty("secret");
    expect(body).not.toHaveProperty("clear_secret");
  });

  it("flags an unreadable secret before sync and allows replacement", async () => {
    const message = "Cannot decrypt the stored zone credential. Please re-enter the secret.";
    setupDefaultMocks([{ ...azureZone, last_error: undefined, credential_error: message }]);
    updateMutate.mockResolvedValue(azureZone);
    const dialog = await openEdit("Corp Private");
    expect(within(zoneRow("Corp Private")).getByText(message)).toBeInTheDocument();
    expect(dialog.getByText(message)).toBeInTheDocument();
    expect(dialog.queryByText(/leave blank to keep/)).toBeNull();
    await userEvent.type(dialog.getByLabelText("Client secret"), "replacement");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(updateMutate).toHaveBeenCalledWith({
      id: azureZone.id,
      body: expect.objectContaining({ secret: "replacement" }),
    });
  });

  it("edits an Azure zone keeping its masked client secret", async () => {
    updateMutate.mockResolvedValue(azureZone);
    const dialog = await openEdit("Corp Private");

    expect(dialog.getByLabelText("Tenant ID")).toHaveValue("tenant-1");
    expect(dialog.getByLabelText("Client secret")).toHaveValue("");
    expect(dialog.getByText("Secret stored — leave blank to keep.")).toBeInTheDocument();
    expect(dialog.queryByRole("checkbox", { name: "Clear stored secret" })).toBeNull();
    expect(dialog.getByRole("checkbox", { name: /Enabled/ })).not.toBeChecked();

    await userEvent.clear(dialog.getByLabelText("Resource group"));
    await userEvent.type(dialog.getByLabelText("Resource group"), "rg-new");
    await userEvent.click(dialog.getByRole("button", { name: "Save changes" }));

    expect(updateMutate).toHaveBeenCalledWith({
      id: "zone-2",
      body: {
        name: "Corp Private",
        zone_name: "corp.internal",
        provider: "azure_private_dns",
        enabled: false,
        sync_interval_minutes: 0,
        config: {
          tenant_id: "tenant-1",
          client_id: "client-1",
          subscription_id: "sub-1",
          resource_group: "rg-new",
        },
      },
    });
  });

  it("opens the edit modal from the detail panel", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "View records of Home LAN" }));
    const panel = within(screen.getByRole("dialog", { name: "DNS zone details" }));
    await userEvent.click(panel.getByRole("button", { name: "Edit" }));
    expect(screen.getByRole("dialog", { name: "Edit DNS Zone" })).toBeInTheDocument();
  });
});

// ── Request building ──────────────────────────────────────────────────────────

describe("buildDNSZoneRequest", () => {
  const base = {
    name: "Lab",
    zoneName: "lab.local",
    provider: "axfr" as const,
    networkId: "",
    interval: "60",
    enabled: true,
    server: "ns1",
    tsigName: "",
    tsigAlgorithm: "hmac-sha256",
    tenantId: "",
    clientId: "",
    subscriptionId: "",
    resourceGroup: "",
    secret: "",
    clearSecret: false,
  };

  it("rejects a TSIG secret without a key name", () => {
    expect(buildDNSZoneRequest({ ...base, secret: "c2VjcmV0" })).toEqual({
      error: "A TSIG secret needs a TSIG key name.",
    });
  });

  it("rejects a secret that is not base64", () => {
    expect(
      buildDNSZoneRequest({ ...base, tsigName: "k", secret: "not base64!" }),
    ).toEqual({ error: "TSIG secret must be the base64 key." });
  });

  it("requires a new secret when switching an AXFR zone to Azure", () => {
    const got = buildDNSZoneRequest(
      {
        ...base,
        provider: "azure_dns",
        tenantId: "t",
        clientId: "c",
        subscriptionId: "s",
        resourceGroup: "r",
      },
      axfrZone,
    );
    expect(got).toEqual({ error: "Client secret is required." });
  });

  it("keeps an Azure secret across the two Azure providers", () => {
    const got = buildDNSZoneRequest(
      {
        ...base,
        provider: "azure_dns",
        tenantId: "t",
        clientId: "c",
        subscriptionId: "s",
        resourceGroup: "r",
      },
      azureZone,
    );
    expect("body" in got && got.body.secret).toBeFalsy();
    expect("error" in got).toBe(false);
  });

  it("accepts bracketed IPv6 servers and rejects bad ones", () => {
    expect("body" in buildDNSZoneRequest({ ...base, server: "[fd00::53]:53" })).toBe(true);
    expect("body" in buildDNSZoneRequest({ ...base, server: "fd00::53" })).toBe(true);
    expect(buildDNSZoneRequest({ ...base, server: "ns 1" })).toEqual({
      error: "Server must not contain spaces.",
    });
  });

  it("rejects an invalid zone name", () => {
    expect(buildDNSZoneRequest({ ...base, zoneName: "bad zone" })).toEqual({
      error: 'Zone name "bad zone" is not a valid DNS name.',
    });
  });
});

describe("DNSZoneModal name length", () => {
  it("keeps a name that is too long and blocks adding the zone", async () => {
    await renderWithRouter(<DNSZonesSection />);
    await userEvent.click(screen.getByRole("button", { name: "Add zone" }));
    const dialog = within(screen.getByRole("dialog"));
    const name = dialog.getByRole<HTMLInputElement>("textbox", { name: "Display name" });
    const add = dialog.getByRole("button", { name: "Add zone" });

    fireEvent.change(name, { target: { value: "😀".repeat(255) } });
    expect(add).toBeEnabled();
    fireEvent.change(name, { target: { value: "😀".repeat(256) } });
    expect(name.value).toBe("😀".repeat(256));
    expect(dialog.getByRole("alert")).toHaveTextContent("256 of 255 characters");
    expect(add).toBeDisabled();
  });
});

// ── Keyboard ──────────────────────────────────────────────────────────────────

describe("DNSZonesSection keyboard", () => {
  async function focusFirstRow() {
    const user = userEvent.setup();
    await renderWithRouter(<DNSZonesSection />);
    const table = screen.getByRole("group", { name: "DNS zones table" });
    await tabTo(user, table);
    await user.keyboard("{ArrowDown}");
    expectHighlighted(table, 0);
    return user;
  }

  it("opens the focused zone's details on Enter", async () => {
    const user = await focusFirstRow();
    await user.keyboard("{ArrowDown}{Enter}");
    expect(screen.getByRole("dialog")).toHaveTextContent("Corp Private");
  });

  it("leaves Enter on a row's Sync button to the button", async () => {
    syncMutate.mockResolvedValue(undefined);
    const user = await focusFirstRow();
    await tabTo(user, screen.getByRole("button", { name: "Sync Home LAN now" }));
    await user.keyboard("{Enter}");
    expect(syncMutate).toHaveBeenCalledWith("zone-1");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});
