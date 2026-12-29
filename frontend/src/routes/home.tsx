import { useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { Plus, ScanLine, ScanSearch } from "lucide-react";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useNetworkStats } from "../api/hooks/use-networks";
import { useAddressMap, useHostChanges, type AddressMap } from "../api/hooks/use-overview";
import { useRecentScans, useRunningScans } from "../api/hooks/use-scans";
import { AddNetworkModal } from "../components/add-network-modal";
import { Button } from "../components/button";
import { CreateDiscoveryModal } from "../components/create-discovery-modal";
import { RunScanModal } from "../components/run-scan-modal";
import { Skeleton } from "../components/skeleton";
import { useHomeRefresh } from "../hooks/use-home-refresh";
import { staleHostsFilter } from "../lib/filter-expr";
import { useCan } from "../lib/permissions";
import { formatRelativeTime } from "../lib/utils";
import { MapLegend, Skyline } from "./home/address-map";
import { Breakdowns } from "./home/breakdowns";
import { ChangesSection } from "./home/changes-section";
import { DecisionsSection } from "./home/decisions-section";
import { HomeFooter } from "./home/home-footer";
import { newHostsSearch } from "./home/host-links";
import { LoadError } from "./home/parts";
import { plural } from "./home/text";
import { networksBeingScanned } from "./home/running-scans";
import { ScanPanel } from "./home/scan-panel";
import { ScansSection, type ScanResponse } from "./home/scans-section";

type Dialog = "scan" | "network" | "discovery";

const headingLink =
  "rounded hover:underline underline-offset-4 decoration-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50";

function hostTotal(map: AddressMap): number {
  const t = map.totals ?? {};
  return (t.answered ?? 0) + (t.new ?? 0) + (t.no_answer ?? 0) + (t.gone ?? 0);
}

function lastDiscovery(map: AddressMap): string | undefined {
  return (map.networks ?? [])
    .map((n) => n.last_discovery)
    .filter((t) => t !== undefined)
    .sort((a, b) => Date.parse(b) - Date.parse(a))[0];
}

const listFormat = new Intl.ListFormat("en-US");

/** "4 new, 2 gone, and 1 back in the last 7 days. Last discovery 3h ago." */
function Summary({ map }: { map: AddressMap }) {
  const { data: changes } = useHostChanges();
  const counts = [
    { count: changes?.new_count ?? 0, label: "new" },
    { count: changes?.gone_count ?? 0, label: "gone" },
    { count: changes?.returned_count ?? 0, label: "back" },
  ]
    .filter(({ count }) => count > 0)
    .map(({ count, label }) => `${count} ${label}`);
  const last = lastDiscovery(map);
  if (!last && hostTotal(map) === 0) {
    return "No discovery has run yet. Windows light up when one finds a host.";
  }
  const sentences = [];
  if (changes) {
    sentences.push(
      counts.length > 0
        ? `${listFormat.format(counts)} in the last 7 days.`
        : "No hosts appeared or went away in the last 7 days.",
    );
  }
  sentences.push(last ? `Last discovery ${formatRelativeTime(last)}.` : "No discovery has run yet.");
  return sentences.join(" ");
}

function Hero({ title, text, actions, children }: {
  title: ReactNode;
  text: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
}) {
  return (
    // Reaches the edges of <main>, whose padding is p-4.
    <section aria-label="Address map" className="-mx-4 -mt-4 bg-map-sky px-4 md:px-7 pt-6 pb-4">
      <div className="flex flex-col lg:flex-row lg:items-start gap-4 lg:gap-6">
        <div className="min-w-0">
          <h2 className="text-2xl md:text-3xl leading-tight font-semibold [font-stretch:122%] text-text-primary">
            {title}
          </h2>
          <p className="mt-1.5 text-sm text-text-secondary max-w-prose">{text}</p>
        </div>
        {actions && <div className="flex flex-wrap gap-2 lg:ml-auto shrink-0">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

/** Two unlit buildings, to show what the map will look like. */
function EmptySkyline() {
  return (
    <div aria-hidden="true" className="mt-6 flex items-end justify-center gap-8 border-b border-map-gone">
      {["h-50 w-34", "h-26 w-34", "h-14 w-34 max-sm:hidden", "h-8 w-34 max-md:hidden"].map((size) => (
        <div key={size} className={`${size} border border-b-0 border-dashed border-map-gone`} />
      ))}
    </div>
  );
}

function HeroSkeleton() {
  return (
    <Hero title={<Skeleton className="h-8 w-72 max-w-full" />} text={<Skeleton className="h-4 w-60" />}>
      <div data-testid="map-loading" className="mt-6 flex items-end justify-center gap-8 border-b border-map-gone">
        {["h-50 w-34", "h-26 w-34", "h-14 w-34 max-sm:hidden"].map((size) => (
          <Skeleton key={size} className={`${size} rounded-none bg-map-wall`} />
        ))}
      </div>
    </Hero>
  );
}

export function HomePage() {
  useHomeRefresh();
  const navigate = useNavigate();
  const address = useAddressMap();
  const stats = useNetworkStats();
  const recent = useRecentScans();
  const running = useRunningScans();
  const summary = useStatsSummary();
  const canScan = useCan("POST", "/scans");
  const canAddNetwork = useCan("POST", "/networks");
  const canDiscover = useCan("POST", "/discovery");

  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [scanTargets, setScanTargets] = useState("");
  const [selectedScan, setSelectedScan] = useState<ScanResponse | null>(null);

  function scanAgain(targets: string[]) {
    setScanTargets(targets.join(", "));
    setDialog("scan");
  }

  const map = address.data;
  const networks = map?.networks ?? [];
  const hosts = map ? hostTotal(map) : (stats.data?.hosts?.total ?? 0);
  const networkCount = map ? networks.length : (stats.data?.networks?.active ?? 0);
  const isEmpty = map !== undefined && networks.length === 0 && hosts === 0;
  const isFirstRun = isEmpty && !recent.isLoading && !recent.data?.data?.length &&
    !summary.data?.pending_mac_conflicts;
  const staleCount = summary.data?.stale_host_count ?? 0;

  const addNetwork = (variant: "primary" | "secondary") =>
    canAddNetwork && (
      <Button variant={variant} icon={<Plus className="h-3.5 w-3.5" />} onClick={() => setDialog("network")}>
        Add a network
      </Button>
    );
  const runScan = (variant: "primary" | "secondary") =>
    canScan && (
      <Button variant={variant} icon={<ScanLine className="h-3.5 w-3.5" />} onClick={() => setDialog("scan")}>
        Run a scan
      </Button>
    );

  const headline = (
    <>
      <Link to="/hosts" className={headingLink}>{plural(hosts, "host")}</Link> on{" "}
      <Link to="/networks" className={headingLink}>{plural(networkCount, "network")}</Link>
    </>
  );

  function renderHero() {
    if (address.isLoading) return <HeroSkeleton />;
    if (!map) {
      return (
        <Hero title={stats.data ? headline : "Address map"} text="" actions={runScan("primary")}>
          <LoadError
            className="mt-4 text-sm"
            message="Could not load the address map."
            onRetry={() => void address.refetch()}
          />
        </Hero>
      );
    }
    if (isEmpty) {
      return (
        <Hero
          title="Nothing on the map yet"
          text="Add a network and each address gets a window here. It lights up when a discovery finds a host."
          actions={<>{addNetwork("primary")}{runScan("secondary")}</>}
        >
          <EmptySkyline />
        </Hero>
      );
    }
    const undiscovered = hosts === 0;
    return (
      <Hero
        title={headline}
        text={<Summary map={map} />}
        actions={
          <>
            {undiscovered && canDiscover && (
              <Button icon={<ScanSearch className="h-3.5 w-3.5" />} onClick={() => setDialog("discovery")}>
                Discover hosts
              </Button>
            )}
            {runScan(undiscovered ? "secondary" : "primary")}
            {!undiscovered && (
              <Button
                variant="secondary"
                onClick={() => void navigate({ to: "/hosts", search: newHostsSearch(map.new_since ?? "") })}
              >
                New hosts
              </Button>
            )}
            {staleCount > 0 && (
              // The cutoff comes from when the count was fetched, so the list
              // matches the number on screen.
              <Button
                variant="secondary"
                title="Not seen for 7 days and not marked gone"
                onClick={() =>
                  void navigate({
                    to: "/hosts",
                    search: { filter: staleHostsFilter(summary.dataUpdatedAt || undefined) },
                  })
                }
              >
                {plural(staleCount, "stale host")}
              </Button>
            )}
          </>
        }
      >
        <div className="mt-6">
          {networks.length > 0 ? (
            <Skyline networks={networks} scanning={networksBeingScanned(networks, running.data ?? [])} />
          ) : (
            <div className="flex flex-wrap items-center gap-3 text-sm text-text-secondary">
              <p>The map draws hosts on the networks they belong to. Add one to see them here.</p>
              {addNetwork("secondary")}
            </div>
          )}
        </div>
        <MapLegend map={map} />
      </Hero>
    );
  }

  return (
    <div className="space-y-8">
      {renderHero()}
      <div className="md:px-3 space-y-9">
        {isFirstRun ? (
          <p className="text-sm text-text-secondary">
            Changes, certificates and scan results appear below the map after the first discovery.
          </p>
        ) : (
          <>
            <Breakdowns
              summary={summary.data}
              loading={summary.isLoading}
              isError={summary.isError}
              onRetry={() => void summary.refetch()}
            />
            <div className="grid gap-x-10 gap-y-8 lg:grid-cols-2 xl:grid-cols-[1.05fr_1.15fr_1fr]">
              <ChangesSection />
              <DecisionsSection onOpenScan={setSelectedScan} onScanAgain={scanAgain} />
              <ScansSection onOpen={setSelectedScan} />
            </div>
          </>
        )}
        <HomeFooter
          avgScanSeconds={summary.data?.avg_scan_duration_s}
          globalExclusions={stats.data?.exclusions?.global}
        />
      </div>

      {selectedScan && (
        <ScanPanel
          chosen={selectedScan}
          onClose={() => setSelectedScan(null)}
          onScanAgain={scanAgain}
        />
      )}
      {dialog === "scan" && (
        <RunScanModal
          initialTarget={scanTargets}
          onClose={() => {
            setDialog(null);
            setScanTargets("");
          }}
        />
      )}
      {dialog === "network" && <AddNetworkModal onClose={() => setDialog(null)} />}
      {dialog === "discovery" && <CreateDiscoveryModal onClose={() => setDialog(null)} />}
    </div>
  );
}
