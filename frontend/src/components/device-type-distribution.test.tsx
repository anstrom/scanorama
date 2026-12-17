import { screen } from "@testing-library/react";
import { describe, it, expect } from "vitest";
import { renderWithRouter } from "../test/utils";
import { DeviceTypeDistribution } from "./device-type-distribution";
import { deserializeFilter } from "../lib/filter-expr";

describe("DeviceTypeDistribution", () => {
  it("shows skeletons while loading", async () => {
    const { container } = await renderWithRouter(
      <DeviceTypeDistribution data={undefined} loading />,
    );
    expect(screen.getByTestId("device-type-loading")).toBeInTheDocument();
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(0);
  });

  it("shows an empty state when there are no hosts", async () => {
    await renderWithRouter(<DeviceTypeDistribution data={[]} loading={false} />);
    expect(screen.getByText("No hosts yet.")).toBeInTheDocument();
  });

  it("lists types with counts, linking to the filtered hosts list", async () => {
    await renderWithRouter(
      <DeviceTypeDistribution
        data={[
          { device_type: "server", count: 7 },
          { device_type: "camera", count: 2 },
        ]}
        loading={false}
      />,
    );
    const link = screen.getByRole("link", { name: "7 hosts: Server" });
    const url = new URL(link.getAttribute("href") ?? "", "http://x");
    expect(url.pathname).toBe("/hosts");
    expect(deserializeFilter(url.searchParams.get("filter") ?? undefined)).toEqual({
      op: "AND",
      conditions: [{ field: "device_type", cmp: "is", value: "server" }],
    });
    expect(screen.getByRole("link", { name: "2 hosts: Camera" })).toBeInTheDocument();
  });

  it("sums types beyond the limit into Other", async () => {
    await renderWithRouter(
      <DeviceTypeDistribution
        data={[
          { device_type: "server", count: 5 },
          { device_type: "printer", count: 3 },
          { device_type: "phone", count: 2 },
          { device_type: "nas", count: 1 },
        ]}
        loading={false}
        limit={2}
      />,
    );
    expect(screen.getByText("Other")).toBeInTheDocument();
    expect(screen.getByText("3", { selector: ".tabular-nums.text-text-muted" })).toBeInTheDocument();
    expect(screen.queryByText("NAS")).not.toBeInTheDocument();

    // Other lists every host whose type is not one of the rows above it.
    const other = screen.getByRole("link", { name: "3 hosts: other device types" });
    const url = new URL(other.getAttribute("href") ?? "", "http://x");
    expect(url.pathname).toBe("/hosts");
    expect(deserializeFilter(url.searchParams.get("filter") ?? undefined)).toEqual({
      op: "AND",
      conditions: [
        { field: "device_type", cmp: "is_not", value: "server" },
        { field: "device_type", cmp: "is_not", value: "printer" },
      ],
    });
  });
});
