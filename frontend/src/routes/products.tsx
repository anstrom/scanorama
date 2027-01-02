import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { Search, X } from "lucide-react";
import { isNotFound } from "../api/errors";
import { useLocalRules } from "../api/hooks/use-local-rules";
import { useCatalog, useCatalogProduct, useProductCounts, type CatalogProduct } from "../api/hooks/use-catalog";
import { CatalogTable } from "./products/catalog-table";
import { AddedByYou, HostCount } from "./products/product-parts";
import { Recognition, ShortList } from "./products/recognition";
import { LocalRules } from "./products/local-rules";
import { addMakerLabel, isMakerProduct } from "./products/maker-draft";
import { RuleDialog, type Change } from "./products/rule-dialog";
import { ruleSaveNotice } from "./products/rule-errors";
import { Diagnostics } from "./products/rule-results";
import { showPagination } from "../lib/pagination";
import { Button, PaginationBar, Skeleton, useToast } from "../components";
import { DetailDrawer } from "../components/detail-drawer";
import { DataTable, SortTh, TableCard, TableHead, TableMessage, Td, Th } from "../components/data-table";
import { authGeneration, useAuth } from "../lib/auth";
import {
  groupByMaker, productCollator as collator, productKinds as kinds, searchCatalog, type CatalogOrder, type Maker,
} from "../lib/product-catalog";
import { useCan } from "../lib/permissions";
import { searchProducts } from "../lib/product-search";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

const DEFAULT_PRODUCT_PAGE_SIZE = 50;
const columns = { name: "Product", hosts: "Hosts", kind: "Kind", vendor: "Vendor" };
type SortKey = keyof typeof columns;

function catalogSummary(makers: Maker[]) {
  const total = (key: "products" | "models") => makers.reduce((sum, maker) => sum + maker[key], 0);
  const amount = (n: number, unit: string) => `${n} ${unit}${n === 1 ? "" : "s"}`;
  const models = total("models");
  return [amount(makers.length, "maker"), amount(total("products"), "product"), ...models ? [amount(models, "model")] : []]
    .join(", ");
}

function LocalLabel() {
  return <span className="ml-2 rounded bg-surface-raised px-1.5 py-0.5 text-xs text-text-secondary">Local</span>;
}

function ProductDetails({ id, close, products, selectLocal, count, actions }: {
  actions?: ReactNode;
  count?: number;
  id: string;
  close: () => void;
  products: CatalogProduct[];
  selectLocal: (id?: string) => void;
}) {
  const { data, isLoading, isFetching, error, refetch } = useCatalogProduct(id);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus(); }, [id]);
  const title = data?.product.name ?? "Product details";
  const product = data?.product;
  const parent = products.find((p) => p.id === product?.parent);
  return (
    <DetailDrawer label={title} onClose={close} returnFocusTo="#catalog">
      <div className="flex items-center justify-between gap-3 border-b border-border p-4">
        <h2 ref={heading} tabIndex={-1} className="font-semibold wrap-anywhere">
          {title}{product && product.source !== "bundled" && <> <AddedByYou /></>}
        </h2>
        <button type="button" onClick={close} aria-label="Close product details" className="p-2">
          <X className="size-4" />
        </button>
      </div>
      <div className="space-y-4 overflow-y-auto p-4 text-sm wrap-anywhere">
        {isLoading ? <Skeleton className="h-8 w-full" /> : error ? (
          <div className="space-y-2">
            <p role="alert" className="text-danger">{isNotFound(error)
              ? "This entry is no longer in the catalog. Close these details and choose another product."
              : "Could not load product details. Try again."}</p>
            {!isNotFound(error) && (
              <Button variant="secondary" loading={isFetching} onClick={() => {
                heading.current?.focus();
                void refetch();
              }}>Retry product details</Button>
            )}
          </div>
        ) : product && data && (
          <>
            <Diagnostics items={data.diagnostics ?? []} />
            <p><HostCount product={product} count={count} detail />
              {/* The catalog row of a family adds the hosts of its models. */}
              {count !== undefined && (products.some((p) => p.parent === product.id)
                ? " on your network without an exact model" : " on your network")}</p>
            <Recognition paths={data.recognition} local={product.source !== "bundled"}
              nameOf={(productId) => products.find((p) => p.id === productId)?.name} />
            {actions}
            <dl className="space-y-3 border-t border-border pt-3">
              {([
                ["ID", <code>{product.id}</code>],
                ["Kind", kinds[product.kind]],
                ["Vendor", product.vendor],
                ["Parent", parent?.source === "bundled" ? (
                  <Link className="text-accent hover:underline" from="/products" to="/products"
                    onClick={() => selectLocal()} search={(prev) => ({ ...prev, id: parent.id })}>
                    {parent.name}
                  </Link>
                ) : parent ? (
                  <button type="button" className="text-accent hover:underline" onClick={() => selectLocal(parent.id)}>
                    {parent.name}
                  </button>
                ) : product.parent],
                ["Models", product.models.length ? <ShortList values={product.models} /> : null],
                ["Aliases", product.aliases.length ? <ShortList values={product.aliases} /> : null],
              ] as const).map(([label, value]) => value && (
                <div key={label}>
                  <dt className="text-xs text-text-muted">{label}</dt>
                  <dd>{value}</dd>
                </div>
              ))}
            </dl>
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
  const { data, isLoading, isFetching, isError, refetch } = useCatalog();
  const { data: inventory, isLoading: counting, isError: countsFailed } = useProductCounts();
  const counts = countsFailed ? undefined : inventory;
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
  const { kind, sort: sortBy = "hosts", order: sortOrder = sortBy === "hosts" ? "desc" : "asc" } = params;
  const found = data?.products.some((p) => (counts?.[p.id] ?? 0) > 0);
  // Until both lists are here, keep the table that the link asks for. Swapping
  // it during loading would drop the keyboard focus.
  const loaded = !!data && !counting;
  const showAll = params.view === "all" || (loaded && !found);
  const sorted = useMemo(() => {
    const products = data?.products.filter((p) =>
      (!kind || p.kind === kind) && (counts?.[p.id] ?? 0) > 0) ?? [];
    return products.sort((a, b) => {
      const comparison = sortBy === "hosts"
        ? (counts?.[a.id] ?? 0) - (counts?.[b.id] ?? 0)
        : collator.compare(a[sortBy], b[sortBy]);
      return (sortOrder === "asc" ? comparison : -comparison) || collator.compare(a.name, b.name);
    });
  }, [data, counts, kind, sortBy, sortOrder]);
  const rows = searchProducts(sorted, search);

  // The catalog starts with the makers in order. Links that sort by a column
  // it doesn't have sort by maker, and a page number means nothing here.
  const order: CatalogOrder = useMemo(() => {
    const by = params.sort === "hosts" ? "hosts" : "maker";
    return { by, direction: params.order ?? (by === "hosts" ? "desc" : "asc") };
  }, [params.sort, params.order]);
  const catalog = useMemo(() => showAll
    ? groupByMaker(data?.products.filter((p) => !kind || p.kind === kind) ?? [], counts ?? {}, order)
    : [], [showAll, data, counts, kind, order]);
  const makers = useMemo(() => searchCatalog(catalog, search, counts ?? {}), [catalog, search, counts]);
  const pageSize = params.size ?? DEFAULT_PRODUCT_PAGE_SIZE;
  const totalPages = Math.max(1, Math.ceil(rows.length / pageSize));
  const page = Math.min(params.page ?? 1, totalPages);
  const pageRows = rows.slice((page - 1) * pageSize, page * pageSize);

  // The form needs the saved rules, and whether this person can change them.
  const mayAdd = signedIn && showAll;
  const local = useLocalRules(signedIn && (showAll || !!selected?.startsWith("local-")));
  const allowed = useCan("POST", "/local-rules/confirm");
  const [change, setChange] = useState<Change>();
  const { toast } = useToast();
  const saveNotice = ruleSaveNotice({ failed: !!local.error, canSave: local.data?.can_save, allowed });
  const makerRule = selected && local.data?.rules.find((r) => r.model_table && isMakerProduct(r.id, selected));
  const addMaker = mayAdd && local.data && (
    <Button variant="secondary" onClick={() => setChange({ action: "upsert", maker: true })}>
      {addMakerLabel(saveNotice)}
    </Button>
  );

  function select(product: CatalogProduct) {
    if (product.source === "bundled") update({ id: product.id });
    else selectLocal(product.id);
  }

  const columnCount = showAll ? 3 : 5;
  const message = isLoading || (!isError && counting) ? (
    <tr><Td colSpan={columnCount}><Skeleton className="h-8 w-full" /></Td></tr>
  ) : isError ? (
    <TableMessage colSpan={columnCount} tone="danger">
      <p role="alert" className="mb-2">Could not load the product catalog. Try again.</p>
      <Button variant="secondary" loading={isFetching} onClick={(event) => {
        event.currentTarget.closest("table")?.focus();
        void refetch();
      }}>Retry catalog</Button>
    </TableMessage>
  ) : !(showAll ? makers : rows).length ? (
    <TableMessage colSpan={columnCount}>
      <p>{data?.products.length ? "No entries match these filters." : "The product catalog is empty."}</p>
      {search.trim() && addMaker && <div className="mt-2">{addMaker}</div>}
    </TableMessage>
  ) : undefined;

  return (
    <div className="space-y-3">
      <Diagnostics items={data?.diagnostics ?? []} />
      {sessionKnown && !signedIn && (
        <p className="rounded border border-border bg-surface p-3 text-xs text-text-secondary">
          Authentication is off. Only bundled products are available. Local rules and contributions require sign-in.
        </p>
      )}
      <div className={controlStyles.bar}>
        <div role="group" aria-label="Products to show" className="flex rounded border border-border text-xs">
          {([["On your network", undefined], ["All makes and models", "all"]] as const).map(([label, view]) => (
            <button key={label} type="button" disabled={!view && !found}
              aria-pressed={showAll === (view === "all")}
              className="h-7 flex-1 whitespace-nowrap rounded-sm px-3 text-text-secondary hover:text-text-primary aria-pressed:bg-accent/15 aria-pressed:font-medium aria-pressed:text-accent disabled:opacity-60"
              onClick={() => update({ view, page: undefined })}>
              {label}
            </button>
          ))}
        </div>
        <div className="relative min-w-44 flex-1">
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
            placeholder={showAll ? "Search makers, models or codes" : "Search products, vendors or models"}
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
        {loaded && (
          <span className="text-xs text-text-secondary">
            {showAll ? catalogSummary(makers) : `${rows.length} of ${data.products.length} products`}
          </span>
        )}
        {addMaker}
        {signedIn && (
          <Button variant="secondary" aria-expanded={rulesOpen} onClick={() => setRulesOpen(!rulesOpen)}>
            Local rules
          </Button>
        )}
      </div>
      {signedIn && rulesOpen && <LocalRules />}
      {data && countsFailed && (
        <p role="alert" className="text-xs text-danger">Could not load host counts. Showing all makes and models.</p>
      )}
      {!!data?.products.length && counts && !found && !countsFailed && (
        <p className="text-xs text-text-secondary">No products found on your network yet, so the full catalog is shown.</p>
      )}
      {showAll ? (
        <CatalogTable makers={makers} counts={counts} kind={kind} search={search} order={order} message={message}
          onSelect={select}
          onSort={(by) => update({
            sort: by === "hosts" ? "hosts" : "vendor",
            order: by === order.by ? (order.direction === "asc" ? "desc" : "asc") : undefined,
            page: undefined,
          })} />
      ) : <TableCard footer={showPagination(totalPages, rows.length) && (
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
                  sort: column,
                  order: column === sortBy ? (sortOrder === "asc" ? "desc" : "asc") : undefined,
                  page: undefined,
                })} />
            ))}
            <Th>Models</Th>
          </TableHead>
          <tbody>
            {message ?? pageRows.map((p) => (
              <tr key={p.id} className={cn(tableStyles.row, tableStyles.rowInteractive)}
                onClick={(e) => {
                  e.currentTarget.querySelector("button")?.focus();
                  select(p);
                }}>
                <Td className="whitespace-nowrap">
                  <button type="button" className="text-left font-medium text-accent hover:underline"
                    aria-haspopup="dialog">{p.name}</button>
                  {p.source !== "bundled" && <LocalLabel />}
                </Td>
                <Td><HostCount product={p} count={counts && (counts[p.id] ?? 0)} /></Td>
                <Td>{kinds[p.kind]}</Td>
                <Td>{p.vendor}</Td>
                <Td><div className="max-w-48 truncate">{p.models.join(", ") || "—"}</div></Td>
              </tr>
            ))}
          </tbody>
        </DataTable>
      </TableCard>}
      {selected && (
        <ProductDetails id={selected} count={counts && (counts[selected] ?? 0)}
          products={data?.products ?? []} selectLocal={selectLocal} close={closeDetails}
          actions={makerRule && (
            <div className="flex flex-wrap gap-2">
              <Button variant="secondary" onClick={() => setChange({ action: "upsert", rule: makerRule, maker: true })}>
                {saveNotice ? "Preview edit" : "Edit maker"}
              </Button>
              <Button variant="secondary" onClick={() => setChange({ action: "disable", rule_id: makerRule.id })}>
                {saveNotice ? "Preview disabling" : "Disable"}
              </Button>
            </div>
          )} />
      )}
      {change && local.data && (
        <RuleDialog change={change} list={local.data} saveNotice={saveNotice} returnFocusTo="#catalog"
          reload={() => local.refetch({ throwOnError: true })} onClose={(saved) => {
            setChange(undefined);
            if (!saved) return;
            // A disabled maker and its models leave the catalog.
            if (change.action === "disable") closeDetails();
            toast.success(change.maker ? "Maker saved." : "Local rules saved.");
          }} />
      )}
    </div>
  );
}
