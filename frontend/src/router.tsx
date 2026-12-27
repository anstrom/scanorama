import {
  createHashHistory,
  createRouter,
  createRoute,
  createRootRoute,
  redirect,
} from "@tanstack/react-router";
import { z } from "./lib/zod";
import { RootLayout } from "./components/layout/root-layout";
import { MAIN_SCROLL_ID } from "./lib/scroll";
import { enumParam, positiveIntParam, textParam } from "./lib/url-state";
import { HomePage } from "./routes/home";
import { ScansPage } from "./routes/scans";
import { HostsPage } from "./routes/hosts";
import { hostsSearchSchema } from "./routes/hosts/search";
import { NetworksPage } from "./routes/networks";
import { ExclusionsPage } from "./routes/exclusions";
import { DiscoveryPage } from "./routes/discovery";
import { ProfilesPage } from "./routes/profiles";
import { AdminPage } from "./routes/admin";
import { GroupsPage } from "./routes/groups";
import { PortsPage } from "./routes/ports";
import { ProductsPage } from "./routes/products";
import { ServicesPage } from "./routes/services";
import { servicesSearchSchema } from "./routes/services/search";
import { DeviceDetailPage } from "./routes/devices";
import { ScanDiffPage } from "./routes/scan-diff";

const rootRoute = createRootRoute({
  component: RootLayout,
});

const homeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: HomePage,
});

const scansSearchSchema = z.object({
  page: z.coerce.number().int().positive().optional().catch(undefined),
  status: z.enum(["pending", "running", "completed", "failed"]).optional().catch(undefined),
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
  host_id: z.string().optional(),
});

const scanDiffRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/scans/diff",
  component: ScanDiffPage,
  validateSearch: scanDiffSearchSchema,
});

const hostsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/hosts",
  component: HostsPage,
  validateSearch: hostsSearchSchema,
});

const networksSearchSchema = z.object({
  network: z.string().uuid().optional().catch(undefined),
});

const networksRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/networks",
  component: NetworksPage,
  validateSearch: networksSearchSchema,
});

const exclusionsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/exclusions",
  component: ExclusionsPage,
});

const discoverySearchSchema = z.object({
  job: z.string().optional(),
  // Opens the job's panel on this tab.
  tab: z.enum(["overview", "changes"]).optional().catch(undefined),
});

const discoveryRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/discovery",
  component: DiscoveryPage,
  validateSearch: discoverySearchSchema,
});

const profilesSearchSchema = z.object({
  // Profile IDs come from the profile name, so they are not UUIDs.
  profile: textParam,
});

const profilesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/profiles",
  component: ProfilesPage,
  validateSearch: profilesSearchSchema,
});

const schedulesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/schedules",
  beforeLoad: () => {
    throw redirect({ to: "/networks" });
  },
  component: () => null,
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

const productsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/products",
  validateSearch: z.object({
    id: textParam,
    q: textParam,
    kind: enumParam(["product", "platform", "generic"]),
    rules: z.boolean().optional().catch(undefined),
    page: positiveIntParam,
  }),
  component: ProductsPage,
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
  validateSearch: servicesSearchSchema,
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
  homeRoute,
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
  productsRoute,
  deviceDetailRoute,
  adminRoute,
]);

const hashHistory = createHashHistory();

export const router = createRouter({
  routeTree,
  history: hashHistory,
  // Back and Forward return to where the page was scrolled. The scrolling
  // element is <main> (root-layout.tsx); a new page starts at its top.
  scrollRestoration: true,
  scrollToTopSelectors: [`[data-scroll-restoration-id="${MAIN_SCROLL_ID}"]`],
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
