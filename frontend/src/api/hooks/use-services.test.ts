import { waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { ApiError } from "../errors";
import {
  useServices,
  useServiceReport,
  useReportDevices,
  useServiceHosts,
  useServiceSummary,
} from "./use-services";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
    POST: vi.fn(),
    PUT: vi.fn(),
    DELETE: vi.fn(),
  },
}));

import { api } from "../client";
const mockGet = vi.mocked(api.GET);

const ok = (data: unknown): ReturnType<typeof mockGet> =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(),
  }) as ReturnType<typeof mockGet>;

const fail = (msg = "boom"): ReturnType<typeof mockGet> =>
  Promise.resolve({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status: 500 }),
  }) as ReturnType<typeof mockGet>;

const pending = (): ReturnType<typeof mockGet> =>
  new Promise(() => {}) as ReturnType<typeof mockGet>;

const pagination = { page: 1, page_size: 50, total_items: 1, total_pages: 1 };

// ── useServices ───────────────────────────────────────────────────────────────

describe("useServices", () => {
  beforeEach(() => vi.resetAllMocks());

  it("is loading until the request settles", () => {
    mockGet.mockImplementation((() => pending()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServices());
    expect(result.current.isLoading).toBe(true);
    expect(result.current.data).toBeUndefined();
  });

  it("returns the service groups and passes the filters as query", async () => {
    const group = {
      service: "ssh",
      product: "OpenSSH",
      version: "9.6p1",
      ports: ["22/tcp"],
      host_count: 3,
      signals: ["version_spread"],
    };
    mockGet.mockImplementation((() =>
      ok({ data: [group], pagination })) as typeof mockGet);

    const params = {
      search: "ssh",
      attention: "version_spread" as const,
      port: 22,
      page: 2,
    };
    const { result } = renderHookWithQuery(() => useServices(params));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith("/services", {
      params: { query: params },
    });
    expect(result.current.data?.data).toEqual([group]);
    expect(result.current.data?.pagination?.total_items).toBe(1);
  });

  it("surfaces a failed request as an ApiError with the status", async () => {
    mockGet.mockImplementation((() => fail("db down")) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServices());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error).toBeInstanceOf(ApiError);
    expect((result.current.error as ApiError).status).toBe(500);
    expect(result.current.error?.message).toBe("db down");
  });
});

// ── useServiceHosts ───────────────────────────────────────────────────────────

describe("useServiceHosts", () => {
  beforeEach(() => vi.resetAllMocks());

  it("is loading until the request settles", () => {
    mockGet.mockImplementation((() => pending()) as typeof mockGet);
    const { result } = renderHookWithQuery(() =>
      useServiceHosts({ service: "ssh" }),
    );
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the hosts and keeps an empty product in the query", async () => {
    const host = {
      host_id: "h1",
      ip_address: "10.0.0.5",
      hostname: "nas",
      port: 23,
      protocol: "tcp",
      banner: "",
    };
    mockGet.mockImplementation((() =>
      ok({ data: [host], pagination })) as typeof mockGet);

    const params = { service: "telnet", product: "", version: "" };
    const { result } = renderHookWithQuery(() => useServiceHosts(params));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    // An empty product means "ports without a product", not "any product".
    expect(mockGet).toHaveBeenCalledWith("/services/hosts", {
      params: { query: params },
    });
    expect(result.current.data?.data).toEqual([host]);
  });

  it("does not fetch while disabled or without a service", () => {
    const disabled = renderHookWithQuery(() =>
      useServiceHosts({ service: "ssh" }, false),
    );
    const noService = renderHookWithQuery(() =>
      useServiceHosts({ service: "" }),
    );
    expect(disabled.result.current.fetchStatus).toBe("idle");
    expect(noService.result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("surfaces a failed request as an ApiError", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() =>
      useServiceHosts({ service: "ssh" }),
    );
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error).toBeInstanceOf(ApiError);
  });
});

// ── useServiceSummary ─────────────────────────────────────────────────────────

describe("useServiceSummary", () => {
  beforeEach(() => vi.resetAllMocks());

  it("is loading until the request settles", () => {
    mockGet.mockImplementation((() => pending()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServiceSummary());
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the summary for the given scope", async () => {
    const summary = {
      open_ports: 80,
      hosts: 36,
      services: 15,
      products: 9,
      attention: { cleartext: 1 },
      version_spread: [
        {
          service: "ssh",
          product: "OpenSSH",
          host_count: 6,
          versions: [{ version: "7.4p1", host_count: 1 }],
        },
      ],
    };
    mockGet.mockImplementation((() => ok(summary)) as typeof mockGet);

    const params = { network_id: "n1" };
    const { result } = renderHookWithQuery(() => useServiceSummary(params));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith("/services/summary", {
      params: { query: params },
    });
    expect(result.current.data).toEqual(summary);
  });

  it("surfaces a failed request as an ApiError", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServiceSummary());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.error).toBeInstanceOf(ApiError);
  });
});

describe("useServiceReport", () => {
  beforeEach(() => vi.resetAllMocks());

  it("loads the selected report with its own filters", async () => {
    mockGet.mockImplementation((() => ok({ data: [{ name: "Sample" }], pagination })) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServiceReport("web", { search: "amp" }));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data[0].name).toBe("Sample"));
    expect(mockGet).toHaveBeenCalledWith("/services/reports/{kind}", {
      params: { path: { kind: "web" }, query: { search: "amp" } },
    });
  });

  it("surfaces errors", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useServiceReport("ssh", {}));
    await waitFor(() => expect(result.current.error).toBeInstanceOf(ApiError));
  });
});

describe("useReportDevices", () => {
  beforeEach(() => vi.resetAllMocks());
  it("loads a page by key", async () => {
    mockGet.mockImplementation((() => ok({ data: [{ display_name: "Sample" }], pagination })) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useReportDevices("web", "key", 2, 25));
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.data?.data[0].display_name).toBe("Sample"));
    expect(mockGet).toHaveBeenCalledWith("/services/reports/{kind}/{key}/devices", {
      params: { path: { kind: "web", key: "key" }, query: { page: 2, page_size: 25 } },
    });
  });

  it("surfaces errors", async () => {
    mockGet.mockImplementation((() => fail()) as typeof mockGet);
    const { result } = renderHookWithQuery(() => useReportDevices("ssh", "key", 1, 50));
    await waitFor(() => expect(result.current.error).toBeInstanceOf(ApiError));
  });
});
