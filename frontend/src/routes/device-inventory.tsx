import { matchesDevice } from "../lib/device-search";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { Cpu, Network } from "lucide-react";
import { AddressPrefixReviews } from "./address-prefix-reviews";
import { useDevices } from "../api/hooks/use-devices";
import { useHosts } from "../api/hooks/use-hosts";
import { PaginationBar, Skeleton, StatCard } from "../components";
import {
  DataTable,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "../components/data-table";
import { serializeFilter, type FilterGroup } from "../lib/filter-expr";
import { deviceTypeLabel } from "../lib/device-types";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { useCan } from "../lib/permissions";

const PAGE_SIZE = 50;
// Share one expression between the API total and the bookmarkable Hosts view.
const unassigned: FilterGroup = {
  op: "AND",
  conditions: [{ field: "device_assignment", cmp: "is", value: "unassigned" }],
};

export function DeviceInventoryPage() {
  const devices = useDevices();
  const addresses = useHosts({
    filter: JSON.stringify(unassigned),
    page: 1,
    page_size: 1,
  });
  // Identification is a per-host write; readers only see where addresses are.
  const canIdentify = useCan("POST", "/hosts/x/identify");
  const [search, setSearch] = useState("");
  const [page, setPage] = useState(1);
  const term = search.trim().toLowerCase();
  const matches = (devices.data ?? []).filter((device) =>
    matchesDevice(device, term),
  );
  const pages = Math.ceil(matches.length / PAGE_SIZE);
  const current = Math.min(page, Math.max(pages, 1));
  const start = (current - 1) * PAGE_SIZE;

  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        <StatCard
          icon={Cpu}
          label="Identified devices"
          loading={devices.isLoading}
          value={
            devices.isError ? "Unavailable" : (devices.data?.length ?? "—")
          }
          subtext="Includes devices with no current IP address"
        />
        <StatCard
          icon={Network}
          label="Unassigned addresses"
          loading={addresses.isLoading}
          value={
            addresses.isError
              ? "Unavailable"
              : (addresses.data?.pagination?.total_items ?? "—")
          }
          href="/hosts"
          search={{ filter: serializeFilter(unassigned) }}
          subtext="View addresses without a device link in Hosts →"
        />
      </div>
      <AddressPrefixReviews devices={devices.data} />
      {devices.isLoading ? (
        <Skeleton className="h-24 w-full" />
      ) : devices.isError ? (
        <p role="alert" className="text-sm text-danger">
          Failed to load devices.
        </p>
      ) : !devices.data?.length ? (
        <div className="space-y-1 text-sm text-text-secondary">
          <p>
            No devices identified yet. Scanorama checks for named hosts every
            minute. Refresh this page to see new devices. Unassigned addresses
            remain searchable in Hosts.
          </p>
          {canIdentify && (
            <p>
              To create the first device, open an{" "}
              <Link
                to="/hosts"
                search={{ filter: serializeFilter(unassigned) }}
                className="text-accent hover:underline"
              >
                unassigned address
              </Link>{" "}
              in Hosts and choose Identify device on its Overview. Only that IP
              address is linked. MAC ownership does not change.
            </p>
          )}
        </div>
      ) : (
        <>
          <input
            className={controlStyles.field}
            type="search"
            aria-label="Search devices"
            placeholder="Name, IP, MAC, vendor, ID, tag, type or OS"
            value={search}
            onChange={(event) => {
              setSearch(event.target.value);
              setPage(1);
            }}
          />
          <p className="text-xs text-text-muted">
            Named hosts get separate devices, even when names match. Open an
            unassigned address in Hosts to review it.
          </p>
          <TableCard
            footer={
              pages > 1 && (
                <PaginationBar
                  page={current}
                  totalPages={pages}
                  onPrev={() => setPage(current - 1)}
                  onNext={() => setPage(current + 1)}
                  summary={`${matches.length} devices`}
                />
              )
            }
          >
            <DataTable aria-label="Devices">
              <TableHead>
                <Th>Device</Th>
                <Th>Current IPs</Th>
                <Th>Observed MAC</Th>
                <Th>Vendor</Th>
              </TableHead>
              <tbody>
                {matches.length === 0 && (
                  <TableMessage colSpan={4}>No matching devices.</TableMessage>
                )}
                {matches.slice(start, start + PAGE_SIZE).map((device) => (
                  <tr key={device.id} className={tableStyles.row}>
                    <Td>
                      {device.id ? (
                        <Link
                          to="/devices/$id"
                          params={{ id: device.id }}
                          className="break-all text-accent hover:underline"
                        >
                          {device.name?.trim() || "Unnamed device"}
                          <span className="block font-mono text-[11px] text-text-muted">
                            <span title={device.id}>
                              {device.id.slice(0, 8)}
                            </span>
                          </span>
                        </Link>
                      ) : (
                        device.name || "Unnamed device"
                      )}
                      <div className="text-text-secondary break-words">
                        {[
                          device.manual_device_type
                            ? deviceTypeLabel(device.manual_device_type)
                            : device.addresses?.length === 1 &&
                              device.addresses[0].device_type &&
                              deviceTypeLabel(device.addresses[0].device_type),
                          device.manual_os_family,
                          ...(device.tags ?? []),
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </div>
                    </Td>
                    {(["address", "mac", "vendor"] as const).map((key) => (
                      <Td key={key} className="whitespace-nowrap">
                        {device.addresses?.length
                          ? device.addresses.map((a) => (
                              <div
                                key={a.address}
                                className={
                                  key === "vendor"
                                    ? "leading-6"
                                    : "font-mono text-xs leading-6"
                                }
                              >
                                {a[key] || "—"}
                              </div>
                            ))
                          : key === "address"
                            ? "No current IP"
                            : "—"}
                      </Td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </DataTable>
          </TableCard>
        </>
      )}
    </div>
  );
}
