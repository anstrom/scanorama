import { render, screen } from "@testing-library/react";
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
