import { useState } from "react";
import { useSearch } from "@tanstack/react-router";
import { Search } from "lucide-react";
import { useProducts } from "../api/hooks/use-products";
import { Skeleton } from "../components";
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

export function ProductsPage() {
  const { id } = useSearch({ strict: false });
  return <Catalog key={id} initialSearch={id ?? ""} />;
}

function Catalog({ initialSearch }: { initialSearch: string }) {
  const { data, isLoading, isError } = useProducts();
  const [search, setSearch] = useState(initialSearch);
  const [kind, setKind] = useState("");
  const [rulesOnly, setRulesOnly] = useState(false);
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
          onChange={(e) => setKind(e.target.value)}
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
            onChange={(event) => setRulesOnly(event.target.checked)}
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
      <TableCard>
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
              rows.map((p) => (
                <tr key={p.id} className={tableStyles.row}>
                  <Td>
                    <div className="font-medium">{p.name}</div>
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
    </div>
  );
}
