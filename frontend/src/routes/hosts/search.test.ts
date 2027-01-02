import { describe, it, expect } from "vitest";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { serializeFilter } from "../../lib/filter-expr";
import { hostsSearchSchema, patchHostsSearch, pruneHostsSearch } from "./search";

const UUID = "10000000-0000-4000-8000-000000000001";

function parse(input: Record<string, unknown>) {
  return hostsSearchSchema.parse(input);
}

describe("hostsSearchSchema", () => {
  it("accepts every param", () => {
    const all = {
      hostId: UUID,
      run: UUID,
      scan: UUID,
      certPort: 443,
      filter: serializeFilter({ op: "AND", conditions: [{ field: "status", cmp: "is", value: "up" }] }),
      q: "router",
      status: "up",
      scanning: "active",
      conflicts: "pending",
      os: "Linux",
      product: "debian",
      type: "router",
      vendor: "acme",
      class: "manual",
      net: "10.0.20.0/24",
      sort: "ip_address",
      order: "asc",
      page: 3,
      size: 100,
    };
    expect(parse(all)).toEqual(all);
  });

  it("falls back to the default for invalid values", () => {
    expect(
      parse({
        hostId: "nope",
        run: "nope",
        scan: "nope",
        certPort: 99999,
        status: "sideways",
        scanning: "invalid",
        conflicts: "invalid",
        type: "toaster",
        product: "bad id",
        class: "weird",
        net: "10.0.0.0/24; drop",
        sort: "password",
        order: "up",
        page: 0,
        size: 7,
      }),
    ).toEqual({});
  });

  it("reads links that sort by the former Hostname column as the Name column", () => {
    expect(parse({ sort: "hostname", order: "asc" })).toEqual({ sort: "display_name", order: "asc" });
    expect(parse({ sort: "display_name" })).toEqual({ sort: "display_name" });
  });

  it("keeps numeric-looking text as text", () => {
    expect(parse({ q: 10, vendor: 1234 })).toEqual({ q: "10", vendor: "1234" });
  });

  it("accepts an address and an IPv6 network", () => {
    expect(parse({ net: "10.0.0.7" })).toEqual({ net: "10.0.0.7" });
    expect(parse({ net: "fd00:12::/64" })).toEqual({ net: "fd00:12::/64" });
  });

  it("drops blank text", () => {
    expect(parse({ q: "  ", os: "" })).toEqual({});
  });
});

describe("pruneHostsSearch", () => {
  it("omits defaults", () => {
    expect(
      pruneHostsSearch({ page: 1, size: 25, sort: "last_seen", order: "desc", q: "", status: "up" }),
    ).toEqual({ status: "up" });
  });

  it("keeps a non-default sort together with its order", () => {
    expect(pruneHostsSearch({ sort: "last_seen", order: "asc" })).toEqual({
      sort: "last_seen",
      order: "asc",
    });
  });
});

describe("patchHostsSearch", () => {
  it("returns to page 1 when a filter, the sort or the page size changes", () => {
    expect(patchHostsSearch({ page: 4 }, { status: "up" })).toEqual({ status: "up" });
    expect(patchHostsSearch({ page: 4 }, { sort: "vendor", order: "asc" })).toEqual({
      sort: "vendor",
      order: "asc",
    });
    expect(patchHostsSearch({ page: 4 }, { size: 50 })).toEqual({ size: 50 });
    expect(patchHostsSearch({ page: 4, net: "10.0.0.0/24" }, { net: undefined })).toEqual({});
  });

  it("keeps the open host and the page it is given", () => {
    expect(patchHostsSearch({ hostId: UUID }, { page: 2 })).toEqual({ hostId: UUID, page: 2 });
  });
});

describe("hosts route round trip", () => {
  function makeRouter(url: string) {
    const root = createRootRoute();
    const hosts = createRoute({
      getParentRoute: () => root,
      path: "/hosts",
      validateSearch: hostsSearchSchema,
    });
    return createRouter({
      routeTree: root.addChildren([hosts]),
      history: createMemoryHistory({ initialEntries: [url] }),
    });
  }

  // The validated params of the current route (location.search is raw).
  function validated(router: ReturnType<typeof makeRouter>) {
    return router.state.matches.at(-1)?.search;
  }

  it("writes a short URL and reads the same view back", async () => {
    const router = makeRouter("/hosts");
    await router.load();
    await router.navigate({
      to: "/hosts",
      search: {
        q: "10",
        status: "up",
        sort: "ip_address",
        order: "asc",
        page: 2,
        hostId: UUID,
      },
    });
    const url = router.state.location.href;
    // Text that looks like a number is quoted, so it reads back as text.
    expect(url).toBe(
      `/hosts?q=${encodeURIComponent('"10"')}&status=up&sort=ip_address&order=asc&page=2&hostId=${UUID}`,
    );

    const fresh = makeRouter(url);
    await fresh.load();
    expect(validated(fresh)).toEqual({
      q: "10",
      status: "up",
      sort: "ip_address",
      order: "asc",
      page: 2,
      hostId: UUID,
    });
  });

  it("reads a link with invalid values as the default view", async () => {
    const router = makeRouter("/hosts?status=bogus&page=-1&size=3&hostId=x");
    await router.load();
    expect(validated(router)).toEqual({});
  });
});

describe("hostile filter param", () => {
  it.each([
    ["undecodable text", "NQ"],
    ["a number", 5],
    ["null conditions", serializeFilter({ op: "AND", conditions: null } as never)],
  ])("falls back to no filter for %s", (_name, filter) => {
    expect(parse({ filter, status: "up" })).toEqual({ status: "up" });
  });

  it("keeps a well-formed filter", () => {
    const filter = serializeFilter({
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    });
    expect(parse({ filter })).toEqual({ filter });
  });
});
