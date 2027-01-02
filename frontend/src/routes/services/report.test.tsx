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
  protocol: "tcp", port: 443, title: "<img src=x>", announcement: "Sample/1", version: "1", redirect: "",
};
const group = {
  name: "Sample", key: "sample", versions: [], issuer: "Example", expires: "2030-04-01T00:00:00Z",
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
    data: [{ ...group, ports: [443, 8443] }],
    counts: { all: 61, expired: 2, next_30_days: 1, hosts: 51 },
    pagination: { total_items: 61, total_pages: 2 },
  } } as never);
}
beforeEach(setupDefaultMocks);

it("opens both ports of a device and resets the open row on sort and search", async () => {
  const { container } = await renderWithRouter(<ServiceReportPage kind="web" />, { path: "/services/web" });
  expect(devices).not.toHaveBeenCalled();
  expect(screen.getByText("61 software products")).toBeVisible();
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
  expect(screen.getByText("61 certificates on 51 hosts.")).toBeVisible();
  expect(screen.getByText(new Date(group.expires).toLocaleDateString(undefined, {
    day: "numeric", month: "short", year: "numeric",
  }))).toBeVisible();
  expect(screen.getByText("ports 443, 8443")).toBeVisible();
  fireEvent.click(screen.getByText("Sample"));
  expect((await screen.findByText(/8443\/tcp/)).closest("a")?.href).toContain("certPort=8443");
});

it("sends the chosen expiry filter to the server and resets paging", async () => {
  await renderWithRouter(<ServiceReportPage kind="certificates" />, {
    path: "/services/certificates",
  });
  expect(screen.getByRole("button", { name: "All 61" })).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(screen.getByRole("button", { name: "Next page" }));
  await waitFor(() => expect(report).toHaveBeenLastCalledWith("certificates", expect.objectContaining({ page: 2 })));
  fireEvent.click(screen.getByRole("button", { name: "Next 30 days 1" }));
  await waitFor(() => expect(report).toHaveBeenLastCalledWith("certificates", expect.objectContaining({
    expiry: "next_30_days", page: 1,
  })));
});

it("marks a certificate expired at its exact expiry time", async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  try {
    vi.setSystemTime(new Date("2030-04-01T00:00:00Z"));
    await renderWithRouter(<ServiceReportPage kind="certificates" />, { path: "/services/certificates" });
    expect(screen.getByText("Expired less than a day ago")).toHaveClass("text-danger");
  } finally {
    vi.useRealTimers();
  }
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

it("summarizes three releases and shows the version once per endpoint", async () => {
  report.mockReturnValue({ data: {
    data: [{ ...group, versions: ["4", "3", "2", "1", "0"] }],
    pagination: { total_items: 1, total_pages: 1 },
  } } as never);
  devices.mockReturnValue({ data: {
    data: [{ host_id: endpoint.host_id, display_name: "Sample device", endpoints: [
      endpoint, { ...endpoint, port: 8443, announcement: "Example", version: "3" },
      { ...endpoint, port: 9443, announcement: "Example/1.20", version: "1.2" },
    ] }],
    pagination: { total_items: 1, total_pages: 1 },
  } } as never);
  await renderWithRouter(<ServiceReportPage kind="web" />, { path: "/services/web" });
  expect(screen.getByText("1 software product")).toBeVisible();
  expect(screen.getByText("4, 3, 2 +2")).toBeVisible();
  fireEvent.click(screen.getByText("Sample"));
  const announced = await screen.findByText("Sample/1");
  expect(announced.parentElement?.textContent).toBe("192.0.2.1 · 443/tcpSample/1<img src=x>");
  expect(screen.getByText("3")).toBeVisible();
  expect(screen.getByText("1.2")).toBeVisible();
});

it("shows a redirect-only device with a linked port and a plain target", async () => {
  devices.mockReturnValue({ data: {
    data: [{ host_id: endpoint.host_id, display_name: "Sample device", endpoints: [
      { ...endpoint, port: 80, redirect: "https://device.example/" },
    ] }],
    pagination: { total_items: 1, total_pages: 1 },
  } } as never);
  await renderWithRouter(<ServiceReportPage kind="web" />, { path: "/services/web" });
  fireEvent.click(screen.getByText("Sample"));
  const target = await screen.findByText("redirects to https://device.example/");
  expect(target.closest("a")).toBeNull();
  expect(target.parentElement).toHaveClass("text-text-muted");
  expect(screen.getByRole("link", { name: /80\/tcp/ }).getAttribute("href")).toContain(endpoint.host_id);
  expect(screen.queryByText("Sample/1")).toBeNull();
  expect(screen.queryByText("<img src=x>")).toBeNull();
});
