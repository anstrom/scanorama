import { useCallback } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Search, X } from "lucide-react";
import { useProducts } from "../api/hooks/use-products";
import { PaginationBar, Skeleton } from "../components";
import { DetailDrawer } from "../components/detail-drawer";
import { useUrlText } from "../lib/url-state";
import {
  DataTable,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "../components/data-table";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

function Badges({ items }: { items: string[] }) {
  return items.length ? (
    <div className="flex flex-wrap gap-1">
      {items.map((item) => (
        <span
          key={item}
          className="rounded bg-surface-raised px-1.5 py-0.5 font-mono text-[11px] text-text-secondary"
        >
          {item}
        </span>
      ))}
    </div>
  ) : (
    "—"
  );
}

const PAGE_SIZE = 50;

export function ProductsPage() {
  const { data, isLoading, isError } = useProducts();
  const params = useSearch({ from: "/products" });
  const navigate = useNavigate({ from: "/products" });
  const update = useCallback((patch: Partial<typeof params>, replace = false) => {
    void navigate({
      search: (prev) => ({ ...prev, ...patch }),
      replace,
      resetScroll: "page" in patch && !replace,
    });
  }, [navigate]);
  const commitSearch = useCallback((q: string) => {
    update({ q: q.trim() ? q : undefined, page: undefined }, true);
  }, [update]);
  const [search, setSearch] = useUrlText(params.q ?? "", commitSearch);
  const kind = params.kind ?? "";
  const rulesOnly = params.rules ?? false;
  const selected = data?.products.find((p) => p.id === params.id);
  const close = () => update({ id: undefined });
  // Entries without a recovery hint are notices, not problems.
  const rejected = data?.diagnostics.filter((d) => d.recovery) ?? [];
  const query = search.trim().toLowerCase();
  const rows =
    data?.products.filter(
      (p) =>
        (!rulesOnly || p.signals.length > 0) &&
        (!kind || p.kind === kind) &&
        [p.name, p.id, p.manufacturer, ...p.aliases].some((value) =>
          value.toLowerCase().includes(query),
        ),
    ) ?? [];
  const totalPages = Math.max(1, Math.ceil(rows.length / PAGE_SIZE));
  const q = search.trim() ? search : undefined;
  const page = q === params.q ? Math.min(params.page ?? 1, totalPages) : 1;
  const pageRows = rows.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE);

  return (
    <div className="space-y-3">
      <p className="text-xs text-text-secondary">
        Built-in entries without matching rules are device type hints only. They
        cannot identify a product or platform.
      </p>
      {rejected.length > 0 && (
        <div
          role="alert"
          className="rounded border border-warning/30 bg-warning/10 px-3 py-2 text-xs"
        >
          <p className="font-medium text-warning">
            The product catalog needs attention
          </p>
          <ul className="mt-1 space-y-1">
            {rejected.map((d, i) => (
              <li key={i} className="wrap-break-word text-text-secondary">
                {d.message}
                <span className="block text-text-muted">{d.recovery}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className={controlStyles.bar}>
        <div className="relative flex-1">
          <Search className="absolute left-2 top-1.5 size-4 text-text-muted" />
          <input
            type="search"
            aria-label="Search products"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Name, ID, alias or manufacturer"
            className={cn(controlStyles.field, "w-full pl-8")}
          />
        </div>
        <select
          aria-label="Kind"
          className={controlStyles.field}
          value={kind}
          onChange={(e) => update({
            kind: (e.target.value || undefined) as typeof params.kind,
            page: undefined,
          })}
        >
          <option value="">All kinds</option>
          <option value="product">Product</option>
          <option value="platform">Platform</option>
          <option value="generic">Generic</option>
        </select>
        <label className="flex items-center gap-1.5 text-xs text-text-secondary">
          <input
            type="checkbox"
            checked={rulesOnly}
            onChange={(event) => update({ rules: event.target.checked || undefined, page: undefined })}
          />
          With matching rules
        </label>
        {data && (
          <div className="text-xs text-text-secondary">
            {rows.length} of {data.products.length} entries · Schema{" "}
            {data.schema_version} · Catalog{" "}
            <code title={data.catalog_version}>
              {data.catalog_version.slice(0, 12)}
            </code>
          </div>
        )}
      </div>
      <TableCard footer={totalPages > 1 && (
        <PaginationBar
          page={page}
          totalPages={totalPages}
          onPrev={() => update({ q, page: page === 2 ? undefined : page - 1 })}
          onNext={() => update({ q, page: page + 1 })}
        />
      )}>
        <DataTable aria-label="Supported products">
          <TableHead>
            <Th>Name / ID</Th>
            <Th>Kind</Th>
            <Th>Manufacturer</Th>
            <Th>Aliases</Th>
            <Th>Signals</Th>
            <Th>Capabilities</Th>
          </TableHead>
          <tbody>
            {isLoading ? (
              <tr>
                <Td colSpan={6}>
                  <Skeleton className="h-8 w-full" />
                </Td>
              </tr>
            ) : isError ? (
              <TableMessage colSpan={6} tone="danger">
                Could not load the product catalog.
              </TableMessage>
            ) : !rows.length ? (
              <TableMessage colSpan={6}>
                {data?.products.length
                  ? "No entries match these filters."
                  : "The product catalog is empty."}
              </TableMessage>
            ) : (
              pageRows.map((p) => (
                <tr
                  key={p.id}
                  className={cn(tableStyles.row, tableStyles.rowInteractive)}
                  onClick={() => update({ id: p.id })}
                >
                  <Td>
                    <button
                      type="button"
                      className="block text-left font-medium text-accent hover:underline"
                      aria-haspopup="dialog"
                    >
                      {p.name}
                    </button>
                    <code className="text-text-muted">{p.id}</code>
                  </Td>
                  <Td className="capitalize">{p.kind}</Td>
                  <Td>{p.manufacturer || "—"}</Td>
                  <Td>{p.aliases.join(", ") || "—"}</Td>
                  <Td>
                    {p.signals.length ? (
                      <Badges items={p.signals} />
                    ) : (
                      <span className="text-text-muted">No matching rules</span>
                    )}
                  </Td>
                  <Td>
                    <Badges items={p.capabilities} />
                  </Td>
                </tr>
              ))
            )}
          </tbody>
        </DataTable>
      </TableCard>
      {params.id && data && (
        <DetailDrawer label={selected?.name ?? "Product details"} onClose={close}>
          <div className="flex items-center justify-between gap-3 border-b border-border p-4">
            <h2 className="font-semibold wrap-anywhere">{selected?.name ?? "Product details"}</h2>
            <button type="button" onClick={close} aria-label="Close product details" className="p-2">
              <X className="size-4" />
            </button>
          </div>
          {selected ? (
            <dl className="space-y-4 overflow-y-auto p-4 text-sm wrap-anywhere">
              {([
                ["ID", <code>{selected.id}</code>],
                ["Kind", selected.kind],
                ["Manufacturer", selected.manufacturer || "—"],
                ["Aliases", selected.aliases.join(", ") || "—"],
                ["Signals", selected.signals.length ? <Badges items={selected.signals} /> : "No matching rules"],
                ["Capabilities", <Badges items={selected.capabilities} />],
              ] as const).map(([label, value]) => (
                <div key={label}>
                  <dt className="mb-1 text-xs text-text-muted">{label}</dt>
                  <dd>{value}</dd>
                </div>
              ))}
            </dl>
          ) : (
            <p className="p-4 text-sm">This entry is no longer in the catalog.</p>
          )}
        </DetailDrawer>
      )}
    </div>
  );
}
