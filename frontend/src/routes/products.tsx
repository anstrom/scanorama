import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Search, X } from "lucide-react";
import { isNotFound } from "../api/errors";
import { useCatalog, useCatalogProduct, type CatalogProduct } from "../api/hooks/use-catalog";
import { LocalRules } from "./products/local-rules";
import { showPagination } from "../lib/pagination";
import { Button, PaginationBar, Skeleton } from "../components";
import { DetailDrawer } from "../components/detail-drawer";
import { DataTable, SortTh, TableCard, TableHead, TableMessage, Td, Th } from "../components/data-table";
import { authGeneration, useAuth } from "../lib/auth";
import { searchProducts } from "../lib/product-search";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

const DEFAULT_PRODUCT_PAGE_SIZE = 50;
const kinds = { hardware: "Hardware", os: "OS", software: "Software" };
const columns = { name: "Product / ID", kind: "Kind", vendor: "Vendor", source: "Source" };
type SortKey = keyof typeof columns;
const collator = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

function DateLookup({ product }: { product: CatalogProduct }) {
  const { mapped, provider_product, milestone, cycle } = product.lifecycle;
  return mapped ? (
    <>
      Mapped for date lookup
      <div className="text-text-muted">
        {[provider_product, milestone, cycle].filter(Boolean).join(" · ")}
      </div>
    </>
  ) : "No mapping";
}

function ProductDetails({ id, close, products, selectLocal }: {
  id: string;
  close: () => void;
  products: CatalogProduct[];
  selectLocal: (id?: string) => void;
}) {
  const { data, isLoading, error } = useCatalogProduct(id);
  const title = data?.product.name ?? "Product details";
  const product = data?.product;
  const parent = products.find((p) => p.id === product?.parent);
  return (
    <DetailDrawer label={title} onClose={close} returnFocusTo="#catalog">
      <div className="flex items-center justify-between gap-3 border-b border-border p-4">
        <h2 className="font-semibold wrap-anywhere">{title}</h2>
        <button type="button" onClick={close} aria-label="Close product details" className="p-2">
          <X className="size-4" />
        </button>
      </div>
      <div className="space-y-4 overflow-y-auto p-4 text-sm wrap-anywhere">
        {isLoading ? <Skeleton className="h-8 w-full" /> : error ? (
          <p role="alert">{isNotFound(error)
            ? "This entry is no longer in the catalog."
            : "Could not load product details."}</p>
        ) : product && data && (
          <>
            <dl className="space-y-3">
              {([
                ["ID", <code>{product.id}</code>],
                ["Kind", kinds[product.kind]],
                ["Vendor", product.vendor],
                ["Source", <span className="capitalize">{product.source}</span>],
                ["Parent", parent?.source === "bundled" ? (
                  <Link className="text-accent hover:underline" from="/products" to="/products"
                    onClick={() => selectLocal()} search={(prev) => ({ ...prev, id: parent.id })}>
                    {parent.id}
                  </Link>
                ) : parent ? (
                  <button type="button" className="text-accent hover:underline" onClick={() => selectLocal(parent.id)}>
                    {parent.id}
                  </button>
                ) : product.parent],
                ["Models", product.models.join(", ")],
                ["Aliases", product.aliases.join(", ")],
                ["Support dates", <DateLookup product={product} />],
              ] as const).map(([label, value]) => (
                <div key={label}>
                  <dt className="text-xs text-text-muted">{label}</dt>
                  <dd>{value || "—"}</dd>
                </div>
              ))}
            </dl>
            <p className="text-xs text-text-secondary">
              A mapping lets Scanorama look up dates. Support depends on the installed release and its schedule.
            </p>
            <h3 className="font-medium">Public recognition rules</h3>
            {!data.rules.length && !data.structured_rules.length && <p>None</p>}
            {data.rules.map((rule, i) => (
              <p key={i}>{rule.signal} · {rule.operator} <code>{rule.pattern}</code></p>
            ))}
            {data.structured_rules.map((rule, i) => (
              <div key={i} className="border-t border-border pt-2 text-xs">
                <p>{[rule.scope, rule.signal, rule.component, rule.field, rule.exact].filter(Boolean).join(" · ")}</p>
                <p className="text-text-muted">{[
                  rule.version_from && `Version from ${rule.version_from}`,
                  rule.edition_from && `Edition from ${rule.edition_from}`,
                  rule.build_from && `Build from ${rule.build_from}`,
                ].filter(Boolean).join(" · ")}</p>
              </div>
            ))}
          </>
        )}
      </div>
    </DetailDrawer>
  );
}

export function ProductsPage() {
  const { authRequired } = useAuth();
  if (authRequired) return null;
  return <CatalogView key={authGeneration()} />;
}

function CatalogView() {
  const { signedIn, sessionKnown } = useAuth();
  const [localId, setLocalId] = useState<string>();
  const [rulesOpen, setRulesOpen] = useState(false);
  const { data, isLoading, isError } = useCatalog();
  const params = useSearch({ from: "/products" });
  const navigate = useNavigate({ from: "/products" });
  const linked = data?.products.find((p) => p.id === params.id);
  // Old links may contain local IDs. Replace that history entry as soon as
  // we can tell the ID is reserved or the catalog cannot verify its source.
  const removeId = params.id && (params.id.startsWith("local-") ||
    (!isLoading && linked?.source !== "bundled"));
  useEffect(() => {
    if (removeId) {
      void navigate({ search: (prev) => ({ ...prev, id: undefined }), replace: true, resetScroll: false });
    }
  }, [navigate, removeId]);
  const selected = removeId ? undefined : params.id ?? localId;

  const update = (patch: Partial<typeof params>, replace = false) => {
    void navigate({
      search: (prev) => ({ ...prev, ...patch }),
      replace,
      resetScroll: "page" in patch && !replace,
    });
  };
  function selectLocal(id?: string) {
    setLocalId(id);
    if (id && params.id) update({ id: undefined });
  }

  function closeDetails() {
    setLocalId(undefined);
    if (params.id) update({ id: undefined });
  }

  // Search text may contain local names. Keep it out of browser history.
  const [search, setSearch] = useState("");
  const { kind, sort: sortBy = "name", order: sortOrder = "asc" } = params;
  const sorted = useMemo(() => {
    const products = data?.products.filter((p) => !kind || p.kind === kind) ?? [];
    return products.sort((a, b) => {
      const comparison = collator.compare(a[sortBy], b[sortBy]) || collator.compare(a.name, b.name);
      return sortOrder === "asc" ? comparison : -comparison;
    });
  }, [data, kind, sortBy, sortOrder]);
  const rows = searchProducts(sorted, search);
  const pageSize = params.size ?? DEFAULT_PRODUCT_PAGE_SIZE;
  const totalPages = Math.max(1, Math.ceil(rows.length / pageSize));
  const page = Math.min(params.page ?? 1, totalPages);
  const pageRows = rows.slice((page - 1) * pageSize, page * pageSize);

  return (
    <div className="space-y-3">
      {sessionKnown && !signedIn && (
        <p className="rounded border border-border bg-surface p-3 text-xs text-text-secondary">
          Authentication is off. Only bundled products are available. Local rules and contributions require sign-in.
        </p>
      )}
      <div className={controlStyles.bar}>
        <div className="relative flex-1">
          <Search className="absolute left-2 top-1.5 size-4 text-text-muted" />
          <input
            type="search"
            autoComplete="off"
            aria-label="Search products"
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              if (params.page) update({ page: undefined }, true);
            }}
            placeholder="Name, ID, alias, vendor or model"
            className={cn(controlStyles.field, "w-full pl-8")}
          />
        </div>
        <select aria-label="Kind" className={controlStyles.field} value={kind ?? ""}
          onChange={(e) => update({
            kind: (e.target.value || undefined) as typeof kind, page: undefined,
          })}>
          <option value="">All kinds</option>
          {Object.entries(kinds).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
        {data && <span className="text-xs text-text-secondary">{rows.length} of {data.products.length} products</span>}
        {signedIn && (
          <Button variant="secondary" aria-expanded={rulesOpen} onClick={() => setRulesOpen(!rulesOpen)}>
            Local rules
          </Button>
        )}
      </div>
      {signedIn && rulesOpen && <LocalRules />}
      <p className="text-xs text-text-secondary">
        A mapping lets Scanorama look up support dates. It does not mean a product is still supported.
      </p>
      <TableCard footer={showPagination(totalPages, rows.length) && (
        <PaginationBar page={page} totalPages={totalPages} pageSize={pageSize}
          onPageSizeChange={(size) => update({
            page: undefined, size: size === DEFAULT_PRODUCT_PAGE_SIZE ? undefined : size,
          })}
          onPrev={() => update({ page: page === 2 ? undefined : page - 1 })}
          onNext={() => update({ page: page + 1 })} />
      )}>
        <DataTable id="catalog" tabIndex={-1} aria-label="Product catalog">
          <TableHead>
            {(Object.keys(columns) as SortKey[]).map((column) => (
              <SortTh key={column} column={column} label={columns[column]}
                sortBy={sortBy} sortOrder={sortOrder}
                onSort={() => update({
                  sort: column, order: column === sortBy && sortOrder === "asc" ? "desc" : "asc",
                  page: undefined,
                })} />
            ))}
            <Th>Models</Th>
            <Th>Aliases</Th>
            <Th>Support dates</Th>
          </TableHead>
          <tbody>
            {isLoading ? (
              <tr><Td colSpan={7}><Skeleton className="h-8 w-full" /></Td></tr>
            ) : isError ? (
              <TableMessage colSpan={7} tone="danger">Could not load the product catalog.</TableMessage>
            ) : !rows.length ? (
              <TableMessage colSpan={7}>
                {data?.products.length ? "No entries match these filters." : "The product catalog is empty."}
              </TableMessage>
            ) : pageRows.map((p) => (
              <tr key={p.id} className={cn(tableStyles.row, tableStyles.rowInteractive)}
                onClick={(e) => {
                  e.currentTarget.querySelector("button")?.focus();
                  if (p.source === "bundled") update({ id: p.id });
                  else selectLocal(p.id);
                }}>
                <Td>
                  <button type="button" className="block text-left font-medium text-accent hover:underline"
                    aria-haspopup="dialog">{p.name}</button>
                  <code className="text-text-muted">{p.id}</code>
                </Td>
                <Td>{kinds[p.kind]}</Td>
                <Td>{p.vendor}</Td>
                <Td className="capitalize">{p.source}</Td>
                <Td><div className="max-w-48 truncate">{p.models.join(", ") || "—"}</div></Td>
                <Td><div className="max-w-48 truncate">{p.aliases.join(", ") || "—"}</div></Td>
                <Td>{p.lifecycle.mapped ? "Mapped for lookup" : "No mapping"}</Td>
              </tr>
            ))}
          </tbody>
        </DataTable>
      </TableCard>
      {selected && <ProductDetails id={selected} products={data?.products ?? []} selectLocal={selectLocal}
        close={closeDetails} />}
    </div>
  );
}
