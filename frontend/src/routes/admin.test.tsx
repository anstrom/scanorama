/* eslint-disable @typescript-eslint/no-explicit-any */
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expectTablePagination } from "../test/pagination";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderWithRouter } from "../test/utils";
import { WorkersCard } from "./admin/workers-card";
import { WebhooksCard } from "./admin/webhooks-card";
import { AdminStatusPage, AdminWebhooksPage } from "./admin";
import { ApiError } from "../api/errors";
import {
  markSessionKnown,
  resetAuthForTests,
} from "../lib/auth";

// Mock WsManager so LogViewer doesn't try to open a real WebSocket.
// The class is defined inline inside the factory to avoid hoisting issues
// (vi.mock factories are hoisted to the top of the file before any declarations).
vi.mock("../lib/ws", () => ({
  WsManager: class {
    connect() {}
    disconnect() {}
    on() {
      return () => {};
    }
    onStatusChange() {
      return () => {};
    }
    getStatus() {
      return "disconnected";
    }
  },
}));

vi.mock("../api/hooks/use-system", () => ({
  useAdminStatus: vi.fn(),
  useSNMPCredentialWarnings: vi.fn(),
  useWorkers: vi.fn(),
  useVersion: vi.fn(),
  useLogs: vi.fn(),
}));

vi.mock("../api/hooks/use-dashboard", () => ({
  useSettings: vi.fn(),
  useUpdateSetting: vi.fn(),
}));

vi.mock("../api/hooks/use-webhooks", async (importOriginal) => ({
  // Keep the pure helpers (describeTestFailure, WEBHOOK_TEST_HINT) real.
  ...(await importOriginal<typeof import("../api/hooks/use-webhooks")>()),
  useWebhooks: vi.fn(),
  useCreateWebhook: vi.fn(),
  useUpdateWebhook: vi.fn(),
  useDeleteWebhook: vi.fn(),
  useTestWebhook: vi.fn(),
  useDeliveryLogs: vi.fn(),
}));

import {
  useAdminStatus,
  useSNMPCredentialWarnings,
  useWorkers,
  useVersion,
  useLogs,
} from "../api/hooks/use-system";
import { useSettings, useUpdateSetting } from "../api/hooks/use-dashboard";
vi.mock("../api/hooks/use-sessions", () => ({
  useSessions: vi.fn(),
  useRevokeSession: vi.fn(),
  useRevokeUserSessions: vi.fn(),
}));

import {
  useSessions,
  useRevokeSession,
  useRevokeUserSessions,
} from "../api/hooks/use-sessions";
import {
  useWebhooks,
  useCreateWebhook,
  useUpdateWebhook,
  useDeleteWebhook,
  useTestWebhook,
  useDeliveryLogs,
} from "../api/hooks/use-webhooks";
const mockUseAdminStatus = vi.mocked(useAdminStatus);
const mockUseWorkers = vi.mocked(useWorkers);
const mockUseVersion = vi.mocked(useVersion);
const mockUseLogs = vi.mocked(useLogs);
const mockUseSettings = vi.mocked(useSettings);
const mockUseUpdateSetting = vi.mocked(useUpdateSetting);
const mockUseWebhooks = vi.mocked(useWebhooks);
const mockUseCreateWebhook = vi.mocked(useCreateWebhook);
const mockUseUpdateWebhook = vi.mocked(useUpdateWebhook);
const mockUseDeleteWebhook = vi.mocked(useDeleteWebhook);
const mockUseTestWebhook = vi.mocked(useTestWebhook);
const mockUseDeliveryLogs = vi.mocked(useDeliveryLogs);

beforeEach(() => {
  vi.clearAllMocks();
  // Auth off: no role, and the session check has answered.
  resetAuthForTests();
  markSessionKnown();
  vi.mocked(useSNMPCredentialWarnings).mockReturnValue({ data: [] } as any);
  vi.mocked(useSessions).mockReturnValue({
    data: [],
    isLoading: false,
    isError: false,
  } as any);
  vi.mocked(useRevokeSession).mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as any);
  vi.mocked(useRevokeUserSessions).mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as any);
  // Default: not loading, no data — SystemStatusCard renders real UI (including "System Status" heading)
  mockUseAdminStatus.mockReturnValue({
    data: null,
    isLoading: false,
    isError: false,
  } as any);
  mockUseWorkers.mockReturnValue({
    data: { workers: [] },
    isLoading: false,
    isError: false,
  } as any);
  mockUseVersion.mockReturnValue({ data: null, isLoading: false } as any);
  mockUseLogs.mockReturnValue({
    data: {
      pages: [
        { data: [], pagination: { page: 1, page_size: 50, total_items: 0, total_pages: 0 } },
      ],
    },
    isLoading: false,
    isError: false,
  } as any);
  mockUseSettings.mockReturnValue({ data: [], isLoading: false } as any);
  mockUseUpdateSetting.mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as any);
  mockUseWebhooks.mockReturnValue({ data: [], isLoading: false, isError: false } as any);
  mockUseCreateWebhook.mockReturnValue({ mutateAsync: vi.fn(), isPending: false } as any);
  mockUseUpdateWebhook.mockReturnValue({ mutateAsync: vi.fn(), isPending: false } as any);
  mockUseDeleteWebhook.mockReturnValue({ mutateAsync: vi.fn(), isPending: false } as any);
  mockUseTestWebhook.mockReturnValue({ mutateAsync: vi.fn(), isPending: false } as any);
  mockUseDeliveryLogs.mockReturnValue({ data: [], isLoading: false } as any);
});

describe("Admin sections", () => {
  it("pages the worker pool", async () => {
    const workers = Array.from({ length: 32 }, (_, i) => ({ id: String(i), status: "idle" }));
    mockUseWorkers.mockReturnValue({ data: { workers } } as unknown as ReturnType<typeof useWorkers>);
    await renderWithRouter(<WorkersCard />);
    await expectTablePagination(workers.length);
  });

  it("pages webhook endpoints", async () => {
    const data = Array.from({ length: 32 }, (_, i) => ({
      id: String(i), url: "Endpoint " + i, events: [], enabled: true, created_at: "2026-01-01",
    }));
    mockUseWebhooks.mockReturnValue({ data } as unknown as ReturnType<typeof useWebhooks>);
    await renderWithRouter(<WebhooksCard />);
    await expectTablePagination(data.length);
  });

  it("leaves the page heading to the top bar and shows System Status", async () => {
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.queryByRole("heading", { name: "Admin" })).toBeNull();
    expect(screen.getByText("System Status")).toBeInTheDocument();
  });

  describe("database status", () => {
    const withDatabase = (database: Record<string, unknown> | undefined) =>
      mockUseAdminStatus.mockReturnValue({
        data: { admin_status: "active", database },
        isLoading: false,
        isError: false,
      } as any);

    it("shows connected when the database answers", async () => {
      withDatabase({ configured: true, connected: true });
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.getByText("connected")).toHaveClass("text-success");
    });

    it("shows disconnected with the error when the ping fails", async () => {
      withDatabase({
        configured: true,
        connected: false,
        error: "connection refused",
      });
      await renderWithRouter(<AdminStatusPage />);
      const badge = screen.getByText("disconnected");
      expect(badge).toHaveClass("text-danger");
      expect(badge.parentElement).toHaveAttribute("title", "connection refused");
    });

    it("shows not configured when the server has no database", async () => {
      withDatabase({ configured: false, connected: false });
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.getByText("not configured")).toHaveClass("text-text-muted");
    });

    it("shows a dash when the response carries no database info", async () => {
      withDatabase(undefined);
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.queryByText("connected")).not.toBeInTheDocument();
      expect(screen.queryByText("disconnected")).not.toBeInTheDocument();
      const label = screen.getByText("Database");
      expect(label.parentElement).toHaveTextContent(/^Database—$/);
    });
  });

  describe("nmap status", () => {
    const withNmap = (nmap: Record<string, unknown> | undefined) =>
      mockUseAdminStatus.mockReturnValue({
        data: { admin_status: "active", nmap },
        isLoading: false,
        isError: false,
      } as any);

    it("shows the version of a current nmap without a warning", async () => {
      withNmap({
        found: true,
        path: "/usr/local/bin/nmap",
        version: "7.993",
        outdated: false,
        recommended_minimum: "7.95",
      });
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.getByText("7.993")).toHaveAttribute(
        "title",
        "/usr/local/bin/nmap",
      );
      expect(screen.queryByText("outdated")).not.toBeInTheDocument();
      expect(screen.queryByRole("status")).not.toBeInTheDocument();
    });

    it("flags an outdated nmap and explains why it matters", async () => {
      withNmap({
        found: true,
        path: "/usr/bin/nmap",
        version: "7.94SVN",
        outdated: true,
        recommended_minimum: "7.95",
      });
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.getByText("outdated")).toHaveClass("text-warning");
      expect(screen.getByRole("status")).toHaveTextContent(
        "nmap 7.94SVN is older than the recommended 7.95",
      );
    });

    it("shows not found with the error when nmap is missing", async () => {
      withNmap({
        found: false,
        version: null,
        outdated: false,
        recommended_minimum: "7.95",
        error: "nmap not found in PATH",
      });
      await renderWithRouter(<AdminStatusPage />);
      const value = screen.getByText("not found");
      expect(value).toHaveClass("text-danger");
      expect(value).toHaveAttribute("title", "nmap not found in PATH");
    });

    it("shows unknown when the version could not be read", async () => {
      withNmap({
        found: true,
        path: "/usr/bin/nmap",
        version: null,
        outdated: false,
        recommended_minimum: "7.95",
        error: "exit status 2",
      });
      await renderWithRouter(<AdminStatusPage />);
      expect(screen.getByText("unknown")).toHaveAttribute(
        "title",
        "exit status 2",
      );
    });

    it("shows a dash when the response carries no nmap info", async () => {
      withNmap(undefined);
      await renderWithRouter(<AdminStatusPage />);
      const label = screen.getByText("nmap");
      expect(label.parentElement).toHaveTextContent(/^nmap—$/);
    });
  });

  it("renders the Workers section heading", async () => {
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByText("Workers")).toBeInTheDocument();
  });

  it("shows loading state while data is fetching", async () => {
    mockUseAdminStatus.mockReturnValue({
      data: null,
      isLoading: true,
      isError: false,
    } as any);
    mockUseWorkers.mockReturnValue({
      data: null,
      isLoading: true,
      isError: false,
    } as any);
    mockUseVersion.mockReturnValue({ data: null, isLoading: true } as any);
    await renderWithRouter(<AdminStatusPage />);
    // Loading skeletons should be present (no error text)
    expect(screen.queryByText(/failed to load/i)).not.toBeInTheDocument();
  });

  it("updates task start time and the shared queue count when worker data refreshes", () => {
    const now = new Date("2026-12-27T12:00:00Z");
    const clock = vi.spyOn(Date, "now").mockReturnValue(now.getTime());
    const withTask = (start_time: string, queue_size: number) =>
      mockUseWorkers.mockReturnValue({
        data: {
          queue_size,
          workers: [
            {
              id: "worker-1",
              status: "active",
              start_time: "2026-12-27T08:00:00Z",
              current_job: { type: "scan", start_time },
            },
            { id: "worker-2", status: "idle", current_job: null },
          ],
        },
        isLoading: false,
        isError: false,
      } as any);

    try {
      withTask("2026-12-27T11:55:00Z", 7);
      const { rerender } = render(<WorkersCard />);
      expect(screen.getByRole("columnheader", { name: "Task started" })).toBeInTheDocument();
      const row = screen.getByRole("row", { name: /worker-1/ });
      expect(within(row).getByRole("cell", { name: "5m ago" })).toBeInTheDocument();
      expect(screen.getByText("2 workers · 7 queued")).toBeInTheDocument();

      withTask("2026-12-27T11:59:30Z", 0);
      rerender(<WorkersCard />);
      expect(within(row).getByRole("cell", { name: "just now" })).toBeInTheDocument();
      expect(screen.getByText("2 workers · 0 queued")).toBeInTheDocument();
    } finally {
      clock.mockRestore();
    }
  });

  it.each([
    ["idle", null],
    ["active", { type: "scan" }],
    ["active", { type: "scan", start_time: "invalid" }],
  ])("shows a dash for a %s worker without a task start time (%j)", async (status, current_job) => {
    mockUseWorkers.mockReturnValue({
      data: {
        workers: [
          {
            id: "w1",
            status,
            current_job,
            start_time: new Date().toISOString(),
          },
        ],
      },
      isLoading: false,
      isError: false,
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    const row = screen.getByRole("row", { name: /w1/ });
    expect(within(row).getAllByRole("cell")[3]).toHaveTextContent(/^—$/);
  });

  it("shows the average job duration when jobs have run", async () => {
    mockUseWorkers.mockReturnValue({
      data: {
        avg_job_duration: 12_400_000_000, // 12.4s in nanoseconds
        workers: [{ id: "w1", status: "idle", current_job: null }],
      },
      isLoading: false,
      isError: false,
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByText(/avg job 12\.4 s/)).toBeInTheDocument();
  });

  it("omits the average job duration before any job has run", async () => {
    mockUseWorkers.mockReturnValue({
      data: {
        avg_job_duration: 0,
        workers: [{ id: "w1", status: "idle", current_job: null }],
      },
      isLoading: false,
      isError: false,
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.queryByText(/avg job/)).not.toBeInTheDocument();
  });

  it("shows an error instead of 'no workers' when they fail to load", async () => {
    mockUseWorkers.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByText("Failed to load workers.")).toBeInTheDocument();
    expect(screen.queryByText("No workers running")).not.toBeInTheDocument();
  });

  it("shows empty state when no workers are running", async () => {
    mockUseWorkers.mockReturnValue({
      data: { workers: [], queue_size: 0 },
      isLoading: false,
      isError: false,
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByText(/no workers running/i)).toBeInTheDocument();
    expect(screen.getByText("0 workers · 0 queued")).toBeInTheDocument();
  });

  it("shows error state when webhooks fail to load", async () => {
    mockUseWebhooks.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
      error: new Error("fetch failed"),
    } as any);
    await renderWithRouter(<AdminWebhooksPage />);
    expect(screen.getByText(/failed to load webhooks/i)).toBeInTheDocument();
  });

  it("explains webhook payloads and failure events in the add form", async () => {
    await renderWithRouter(<AdminWebhooksPage />);
    await userEvent.click(screen.getAllByRole("button", { name: "Add webhook" })[0]);
    expect(screen.getByText(/signed JSON POST of \{type, payload, fired_at\}/)).toBeInTheDocument();
    expect(screen.getByText(/also fire when a job fails/)).toHaveTextContent(
      /scan_id is the queue job ID/,
    );
  });

  describe("webhook Test button", () => {
    const endpoint = {
      id: "ep-1",
      url: "http://127.0.0.1:18099/hook",
      secret: "",
      events: ["scan.completed"],
      enabled: true,
      created_at: "2026-12-14T17:55:44Z",
      updated_at: "2026-12-14T17:55:44Z",
    };

    beforeEach(() => {
      mockUseWebhooks.mockReturnValue({ data: [endpoint], isLoading: false, isError: false } as any);
    });

    it("asks before deleting a webhook and lets the user cancel", async () => {
      const mutateAsync = vi.fn().mockResolvedValue(undefined);
      mockUseDeleteWebhook.mockReturnValue({ mutateAsync, isPending: false } as any);
      await renderWithRouter(<AdminWebhooksPage />);
      await userEvent.click(screen.getByText("Delete"));
      expect(screen.getByText(`Delete webhook for ${endpoint.url}?`)).toBeVisible();
      await userEvent.click(screen.getByText("Cancel"));
      expect(mutateAsync).not.toHaveBeenCalled();
      await userEvent.click(screen.getByText("Delete"));
      await userEvent.click(screen.getByText("Confirm"));
      expect(mutateAsync).toHaveBeenCalledWith(endpoint.id);
    });

    it("keeps the row and Cancel buttons readable: none has the primary fill", async () => {
      await renderWithRouter(<AdminWebhooksPage />);
      await userEvent.click(screen.getAllByRole("button", { name: /add webhook/i })[0]);

      for (const name of [/^disable$/i, /^test$/i, /^delete$/i, /^cancel$/i]) {
        expect(screen.getByRole("button", { name })).not.toHaveClass("bg-action");
      }
      expect(screen.getByRole("button", { name: /^delete$/i })).toHaveClass("text-danger");
    });

    it("explains what Test does in its tooltip", async () => {
      await renderWithRouter(<AdminWebhooksPage />);
      expect(
        screen.getByRole("button", { name: /^test$/i }).parentElement,
      ).toHaveAttribute(
        "title",
        expect.stringMatching(/sample webhook\.test event/),
      );
    });

    it("shows the delivery error next to the button when the endpoint fails", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(
        new ApiError(502, {
          error: "Bad Gateway",
          message: "http post: dial tcp 127.0.0.1:18099: connect: connection refused",
        }),
      );
      mockUseTestWebhook.mockReturnValue({ mutateAsync, isPending: false } as any);

      await renderWithRouter(<AdminWebhooksPage />);
      await userEvent.click(screen.getByRole("button", { name: /^test$/i }));

      expect(mutateAsync).toHaveBeenCalledWith("ep-1");
      expect(within(screen.getByRole("table")).getByRole("alert")).toHaveTextContent(
        "Test delivery failed: http post: dial tcp 127.0.0.1:18099: connect: connection refused",
      );
    });

    it("disables Test for a disabled webhook, which the API refuses", async () => {
      mockUseWebhooks.mockReturnValue({
        data: [{ ...endpoint, enabled: false }],
        isLoading: false,
        isError: false,
      } as any);

      await renderWithRouter(<AdminWebhooksPage />);
      const button = screen.getByRole("button", { name: /^test$/i });
      expect(button).toBeDisabled();
      expect(button.parentElement).toHaveAttribute(
        "title",
        "Enable this webhook to send a test delivery",
      );
    });

    it("enables Test for an enabled webhook", async () => {
      await renderWithRouter(<AdminWebhooksPage />);
      expect(screen.getByRole("button", { name: /^test$/i })).toBeEnabled();
    });

    it("clears the error after a later test succeeds", async () => {
      const mutateAsync = vi
        .fn()
        .mockRejectedValueOnce(new ApiError(502, { message: "non-2xx response: 503" }))
        .mockResolvedValueOnce(undefined);
      mockUseTestWebhook.mockReturnValue({ mutateAsync, isPending: false } as any);

      await renderWithRouter(<AdminWebhooksPage />);
      const button = screen.getByRole("button", { name: /^test$/i });
      await userEvent.click(button);
      expect(within(screen.getByRole("table")).getByRole("alert")).toHaveTextContent("non-2xx response: 503");

      await userEvent.click(button);
      expect(within(screen.getByRole("table")).queryByRole("alert")).not.toBeInTheDocument();
    });
  });
});

describe("SNMP credential warnings", () => {
  it("identifies the affected scope and how to re-enter credentials", async () => {
    vi.mocked(useSNMPCredentialWarnings).mockReturnValue({
      data: [{ id: "id", version: "v2c", credential_error: "Re-enter the credential" }],
    } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByRole("alert")).toHaveTextContent("Global (v2c) — Re-enter the credential");
    expect(screen.getByText("PUT /api/v1/admin/snmp/credentials")).toBeInTheDocument();
  });

  it("shows no warning for healthy credentials", async () => {
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.queryByText("SNMP credentials")).toBeNull();
  });

  it("reports an unavailable credential check", async () => {
    vi.mocked(useSNMPCredentialWarnings).mockReturnValue({ isError: true } as any);
    await renderWithRouter(<AdminStatusPage />);
    expect(screen.getByText(/Could not check stored SNMP/)).toBeInTheDocument();
  });
});
