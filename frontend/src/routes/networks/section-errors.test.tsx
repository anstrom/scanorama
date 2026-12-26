import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  useNetworkExclusions,
  useNetworkDiscoveryJobs,
} from "../../api/hooks/use-networks";
import { useDiscoveryJobs } from "../../api/hooks/use-discovery";
import { ExclusionsSection } from "./exclusions-section";
import { DiscoverySection } from "./discovery-section";
import { NetworkDiscoveriesTab } from "./network-discoveries-tab";
import { HostCountChart } from "./host-count-chart";

const mutation = () => ({ mutate: vi.fn(), mutateAsync: vi.fn(), isPending: false });

vi.mock("../../api/hooks/use-networks", () => ({
  useNetworkExclusions: vi.fn(),
  useNetworkDiscoveryJobs: vi.fn(),
  useDeleteExclusion: () => mutation(),
  useStartNetworkDiscovery: () => mutation(),
}));

vi.mock("../../api/hooks/use-discovery", () => ({
  useDiscoveryJobs: vi.fn(),
  useStartDiscovery: () => mutation(),
  useStopDiscovery: () => mutation(),
  useRerunDiscovery: () => mutation(),
}));

vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

vi.mock("../../lib/permissions", () => ({ useCan: () => true }));

vi.mock("./open-discovery-job", () => ({
  useOpenDiscoveryJob: () => vi.fn(),
  discoveryJobLabel: () => "job",
}));

// A first load that failed: no data at all.
const failed = { data: undefined, isLoading: false, isError: true };

beforeEach(() => {
  vi.mocked(useNetworkExclusions).mockReturnValue(failed as unknown as ReturnType<typeof useNetworkExclusions>);
  vi.mocked(useNetworkDiscoveryJobs).mockReturnValue(
    failed as unknown as ReturnType<typeof useNetworkDiscoveryJobs>,
  );
  vi.mocked(useDiscoveryJobs).mockReturnValue(failed as unknown as ReturnType<typeof useDiscoveryJobs>);
});

describe("network sections with a failed load", () => {
  it("exclusions show the error instead of 'none configured'", () => {
    render(<ExclusionsSection networkId="net-1" />);
    expect(screen.getByText("Failed to load exclusions.")).toBeInTheDocument();
    expect(screen.queryByText("No exclusions configured.")).not.toBeInTheDocument();
  });

  it("the discovery job table shows the error instead of 'no jobs'", () => {
    render(<DiscoverySection />);
    expect(screen.getByText("Failed to load discovery jobs.")).toBeInTheDocument();
    expect(screen.queryByText("No discovery jobs found.")).not.toBeInTheDocument();
  });

  it("a network's discovery history shows the error instead of 'no jobs'", () => {
    render(<NetworkDiscoveriesTab network={{ id: "net-1" }} />);
    expect(screen.getByText("Failed to load discovery jobs.")).toBeInTheDocument();
    expect(screen.queryByText("No discovery jobs found for this network.")).not.toBeInTheDocument();
  });

  it("the host count chart shows the error instead of 'not enough history'", () => {
    render(<HostCountChart networkId="net-1" />);
    expect(screen.getByText("Failed to load discovery history.")).toBeInTheDocument();
    expect(screen.queryByText(/Not enough discovery history/)).not.toBeInTheDocument();
  });
});

describe("network sections with a failed later page", () => {
  const firstPage = {
    data: {
      data: [{ id: "job-1", name: "Sweep", networks: ["192.0.2.0/24"], status: "completed" }],
      pagination: { page: 1, page_size: 10, total_items: 20, total_pages: 2 },
    },
    isLoading: false,
    isError: false,
  };

  async function failPageTwoAndGoBack() {
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Failed to load discovery jobs.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(screen.queryByText("Failed to load discovery jobs.")).not.toBeInTheDocument();
  }

  it("keeps Previous usable in the discovery job table", async () => {
    vi.mocked(useDiscoveryJobs).mockImplementation(
      (params) =>
        ((params?.page ?? 1) === 1 ? firstPage : failed) as unknown as ReturnType<typeof useDiscoveryJobs>,
    );
    render(<DiscoverySection />);
    await failPageTwoAndGoBack();
  });

  it("keeps Previous usable in a network's discovery history", async () => {
    vi.mocked(useNetworkDiscoveryJobs).mockImplementation(
      (_id, params) =>
        ((params?.page ?? 1) === 1 ? firstPage : failed) as unknown as ReturnType<
          typeof useNetworkDiscoveryJobs
        >,
    );
    render(<NetworkDiscoveriesTab network={{ id: "net-1" }} />);
    await failPageTwoAndGoBack();
  });
});

describe("network sections whose list shrinks below the open page", () => {
  // Page 2 exists until `pages.total` drops to 1.
  const pages = { total: 2 };
  const result = (page: number) => ({
    data: {
      // Both views show the host count of a row, so it tells the pages apart.
      data: page <= pages.total ? [{ id: `job-${page}`, status: "completed", hosts_found: 100 + page }] : [],
      pagination: { page, page_size: 10, total_items: pages.total * 10, total_pages: pages.total },
    },
    isLoading: false,
    isFetching: false,
    isError: false,
  });

  async function openPageTwoThenShrink(view: () => React.ReactElement) {
    pages.total = 2;
    const { rerender } = render(view());
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();

    pages.total = 1;
    rerender(view());
    expect(screen.getByText("101")).toBeInTheDocument();
  }

  it("returns the discovery job table to the last page", async () => {
    vi.mocked(useDiscoveryJobs).mockImplementation(
      (params) => result(params?.page ?? 1) as unknown as ReturnType<typeof useDiscoveryJobs>,
    );
    await openPageTwoThenShrink(() => <DiscoverySection />);
  });

  it("returns a network's discovery history to the last page", async () => {
    vi.mocked(useNetworkDiscoveryJobs).mockImplementation(
      (_id, params) =>
        result(params?.page ?? 1) as unknown as ReturnType<typeof useNetworkDiscoveryJobs>,
    );
    await openPageTwoThenShrink(() => <NetworkDiscoveriesTab network={{ id: "net-1" }} />);
  });
});
