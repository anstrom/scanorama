import { describe, it, expect } from "vitest";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { patchServicesSearch, pruneServicesSearch, servicesSearchSchema } from "./search";

const NET = "30000000-0000-4000-8000-000000000001";

describe("servicesSearchSchema", () => {
  it("accepts every param", () => {
    const all = {
      q: "ssl",
      service: "http",
      product: "nginx",
      version: "1.2",
      port: "443",
      protocol: "tcp",
      network: NET,
      attention: "cleartext",
      sort: "last_seen",
      order: "asc",
      page: 3,
      open: "http|nginx|1.2",
    };
    expect(servicesSearchSchema.parse(all)).toEqual(all);
  });

  it("falls back to the default for invalid values", () => {
    expect(
      servicesSearchSchema.parse({
        protocol: "icmp",
        network: "nope",
        attention: "boring",
        sort: "password",
        order: "up",
        page: -2,
      }),
    ).toEqual({});
  });

  it("keeps a port typed as text, whatever it holds", () => {
    expect(servicesSearchSchema.parse({ port: 443 })).toEqual({ port: "443" });
    expect(servicesSearchSchema.parse({ port: "abc" })).toEqual({ port: "abc" });
  });
});

describe("pruneServicesSearch", () => {
  it("omits the default sort and page", () => {
    expect(
      pruneServicesSearch({ sort: "host_count", order: "desc", page: 1, attention: "new" }),
    ).toEqual({ attention: "new" });
  });

  it("keeps host count ascending", () => {
    expect(pruneServicesSearch({ sort: "host_count", order: "asc" })).toEqual({
      sort: "host_count",
      order: "asc",
    });
  });
});

describe("patchServicesSearch", () => {
  it("returns to page 1 and collapses the row on a filter or sort change", () => {
    const prev = { page: 3, open: "ssh|a|b" };
    expect(patchServicesSearch(prev, { attention: "new" })).toEqual({ attention: "new" });
    expect(patchServicesSearch(prev, { sort: "service", order: "asc" })).toEqual({
      sort: "service",
      order: "asc",
    });
  });

  it("collapses the row on a page change", () => {
    expect(patchServicesSearch({ open: "x" }, { page: 2 })).toEqual({ page: 2 });
  });

  it("leaves the page alone when only the open row changes", () => {
    expect(patchServicesSearch({ page: 2 }, { open: "x" })).toEqual({ page: 2, open: "x" });
  });
});

describe("services route round trip", () => {
  function makeRouter(url: string) {
    const root = createRootRoute();
    const services = createRoute({
      getParentRoute: () => root,
      path: "/services",
      validateSearch: servicesSearchSchema,
    });
    return createRouter({
      routeTree: root.addChildren([services]),
      history: createMemoryHistory({ initialEntries: [url] }),
    });
  }

  it("reads back what it wrote, keeping numeric-looking text as text", async () => {
    const router = makeRouter("/services");
    await router.load();
    await router.navigate({
      to: "/services",
      search: { version: "9", port: "22", sort: "first_seen", order: "desc", page: 2 },
    });
    const fresh = makeRouter(router.state.location.href);
    await fresh.load();
    expect(fresh.state.matches.at(-1)?.search).toEqual({
      version: "9",
      port: "22",
      sort: "first_seen",
      order: "desc",
      page: 2,
    });
  });
});
