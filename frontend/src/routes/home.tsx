import { useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { Plus, RefreshCw, ScanLine } from "lucide-react";
import { useHostCoverage } from "../api/hooks/use-host-coverage";
import { useNetworkStats } from "../api/hooks/use-networks";
import { useAddressMap, useHostChanges, type AddressMap } from "../api/hooks/use-overview";
import { useRefresh } from "../api/hooks/use-refresh";
import { useRunningScans } from "../api/hooks/use-scans";
import { AddNetworkModal } from "../components/add-network-modal";
import { Button } from "../components/button";
import { RunScanModal } from "../components/run-scan-modal";
import { Skeleton } from "../components/skeleton";
import { useHomeRefresh } from "../hooks/use-home-refresh";
import { useCan } from "../lib/permissions";
import { formatRelativeTime } from "../lib/utils";
import { MapLegend, Skyline } from "./home/address-map";
import { ChangesSection } from "./home/changes-section";
import { LoadError } from "./home/parts";
import { RefreshLine } from "./home/refresh-line";
import { plural } from "./home/text";
import { networksBeingScanned } from "./home/running-scans";
import { DeviceTypes } from "./home/device-types";
import { Unidentified } from "./home/unidentified";

type Dialog = "scan" | "network";

const headingLink =
  "rounded hover:underline underline-offset-4 decoration-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50";

function hostTotal(map: AddressMap): number {
  if (map.device_count != null) return map.device_count;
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

function OnlineIdentification() {
  const { data, isLoading, isError } = useHostCoverage({ status: "up" });
  if (isLoading) return <span aria-hidden="true" className="block h-5" />;
  const total = data?.total;
  const unknown = data?.missing?.device_type;
  if (isError || !total || unknown == null || unknown < 0 || unknown > total) return null;

  const prefix = unknown > 0
    ? `${(total - unknown).toLocaleString("en-US")} of `
    : total === 1 ? "" : "All ";
  return (
    <Link
      to="/hosts"
      search={unknown > 0 ? { status: "up", type: "unknown" } : { status: "up" }}
      className="block w-fit rounded leading-5 tabular-nums hover:underline underline-offset-3 focus-visible:outline-2 focus-visible:outline-accent"
    >
      {prefix}{plural(total, "online host")} identified
    </Link>
  );
}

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

function Hero({ title, text, actions, status, children }: {
  title: ReactNode;
  text: ReactNode;
  actions?: ReactNode;
  status?: ReactNode;
  children?: ReactNode;
}) {
  return (
    // Reaches the edges of <main>, whose padding is p-4.
    <section aria-label="Address map" className="-mx-4 -mt-4 bg-map-sky border-b border-border px-3.5 md:px-7 pt-4 md:pt-5 pb-4">
      <div className="mx-auto max-w-[1140px]">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 className="text-xl md:text-2xl leading-tight font-semibold tracking-[-0.015em] text-text-primary">
              {title}
            </h2>
            <p className="mt-1 text-[13px] text-text-secondary max-w-prose">{text}</p>
            {status}
          </div>
          {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
        </div>
        {children}
      </div>
    </section>
  );
}

/** Two unlit buildings, to show what the map will look like. */
function EmptySkyline() {
  return (
    <div aria-hidden="true" className="mt-4.5 flex items-end justify-center gap-8 border-b border-map-gone">
      {["h-26 w-66", "h-26 w-34", "h-14 w-34 max-sm:hidden", "h-8 w-34 max-md:hidden"].map((size) => (
        <div key={size} className={`${size} border border-b-0 border-dashed border-map-gone`} />
      ))}
    </div>
  );
}

function HeroSkeleton() {
  return (
    <Hero title={<Skeleton className="h-8 w-72 max-w-full" />} text={<Skeleton className="h-4 w-60" />}>
      <div data-testid="map-loading" className="mt-4.5 flex items-end justify-center gap-8 border-b border-map-gone">
        {["h-26 w-66", "h-26 w-34", "h-14 w-34 max-sm:hidden"].map((size) => (
          <Skeleton key={size} className={`${size} rounded-none bg-map-wall`} />
        ))}
      </div>
    </Hero>
  );
}

export function HomePage() {
  const address = useAddressMap();
  const stats = useNetworkStats();
  const running = useRunningScans();
  const canScan = useCan("POST", "/scans");
  const canAddNetwork = useCan("POST", "/networks");

  const [dialog, setDialog] = useState<Dialog | null>(null);
  const map = address.data;
  const networks = map?.networks ?? [];
  const hosts = map ? hostTotal(map) : (stats.data?.hosts?.total ?? 0);
  const networkCount = map ? networks.length : (stats.data?.networks?.active ?? 0);
  const isEmpty = map !== undefined && networks.length === 0 && hosts === 0;
  const refresh = useRefresh(canScan && !isEmpty);
  useHomeRefresh(refresh.running, refresh.status?.finished_at);
  const status = canScan && <RefreshLine refresh={refresh} />;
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
        <Hero title={stats.data ? headline : "Address map"} text="" status={status} actions={runScan("primary")}>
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
    return (
      <Hero
        title={headline}
        text={<><OnlineIdentification /><Summary map={map} /></>}
        status={status}
        actions={
          <>
            {canScan && networks.length > 0 && (
              <Button
                icon={<RefreshCw className="size-3.5" />}
                disabled={refresh.disabled}
                onClick={() => refresh.start()}
              >
                Refresh all
              </Button>
            )}
            {addNetwork("secondary")}
            {runScan("secondary")}
          </>
        }
      >
        <div className="mt-4.5">
          {networks.length > 0 ? (
            <Skyline
              networks={networks}
              scanning={networksBeingScanned(networks, running.data ?? [])}
              onRefresh={canScan ? refresh.start : undefined}
              disabled={refresh.disabled}
            />
          ) : (
            <div className="flex flex-wrap items-center gap-3 text-sm text-text-secondary">
              <p>The map draws hosts on the networks they belong to. Add one to see them here.</p>
            </div>
          )}
        </div>
        <MapLegend map={map} />
      </Hero>
    );
  }

  return (
    <div className="space-y-5 md:space-y-6">
      {renderHero()}
      <div className="px-0 md:px-3 pb-6">
        {isEmpty ? (
          <p className="mx-auto max-w-[1140px] text-sm text-text-secondary">
            Changes and device types appear below the map after the first discovery.
          </p>
        ) : (
          <div className="mx-auto grid max-w-[1140px] items-start gap-6 lg:gap-7 lg:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
            <div className="min-w-0 space-y-6">
              <ChangesSection />
              <Unidentified />
            </div>
            <DeviceTypes />
          </div>
        )}
      </div>
      {dialog === "scan" && <RunScanModal onClose={() => setDialog(null)} />}
      {dialog === "network" && <AddNetworkModal onClose={() => setDialog(null)} />}
    </div>
  );
}
