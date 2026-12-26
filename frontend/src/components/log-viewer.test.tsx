import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { onlineManager } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createQueryWrapper } from "../test/utils";
import type { LogEntry } from "../api/hooks/use-system";

/** The live connection, which the tests open and feed by hand. */
const ws = vi.hoisted(() => ({
  setStatus: (() => {}) as (status: string) => void,
  handlers: new Map<string, (msg: { data: unknown }) => void>(),
}));
vi.mock("../lib/ws", () => ({
  WsManager: class {
    connect() {}
    disconnect() {}
    on(type: string, handler: (msg: { data: unknown }) => void) {
      ws.handlers.set(type, handler);
      return () => ws.handlers.delete(type);
    }
    onStatusChange(cb: (status: string) => void) {
      ws.setStatus = cb;
      return () => {};
    }
  },
}));
vi.mock("../api/client", () => ({ api: { GET: vi.fn() } }));

import { api } from "../api/client";
import { LogViewer } from "./log-viewer";

const mockGet = vi.mocked(api.GET);

/** The server's log buffer, oldest first. */
let buffer: LogEntry[];

function log(level: string, message: string) {
  const time = new Date(Date.UTC(2026, 0, 1) + buffer.length * 1000).toISOString();
  buffer.push({ time, level, message });
}

interface LogsQuery {
  levels?: string[];
  search?: string;
  until?: string;
  page: number;
  page_size: number;
}

/** Answers like GET /admin/logs: filtered, newest first, one page. */
function serveLogs(_path: unknown, init: unknown) {
  const { query } = (init as { params: { query: LogsQuery } }).params;
  const matching = buffer
    .filter((e) => !query.levels || query.levels.includes(e.level))
    .filter((e) => !query.search || e.message.includes(query.search))
    .filter((e) => !query.until || e.time <= query.until)
    .reverse();
  const start = (query.page - 1) * query.page_size;
  return Promise.resolve({
    data: {
      data: matching.slice(start, start + query.page_size),
      pagination: {
        page: query.page,
        page_size: query.page_size,
        total_items: matching.length,
        total_pages: Math.ceil(matching.length / query.page_size),
      },
    },
    error: undefined,
    response: new Response(),
  });
}

const failure = {
  data: undefined,
  error: { message: "unavailable" },
  response: new Response(null, { status: 500 }),
};

const respondWith = (impl: (path: unknown, init: unknown) => Promise<unknown>) =>
  mockGet.mockImplementation(impl as unknown as typeof api.GET);

function renderViewer() {
  const { Wrapper, queryClient } = createQueryWrapper();
  render(<LogViewer />, { wrapper: Wrapper });
  return queryClient;
}

const shownMessages = () => screen.queryAllByText(/^(error|info) \d+$/).map((e) => e.textContent);
const loadMore = () => screen.queryByRole("button", { name: /load more/i });
const retry = () => screen.queryByRole("button", { name: "Retry" });

beforeEach(() => {
  vi.clearAllMocks();
  respondWith(serveLogs);
  // Two errors followed by 60 other entries: the errors are on page 2.
  buffer = [];
  log("error", "error 1");
  log("error", "error 2");
  for (let i = 1; i <= 60; i++) log("info", `info ${i}`);
});

afterEach(() => onlineManager.setOnline(true));

describe("LogViewer without a live connection", () => {
  it("finds entries of a level beyond the first page", async () => {
    renderViewer();
    await screen.findByText("info 60");
    expect(screen.queryByText("error 2")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "Error" }));

    await screen.findByText("error 2");
    expect(shownMessages()).toEqual(["error 2", "error 1"]);
    expect(loadMore()).toBeNull();
  });

  it("filters by several levels", async () => {
    log("warn", "a warning");
    renderViewer();
    await screen.findByText("a warning");

    await userEvent.click(screen.getByRole("button", { name: "Warn" }));
    await userEvent.click(screen.getByRole("button", { name: "Error" }));

    await screen.findByText("error 1");
    expect(screen.getByText("a warning")).toBeInTheDocument();
    expect(screen.queryByText("info 60")).toBeNull();
  });

  it("adds more entries below, without repeats when new ones were logged", async () => {
    renderViewer();
    await screen.findByText("info 60");
    expect(loadMore()).toHaveTextContent("(1 / 2)");

    log("info", "info 61");
    await userEvent.click(loadMore()!);

    await screen.findByText("error 1");
    expect(shownMessages()).toEqual([
      ...Array.from({ length: 60 }, (_, i) => `info ${60 - i}`),
      "error 2",
      "error 1",
    ]);
    expect(loadMore()).toBeNull();
  });

  it("keeps the entries and reports it when loading more fails", async () => {
    renderViewer();
    await screen.findByText("info 60");

    respondWith(() => Promise.resolve(failure));
    await userEvent.click(loadMore()!);

    expect(await screen.findByText("Failed to load more entries.")).toBeInTheDocument();
    expect(screen.getByText("info 60")).toBeInTheDocument();
    expect(retry()).toBeNull();

    respondWith(serveLogs);
    await userEvent.click(loadMore()!);

    await screen.findByText("error 1");
    expect(screen.queryByText("Failed to load more entries.")).toBeNull();
  });

  it("does not report an empty log when loading fails", async () => {
    respondWith(() => Promise.resolve(failure));
    renderViewer();

    expect(await screen.findByText("Failed to load log entries.")).toBeInTheDocument();
    expect(screen.queryByText("No log entries found")).toBeNull();
  });

  it("reports a failed refetch and keeps the entries it has", async () => {
    const queryClient = renderViewer();
    await screen.findByText("info 60");

    respondWith(() => Promise.resolve(failure));
    await act(() => queryClient.refetchQueries());

    expect(await screen.findByRole("alert")).toHaveTextContent(/failed to load .* out of date/i);
    expect(screen.getByText("info 60")).toBeInTheDocument();
    // Loading another page would clear the warning without refreshing this one.
    expect(loadMore()).toBeNull();
    expect(retry()).toBeInTheDocument();
  });

  it("refreshes the entries and offers more again after a successful retry", async () => {
    const queryClient = renderViewer();
    await screen.findByText("info 60");
    respondWith(() => Promise.resolve(failure));
    await act(() => queryClient.refetchQueries());

    log("info", "info 61");
    respondWith(serveLogs);
    await userEvent.click(await screen.findByRole("button", { name: "Retry" }));

    await screen.findByText("info 61");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(retry()).toBeNull();
    expect(loadMore()).toBeInTheDocument();
  });

  it("does not load more while a refetch is running, which it would cancel", async () => {
    const queryClient = renderViewer();
    await screen.findByText("info 60");

    respondWith(() => new Promise(() => {}));
    act(() => void queryClient.refetchQueries());

    await waitFor(() => expect(loadMore()).toBeDisabled());
  });

  it("does not load more while a refetch waits for the network", async () => {
    const queryClient = renderViewer();
    await screen.findByText("info 60");
    log("info", "info 61");

    act(() => {
      onlineManager.setOnline(false);
      void queryClient.refetchQueries();
    });
    await waitFor(() => expect(loadMore()).toBeDisabled());

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByText("info 61")).toBeInTheDocument();
    await waitFor(() => expect(loadMore()).toBeEnabled());
  });

  it("does not call the log empty when refetching an empty result fails", async () => {
    buffer = [];
    const queryClient = renderViewer();
    await screen.findByText("No log entries found");

    respondWith(() => Promise.resolve(failure));
    await act(() => queryClient.refetchQueries());

    expect(await screen.findByRole("alert")).toHaveTextContent(/failed to load/i);
    expect(screen.queryByText("No log entries found")).toBeNull();
  });

  it("neither repeats nor skips entries stored out of time order", async () => {
    // The entry stored last, so listed first, was logged just before the other.
    const [older, newer] = buffer.slice(-2);
    [older.time, newer.time] = [newer.time, older.time];
    renderViewer();
    await screen.findByText("info 60");

    await userEvent.click(loadMore()!);

    await screen.findByText("error 1");
    expect([...shownMessages()].sort()).toEqual(buffer.map((e) => e.message).sort());
  });

  it("says so when no entry matches", async () => {
    renderViewer();
    await screen.findByText("info 60");

    await userEvent.click(screen.getByRole("button", { name: "Debug" }));

    expect(await screen.findByText("No log entries found")).toBeInTheDocument();
  });
});

describe("LogViewer with a live connection", () => {
  it("filters the live entries itself", async () => {
    renderViewer();
    await waitFor(() => expect(ws.handlers.has("log_history")).toBe(true));
    act(() => {
      ws.setStatus("connected");
      ws.handlers.get("log_history")!({ data: { entries: buffer.slice(0, 5), total: 5 } });
    });
    mockGet.mockClear();

    await userEvent.click(screen.getByRole("button", { name: "Error" }));

    expect(shownMessages()).toEqual(["error 1", "error 2"]);
    expect(loadMore()).toBeNull();
    expect(mockGet).not.toHaveBeenCalled();
  });
});
