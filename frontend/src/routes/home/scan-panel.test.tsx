import { QueryClientProvider } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { createTestQueryClient, renderWithRouter } from "../../test/utils";

vi.mock("../../api/client", () => ({ api: { GET: vi.fn() }, apiFetch: vi.fn() }));

import { api } from "../../api/client";
import { ScanPanel } from "./scan-panel";
import type { ScanResponse } from "./scans-section";

const mockGet = vi.mocked(api.GET);
type Result = Awaited<ReturnType<typeof mockGet>>;
const ok = (data: unknown) => ({ data, error: undefined, response: new Response() }) as Result;
const fail = () =>
  ({ data: undefined, error: { message: "gone" }, response: new Response(null, { status: 500 }) }) as Result;

const RUNNING = { id: "s1", status: "running" as const, targets: ["10.0.0.0/24"] } satisfies ScanResponse;

/** Serves the scan itself from `scan` and nothing else. */
const serve = (scan: () => Result) =>
  mockGet.mockImplementation(((path: string) =>
    Promise.resolve(path === "/scans/{scanId}" ? scan() : ok({ results: [] }))) as unknown as typeof api.GET);

async function renderPanel() {
  const queryClient = createTestQueryClient();
  await renderWithRouter(
    <QueryClientProvider client={queryClient}>
      <ScanPanel chosen={RUNNING} onClose={vi.fn()} onScanAgain={vi.fn()} />
    </QueryClientProvider>,
  );
  return queryClient;
}

beforeEach(() => vi.clearAllMocks());

it("follows a running scan until it completes", async () => {
  let status = "running";
  serve(() => ok({ ...RUNNING, status }));
  const queryClient = await renderPanel();
  expect(await screen.findByRole("button", { name: "Stop scan" })).toBeInTheDocument();

  status = "completed";
  // What useHomeRefresh does when the scan changes state.
  await act(() => queryClient.invalidateQueries({ queryKey: ["scans", "detail", "s1"] }));

  await waitFor(() => expect(screen.getByText("completed")).toBeInTheDocument());
  expect(screen.queryByRole("button", { name: "Stop scan" })).not.toBeInTheDocument();
});

it.each([
  ["loads", () => new Promise<Result>(() => {}) as unknown as Result],
  ["cannot be loaded", fail],
])("shows the chosen row while the scan %s", async (_case, response) => {
  serve(response);
  await renderPanel();
  expect(screen.getByRole("dialog", { name: "Scan details" })).toHaveTextContent("10.0.0.0/24");
  expect(screen.getByText("running")).toBeInTheDocument();
});
