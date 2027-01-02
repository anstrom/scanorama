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
import { enumParam, pageSizeParam, positiveIntParam, textParam } from "./lib/url-state";
import { HomePage } from "./routes/home";
import { ScansPage } from "./routes/scans";
import { HostsPage } from "./routes/hosts";
import { hostsSearchSchema } from "./routes/hosts/search";
import { NetworksPage } from "./routes/networks";
import { ExclusionsPage } from "./routes/exclusions";
import { DiscoveryPage } from "./routes/discovery";
import { ProfilesPage } from "./routes/profiles";
import {
  AdminAPIKeysPage,
  AdminLogsPage,
  AdminSessionsPage,
  AdminSignInPage,
  AdminStatusPage,
  AdminWebhooksPage,
} from "./routes/admin";
import { SettingsPage } from "./routes/settings";
import { GroupsPage } from "./routes/groups";
import { PortsPage } from "./routes/ports";
import { ProductsPage } from "./routes/products";
import { ServiceReportPage } from "./routes/services/report";
import { reportSearchSchema } from "./routes/services/report-search";
import { ServicesPage } from "./routes/services";
import { servicesSearchSchema } from "./routes/services/search";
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
  size: pageSizeParam,
  page: z.coerce.number().int().positive().optional().catch(undefined),
  status: z.enum(["pending", "running", "completed", "failed", "stopped"]).optional().catch(undefined),
  kind: enumParam(["smart", "device", "network"]),
  // Automatic scans are hidden without this.
  automatic: enumParam(["shown"]),
  q: textParam,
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
  component: AdminStatusPage,
});

const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  component: SettingsPage,
});

const adminSessionsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/sessions",
  component: AdminSessionsPage,
});

const adminSignInRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/sign-in",
  component: AdminSignInPage,
});

const adminAPIKeysRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/api-keys",
  component: AdminAPIKeysPage,
});

const adminWebhooksRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/webhooks",
  component: AdminWebhooksPage,
});

const adminLogsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/logs",
  component: AdminLogsPage,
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
    // ProductsPage checks the source and replaces old non-bundled URLs.
    id: textParam,
    kind: enumParam(["hardware", "os", "software"]),
    view: enumParam(["all"]),
    sort: enumParam(["name", "hosts", "kind", "vendor"]),
    order: enumParam(["asc", "desc"]),
    page: positiveIntParam,
    size: pageSizeParam,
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

function reportRoute<K extends "web" | "ssh" | "certificates">(kind: K) {
  return createRoute({
    getParentRoute: () => rootRoute,
    path: `/services/${kind}` as const,
    component: () => <ServiceReportPage kind={kind} />,
    validateSearch: reportSearchSchema,
  });
}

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
  reportRoute("web"),
  reportRoute("ssh"),
  reportRoute("certificates"),
  portsRoute,
  productsRoute,
  settingsRoute,
  adminRoute,
  adminSignInRoute,
  adminSessionsRoute,
  adminAPIKeysRoute,
  adminWebhooksRoute,
  adminLogsRoute,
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
