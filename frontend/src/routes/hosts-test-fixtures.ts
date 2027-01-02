import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { vi } from "vitest";
import type {
  useHosts,
  useHost,
  useHostScans,
  useUpdateHost,
  useDeleteHost,
  useBulkDeleteHosts,
} from "../api/hooks/use-hosts";

export const mockHosts = [
  {
    id: "host-1",
    ip_address: "192.168.1.1",
    hostname: "router.local",
    display_name: "router.local",
    display_name_source: "manual" as const,
    status: "up" as const,
    mac_address: "AA:BB:CC:DD:EE:FF",
    os_family: "Linux",
    os_name: "Linux 5.4",
    device_type: "router" as const,
    device_type_source: "manual" as const,
    open_ports: 3,
    observed_ports: 9,
    ports: [
      {
        port: 22,
        protocol: "tcp",
        state: "open",
        service: "ssh",
        last_seen: new Date().toISOString(),
      },
      {
        port: 80,
        protocol: "tcp",
        state: "open",
        service: "http",
        last_seen: new Date().toISOString(),
      },
      {
        port: 443,
        protocol: "tcp",
        state: "open",
        service: "https",
        last_seen: new Date().toISOString(),
      },
    ],
    last_seen: new Date().toISOString(),
    scan_count: 5,
  },
  {
    id: "host-2",
    ip_address: "192.168.1.2",
    hostname: "server.local",
    display_name: "server.local",
    display_name_source: "manual" as const,
    status: "down" as const,
    mac_address: "11:22:33:44:55:66",
    ports: [
      {
        port: 22,
        protocol: "tcp",
        state: "open",
        service: "ssh",
        last_seen: new Date().toISOString(),
      },
      {
        port: 80,
        protocol: "tcp",
        state: "open",
        service: "http",
        last_seen: new Date().toISOString(),
      },
      {
        port: 443,
        protocol: "tcp",
        state: "open",
        service: "https",
        last_seen: new Date().toISOString(),
      },
      {
        port: 8080,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
      {
        port: 8443,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
      {
        port: 9090,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
    ],
    last_seen: new Date().toISOString(),
    scan_count: 2,
  },
  {
    id: "host-3",
    ip_address: "10.0.0.1",
    hostname: undefined,
    status: "unknown" as const,
    mac_address: undefined,
    os_family: undefined,
    os_name: undefined,
    open_ports: undefined,
    observed_ports: undefined,
    ports: undefined,
    last_seen: undefined,
    scan_count: undefined,
  },
];

export function makeUseHostsResult(overrides = {}) {
  return {
    data: {
      data: mockHosts,
      pagination: { page: 1, page_size: 25, total_items: 3, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useHosts>;
}

export const mockFullHost = {
  id: "host-1",
  ip_address: "192.168.1.1",
  hostname: "router.local",
  status: "up" as const,
  mac_address: "AA:BB:CC:DD:EE:FF",
  os_family: "Linux",
  os_name: "Linux 5.4",
  os_version_detail: "5.4",
  os_confidence: 95,
  device_type: "router" as const,
  device_type_source: "inferred" as const,
  device_type_confidence: 80,
  ports: [
    {
      port: 22,
      protocol: "tcp",
      state: "open",
      service: "ssh",
      last_seen: new Date().toISOString(),
    },
    {
      port: 80,
      protocol: "tcp",
      state: "open",
      service: "http",
      last_seen: new Date().toISOString(),
    },
    {
      port: 443,
      protocol: "tcp",
      state: "closed",
      service: "https",
      last_seen: new Date().toISOString(),
    },
  ],
  first_seen: new Date().toISOString(),
  last_seen: new Date().toISOString(),
  scan_count: 5,
};

export function makeUseHostResult(overrides = {}) {
  return {
    data: mockFullHost,
    isLoading: false,
    isError: false,
    error: null,
    ...overrides,
  } as unknown as ReturnType<typeof useHost>;
}

export function makeUseHostScansResult(overrides = {}) {
  return {
    data: {
      data: [
        {
          id: "scan-1",
          name: "quick-scan",
          scan_type: "connect",
          status: "completed",
          targets: ["192.168.1.1"],
          started_at: new Date().toISOString(),
          created_at: new Date().toISOString(),
        },
      ],
      pagination: { page: 1, page_size: 5, total_items: 1, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useHostScans>;
}

export function makeMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue({}),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useUpdateHost>;
}

export function makeDeleteMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useDeleteHost>;
}

export function makeBulkDeleteMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue({ deleted: 0 }),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useBulkDeleteHosts>;
}

/** Opens the panel with the filters that are not in the bar. */
export const openFilters = () => userEvent.click(screen.getByRole("button", { name: /^Filters/ }));

/** Picks an entry of the "More" menu. */
export async function pickMore(entry: string) {
  await userEvent.click(screen.getByRole("button", { name: "More" }));
  await userEvent.click(screen.getByRole("menuitem", { name: entry }));
}
