import { beforeEach, expect, it, vi } from "vitest";
import { useRouter } from "@tanstack/react-router";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithRouter } from "../../test/utils";
import { useReportDevices, useServiceReport } from "../../api/hooks/use-services";
import { ServiceReportPage } from "./report";
import { reportSearchSchema } from "./report-search";

vi.mock("../../api/hooks/use-services", () => ({ useServiceReport: vi.fn(), useReportDevices: vi.fn() }));
const devices = vi.mocked(useReportDevices);
const report = vi.mocked(useServiceReport);
const endpoint = {
  host_id: "00000000-0000-4000-8000-000000000001", address: "192.0.2.1",
  protocol: "tcp", port: 443, title: "<img src=x>", announcement: "Sample/1",
};
const group = {
  name: "Sample", key: "sample", version: "", issuer: "Example", expires: "2030-04-01T00:00:00Z",
  host_count: 51,
};
function setupDefaultMocks() {
  devices.mockReset();
  devices.mockReturnValue({ data: {
    data: [{ host_id: endpoint.host_id, display_name: "Example device",
      endpoints: [endpoint, { ...endpoint, port: 8443 }] }],
    pagination: { total_items: 51, total_pages: 2 },
  } } as never);
  report.mockReset();
  report.mockReturnValue({ data: {
    data: [group], pagination: { total_items: 61, total_pages: 2 },
  } } as never);
}
beforeEach(setupDefaultMocks);

it("opens both ports of a device and resets the open row on sort and search", async () => {
  const { container } = await renderWithRouter(<ServiceReportPage kind="web" />, { path: "/services/web" });
  expect(devices).not.toHaveBeenCalled();
  expect(screen.getByText("61 software versions")).toBeVisible();
  expect(screen.getByText("No version stated")).toBeVisible();
  const button = screen.getByRole("button", { name: "Sample" });
  fireEvent.click(button);
  await waitFor(() => expect(button).toHaveAttribute("aria-expanded", "true"));
  expect(screen.getAllByText("<img src=x>")).toHaveLength(2);
  expect(screen.getByRole("link", { name: "Example device" })).toHaveAttribute("href", expect.stringContaining(endpoint.host_id));
  expect(container.querySelector("img")).toBeNull();
  expect(screen.getByText(/8443\/tcp/).closest("a")?.href).toContain(endpoint.host_id);
  fireEvent.click(screen.getByText("Version"));
  await waitFor(() => expect(button).toHaveAttribute("aria-expanded", "false"));
  expect(report).toHaveBeenLastCalledWith("web", expect.objectContaining({ sort_by: "version" }));
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "Sample" } });
  await waitFor(() => expect(report).toHaveBeenLastCalledWith("web", expect.objectContaining({ search: "Sample" })));
});

it("opens the certificate on the serving address and port", async () => {
  await renderWithRouter(<ServiceReportPage kind="certificates" />, { path: "/services/certificates" });
  expect(report).toHaveBeenCalledWith("certificates", expect.objectContaining({ sort_by: "expires", sort_order: "asc" }));
  expect(screen.getByText("61 certificates")).toBeVisible();
  expect(screen.getByText("2030-04-01")).toBeVisible();
  fireEvent.click(screen.getByText("Sample"));
  expect((await screen.findByText(/8443\/tcp/)).closest("a")?.href).toContain("certPort=8443");
});

it("preserves validated URL values and drops invalid sizes", () => {
  const params = { page: 2, size: 100, q: "Sample", open: "sample", sort: "name", order: "asc" };
  expect(reportSearchSchema.parse(params)).toEqual(params);
  expect(reportSearchSchema.parse({ size: 999 }).size).toBeUndefined();
});

it.each(["loading", "error", "empty"])("renders the %s state", async (state) => {
  report.mockReturnValue({ isLoading: state === "loading", isError: state === "error" } as never);
  const { container } = await renderWithRouter(<ServiceReportPage kind="ssh" />, { path: "/services/ssh" });
  if (state === "loading") expect(container.querySelector(".animate-pulse")).toBeTruthy();
  else expect(screen.getByText(state === "error" ? /Could not load/ : /No current observations/)).toBeVisible();
});

function WithBack() {
  const router = useRouter();
  return <>
    <button onClick={() => router.history.back()}>Back</button>
    <ServiceReportPage kind="ssh" />
  </>;
}

it("pages devices independently and restores the closed row on Back", async () => {
  await renderWithRouter(<WithBack />, { path: "/services/ssh" });
  const button = screen.getByRole("button", { name: "Sample" });
  fireEvent.click(button);
  expect(await screen.findByText("51 devices")).toBeVisible();
  expect(devices).toHaveBeenLastCalledWith("ssh", "sample", 1, 50);
  fireEvent.click(screen.getAllByRole("button", { name: "Next page" })[0]);
  await waitFor(() => expect(devices).toHaveBeenLastCalledWith("ssh", "sample", 2, 50));
  fireEvent.click(screen.getByText("Back"));
  await waitFor(() => expect(devices).toHaveBeenLastCalledWith("ssh", "sample", 1, 50));
  fireEvent.click(screen.getByText("Back"));
  await waitFor(() => expect(button).toHaveAttribute("aria-expanded", "false"));
});

it("explains a missing group", async () => {
  devices.mockReturnValue({ data: { data: [], pagination: { total_items: 0 } } } as never);
  await renderWithRouter(<ServiceReportPage kind="ssh" />, { path: "/services/ssh" });
  fireEvent.click(screen.getByText("Sample"));
  expect(await screen.findByText(/no longer in the report/)).toBeVisible();
});
