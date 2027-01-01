import type { CatalogProduct } from "../api/hooks/use-catalog";
import { normalize, searchProducts } from "./product-search";

export const productKinds = { hardware: "Hardware", os: "OS", software: "Software" };
export const productCollator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

export type ProductCounts = Record<string, number>;

/**
 * Totals of everything in a group. A model is an exact hardware model: an entry
 * with its own model, or a name that a product lists and no entry has. Families,
 * systems and software are products, not models. Hosts are counted once for each
 * product, so the totals add up at every level.
 */
interface Totals { products: number; models: number; hosts: number }

export interface ProductNode extends Totals {
  product: CatalogProduct;
  children: ProductNode[];
  /** Models that the product lists and that have no entry of their own. */
  names: string[];
  /** Set when a search found something inside, not just the maker. */
  found?: boolean;
}

export interface Maker extends Totals {
  key: string;
  name: string;
  nodes: ProductNode[];
  local: boolean;
  /** The maker has one product in the whole list, so it needs no level of its own. */
  single: boolean;
}

export interface CatalogOrder { by: "maker" | "hosts"; direction: "asc" | "desc" }

const makerKey = (product: CatalogProduct) => product.vendor.trim().toLowerCase();

function totals(nodes: ProductNode[]): Totals {
  return nodes.reduce((sum, node) => ({
    products: sum.products + node.products, models: sum.models + node.models, hosts: sum.hosts + node.hosts,
  }), { products: 0, models: 0, hosts: 0 });
}

function makeNode(product: CatalogProduct, children: ProductNode[], names: string[], counts: ProductCounts): ProductNode {
  const inside = totals(children);
  return {
    product, children, names,
    products: inside.products + 1,
    models: inside.models + names.length + (product.model ? 1 : 0),
    hosts: inside.hosts + (counts[product.id] ?? 0),
  };
}

function groupBy<K>(products: CatalogProduct[], key: (product: CatalogProduct) => K) {
  const groups = new Map<K, CatalogProduct[]>();
  for (const product of products) {
    const group = groups.get(key(product));
    if (group) group.push(product);
    else groups.set(key(product), [product]);
  }
  return groups;
}

/** The entry to show a product under. Parents of another maker and loops give none. */
function parentOf(product: CatalogProduct, byId: Map<string, CatalogProduct>) {
  const seen = new Set([product.id]);
  let parent = byId.get(product.parent ?? "");
  const direct = parent;
  for (; parent; parent = byId.get(parent.parent ?? "")) {
    if (seen.has(parent.id)) return;
    seen.add(parent.id);
  }
  return direct && makerKey(direct) === makerKey(product) ? direct.id : undefined;
}

function makeMaker(key: string, name: string, nodes: ProductNode[], single: boolean): Maker {
  const local = (node: ProductNode): boolean => node.product.source !== "bundled" && node.children.every(local);
  return { key, name, nodes, single, local: nodes.every(local), ...totals(nodes) };
}

export function groupByMaker(products: CatalogProduct[], counts: ProductCounts, order: CatalogOrder): Maker[] {
  const byId = new Map(products.map((p) => [p.id, p]));
  const children = groupBy(products, (p) => parentOf(p, byId));
  const sign = order.direction === "asc" ? 1 : -1;
  const compare = (aHosts: number, bHosts: number, a: string, b: string) => {
    const names = productCollator.compare(a, b);
    return order.by === "hosts" ? sign * (aHosts - bHosts) || names : sign * names;
  };
  const build = (product: CatalogProduct): ProductNode => {
    const inside = nodes(children.get(product.id) ?? []);
    const own = new Set([product.model, ...inside.map((n) => n.product.model)]);
    return makeNode(product, inside, product.models.filter((name) => !own.has(name)), counts);
  };
  const nodes = (items: CatalogProduct[]) => items.map(build)
    .sort((a, b) => compare(a.hosts, b.hosts, a.product.name, b.product.name));

  const roots = groupBy(children.get(undefined) ?? [], makerKey);
  return Array.from(roots, ([key, items]) => {
    const name = (items.find((p) => p.source === "bundled") ?? items[0]).vendor.trim();
    const top = nodes(items);
    return makeMaker(key, name, top, top.length === 1 && top[0].products === 1 && !top[0].names.length);
  }).sort((a, b) => compare(a.hosts, b.hosts, a.name, b.name));
}

const flatten = (nodes: ProductNode[]): ProductNode[] => nodes.flatMap((n) => [n, ...flatten(n.children)]);

/** Keeps the matches, what they belong to and what is inside them, best match first. */
export function searchCatalog(makers: Maker[], query: string, counts: ProductCounts): Maker[] {
  if (!query.trim()) return makers;
  // A family lists the models of its entries too. Only the entries should match.
  const entries = makers.flatMap((m) => flatten(m.nodes)).map(({ product, names }) => ({ ...product, models: names }));
  const rank = new Map(searchProducts(entries, query).map((p, i) => [p.id, i]));
  const best = (nodes: ProductNode[]): number =>
    Math.min(...nodes.map((n) => Math.min(rank.get(n.product.id) ?? Infinity, best(n.children))));
  const byRank = (nodes: ProductNode[]) => nodes
    .map((node) => ({ node, rank: best([node]) }))
    .sort((a, b) => (a.rank === b.rank ? 0 : a.rank - b.rank))
    .map(({ node }) => node);

  const inside = (node: ProductNode) => best(node.children) < Infinity;
  const keep = (node: ProductNode, makerFound: boolean): ProductNode => ({
    ...node, children: byRank(node.children).map((n) => keep(n, makerFound)), found: inside(node) && !makerFound,
  });
  const prune = (nodes: ProductNode[], makerFound: boolean): ProductNode[] => byRank(nodes).flatMap((node) => {
    if (rank.has(node.product.id)) return keep(node, makerFound);
    if (!inside(node)) return [];
    return { ...makeNode(node.product, prune(node.children, makerFound), [], counts), found: true };
  });

  const term = normalize(query);
  return makers
    .map((maker) => ({ maker, rank: best(maker.nodes) }))
    .filter((m) => m.rank < Infinity)
    .sort((a, b) => a.rank - b.rank)
    .map(({ maker }) => makeMaker(
      maker.key, maker.name, prune(maker.nodes, normalize(maker.name).includes(term)), maker.single));
}

/** The first items, and any later ones with hosts so that a short list never hides them. */
export function shorten<T extends { hosts: number }>(items: T[], limit: number): T[] {
  // One more row takes no more room than the button that would hide it.
  if (items.length <= limit + 1) return items;
  return items.filter((item, i) => i < limit || item.hosts > 0);
}
