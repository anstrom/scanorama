import {
  createHashHistory,
  createRouter,
  createRoute,
  createRootRoute,
} from "@tanstack/react-router";
import { z } from "zod";
import { RootLayout } from "./components/layout/root-layout";
import { DashboardPage } from "./routes/dashboard";
import { ScansPage } from "./routes/scans";
import { HostsPage } from "./routes/hosts";
import { NetworksPage } from "./routes/networks";
import { ExclusionsPage } from "./routes/exclusions";
import { DiscoveryPage } from "./routes/discovery";
import { ProfilesPage } from "./routes/profiles";
import { SchedulesPage } from "./routes/schedules";
import { AdminPage } from "./routes/admin";
import { GroupsPage } from "./routes/groups";
import { PortsPage } from "./routes/ports";
import { ServicesPage } from "./routes/services";
import { DeviceDetailPage } from "./routes/devices";
import { ScanDiffPage } from "./routes/scan-diff";

const rootRoute = createRootRoute({
  component: RootLayout,
});

const dashboardRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: DashboardPage,
});

const scansSearchSchema = z.object({
  scan: z.string().uuid().optional().catch(undefined),
});

const scansRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/scans",
  component: ScansPage,
  validateSearch: scansSearchSchema,
});

const scanDiffSearchSchema = z.object({
  a: z.string().optional(),
  b: z.string().optional(),
});

const scanDiffRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/scans/diff",
  component: ScanDiffPage,
  validateSearch: scanDiffSearchSchema,
});

const hostsSearchSchema = z.object({
  hostId: z.string().uuid().optional().catch(undefined),
  certPort: z.number().int().min(1).max(65535).optional().catch(undefined),
  filter: z.string().optional(),
});

const hostsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/hosts",
  component: HostsPage,
  validateSearch: hostsSearchSchema,
});

const networksRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/networks",
  component: NetworksPage,
});

const exclusionsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/exclusions",
  component: ExclusionsPage,
});

const discoverySearchSchema = z.object({
  job: z.string().optional(),
  // Opens the job's panel on this tab; the dashboard links to "changes".
  tab: z.enum(["overview", "changes"]).optional().catch(undefined),
});

const discoveryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/discovery",
  component: DiscoveryPage,
  validateSearch: discoverySearchSchema,
});

const profilesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/profiles",
  component: ProfilesPage,
});

const schedulesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/schedules",
  component: SchedulesPage,
});

const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin",
  component: AdminPage,
});

const groupsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/groups",
  component: GroupsPage,
});

const portsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/ports",
  component: PortsPage,
});

const servicesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/services",
  component: ServicesPage,
});

const deviceDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/devices/$id",
  component: function DeviceDetailRoute() {
    const { id } = deviceDetailRoute.useParams();
    return <DeviceDetailPage id={id} />;
  },
});

const routeTree = rootRoute.addChildren([
  dashboardRoute,
  scansRoute,
  scanDiffRoute,
  hostsRoute,
  networksRoute,
  exclusionsRoute,
  discoveryRoute,
  profilesRoute,
  schedulesRoute,
  groupsRoute,
  servicesRoute,
  portsRoute,
  deviceDetailRoute,
  adminRoute,
]);

const hashHistory = createHashHistory();

export const router = createRouter({
  routeTree,
  history: hashHistory,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
