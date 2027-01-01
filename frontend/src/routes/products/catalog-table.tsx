import { Fragment, useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import type { CatalogProduct } from "../../api/hooks/use-catalog";
import { DataTable, SortTh, TableCard, TableHead, Td, Th } from "../../components/data-table";
import {
  productKinds, shorten, type CatalogOrder, type Maker, type ProductCounts, type ProductNode,
} from "../../lib/product-catalog";
import { tableStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { AddedByYou, HostCount } from "./product-parts";

const MAKERS_SHOWN = 25;
const PRODUCTS_SHOWN = 10;
const indents = ["", "pl-8", "pl-14", "pl-20"];
const indent = (level: number) => indents[Math.min(level, indents.length - 1)];

type Kind = CatalogProduct["kind"];

interface Props {
  makers: Maker[];
  counts?: ProductCounts;
  kind?: Kind;
  search: string;
  order: CatalogOrder;
  onSort: (by: CatalogOrder["by"]) => void;
  onSelect: (product: CatalogProduct) => void;
  /** Shown instead of the makers while there are none to show. */
  message?: ReactNode;
}

function Total({ value }: { value: number }) {
  return value ? value : <span className="text-text-muted">—</span>;
}

// A click on a button or link in the row has its own action.
const onRow = (action: () => void) => (event: MouseEvent<HTMLTableRowElement>) => {
  if (!(event.target as Element).closest("button, a")) action();
};

export function CatalogTable({ makers, counts, kind, search, order, onSort, onSelect, message }: Props) {
  // Groups the user opened or closed and lists shown in full. Each search starts
  // afresh, and clearing it brings back what was open before.
  const [choices, setChoices] = useState<Record<string, boolean>>({});
  const scope = search.trim();
  const keyOf = (id: string) => `${scope}\n${id}`;
  const choose = (id: string, value: boolean) => setChoices((prev) => ({ ...prev, [keyOf(id)]: value }));
  const isOpen = (id: string, initially: boolean) => choices[keyOf(id)] ?? initially;

  // "Show more" disappears when used, so focus moves to the first row it added.
  const body = useRef<HTMLTableSectionElement>(null);
  const [reveal, setReveal] = useState<string>();
  useEffect(() => {
    if (!reveal) return;
    const row = Array.from(body.current?.rows ?? []).find((r) => r.dataset.row === reveal);
    row?.querySelector<HTMLElement>("button")?.focus();
  }, [reveal]);

  // Without other kinds of product there are no models to count.
  const countProducts = kind === "os" || kind === "software";
  const amount = (item: Maker | ProductNode) => countProducts ? item.products : item.models;

  function list<T extends { hosts: number }>(
    id: string, label: string, items: T[], limit: number, level: number,
    key: (item: T) => string, render: (item: T) => ReactNode,
  ) {
    const shown = isOpen(`all:${id}`, false) ? items : shorten(items, limit);
    const hidden = items.length - shown.length;
    return <>
      {shown.map(render)}
      {hidden > 0 && (
        <tr key={`more:${id}`} className={tableStyles.row}>
          <Td colSpan={3} className={indent(level)}>
            <button type="button" className="py-1 text-accent hover:underline"
              aria-label={`Show ${hidden} more ${label}`}
              onClick={() => {
                const first = items.find((item) => !shown.includes(item));
                choose(`all:${id}`, true);
                if (first) setReveal(key(first));
              }}>
              Show {hidden} more
            </button>
          </Td>
        </tr>
      )}
    </>;
  }

  function name(product: CatalogProduct, text: string) {
    return <>
      <button type="button" aria-haspopup="dialog" className="py-1 text-left font-medium text-accent hover:underline"
        onClick={(event) => {
          event.currentTarget.focus(); // Safari doesn't focus a clicked button
          onSelect(product);
        }}>
        {text}
      </button>
      {!kind && product.kind !== "hardware" && <span className="text-text-muted">{productKinds[product.kind]}</span>}
      {product.source !== "bundled" && <AddedByYou />}
    </>;
  }

  function nodeRows(node: ProductNode, level: number): ReactNode {
    const { product, children, names } = node;
    const id = `product:${product.id}`;
    const own = counts && (counts[product.id] ?? 0);
    const group = children.length + names.length > 0;
    const open = group && isOpen(id, !!node.found);
    // The row already stands under its maker. Names such as iPhone 6 stay whole.
    const text = product.model && product.name === `${product.vendor} ${product.model}` ? product.model : product.name;
    return [
      <tr key={id} data-row={id} className={cn(tableStyles.row, tableStyles.rowInteractive)}
        onClick={onRow(() => {
          if (group) choose(id, !open);
          else onSelect(product);
        })}>
        <Td className={indent(level)}>
          <div className="flex items-center gap-1">
            {group ? (
              <button type="button" aria-expanded={open} aria-label={`Models of ${product.name}`}
                className="-ml-1 flex size-6 shrink-0 items-center justify-center rounded hover:bg-surface-raised"
                onClick={() => choose(id, !open)}>
                <Chevron open={open} />
              </button>
            ) : <span className="-ml-1 size-6 shrink-0" />}
            <div className="flex min-w-0 flex-wrap items-center gap-x-2 wrap-anywhere">{name(product, text)}</div>
          </div>
        </Td>
        <Td className="text-right tabular-nums">{group && <Total value={amount(node)} />}</Td>
        <Td className="text-right tabular-nums">
          {children.length ? (counts ? node.hosts : "—")
            : <HostCount product={product} count={own} />}
        </Td>
      </tr>,
      open && children.length > 0 && <Fragment key={`${id}:children`}>
        {!!own && (
          <tr className={tableStyles.row}>
            <Td className={cn(indent(level + 1), "text-text-muted")}><span className="pl-6">Exact model not known</span></Td>
            <Td />
            <Td className="text-right tabular-nums"><HostCount product={product} count={own} /></Td>
          </tr>
        )}
        {list(id, `of ${product.name}`, children, PRODUCTS_SHOWN, level + 1,
          (child) => `product:${child.product.id}`, (child) => nodeRows(child, level + 1))}
      </Fragment>,
      open && names.map((model) => (
        <tr key={`${id}:${model}`} className={tableStyles.row}>
          <Td colSpan={3} className={cn(indent(level + 1), "wrap-anywhere")}><span className="pl-6">{model}</span></Td>
        </tr>
      )),
    ];
  }

  function makerRows(maker: Maker): ReactNode {
    const id = `maker:${maker.key}`;
    if (maker.single) {
      const [{ product }] = maker.nodes;
      const repeats = product.name.toLowerCase().startsWith(maker.name.toLowerCase());
      return (
        <tr key={id} data-row={id} className={cn(tableStyles.row, tableStyles.rowInteractive)}
          onClick={onRow(() => onSelect(product))}>
          <Td>
            <div className="flex flex-wrap items-center gap-x-2 pl-6 wrap-anywhere">
              {!repeats && <span className="font-semibold">{maker.name}</span>}
              {name(product, product.name)}
            </div>
          </Td>
          <Td className="text-right tabular-nums"><Total value={amount(maker)} /></Td>
          <Td className="text-right tabular-nums">
            <HostCount product={product} count={counts && (counts[product.id] ?? 0)} />
          </Td>
        </tr>
      );
    }
    const open = isOpen(id, !!scope);
    return [
      <tr key={id} data-row={id} className={cn(tableStyles.row, tableStyles.rowInteractive)}
        onClick={onRow(() => choose(id, !open))}>
        <Td>
          <div className="flex flex-wrap items-center gap-x-2">
            <button type="button" aria-expanded={open}
              className="flex items-center gap-1 text-left font-semibold wrap-anywhere"
              onClick={() => choose(id, !open)}>
              <span className="-ml-1 flex size-6 shrink-0 items-center justify-center"><Chevron open={open} /></span>
              {maker.name}
            </button>
            {maker.local && <AddedByYou />}
          </div>
        </Td>
        <Td className="text-right tabular-nums"><Total value={amount(maker)} /></Td>
        <Td className={cn("text-right tabular-nums", !maker.hosts && "text-text-muted")}>
          {counts ? maker.hosts : "—"}
        </Td>
      </tr>,
      open && <Fragment key={`${id}:products`}>
        {list(id, `of ${maker.name}`, maker.nodes, PRODUCTS_SHOWN, 1,
          (node) => `product:${node.product.id}`, (node) => nodeRows(node, 1))}
      </Fragment>,
    ];
  }

  return (
    <TableCard footer={!message && (
      <p className="pt-2 text-xs text-text-muted">
        {!countProducts && "A model is one exact hardware model. Product families, operating systems and software are not counted as models. "}
        A host counts once for each of its products.
      </p>
    )}>
      <DataTable id="catalog" tabIndex={-1} aria-label="Product catalog">
        <TableHead>
          <SortTh column="maker" label="Maker" sortBy={order.by} sortOrder={order.direction} onSort={onSort}
            className="w-full" />
          <Th className="text-right">{countProducts ? "Products" : "Models"}</Th>
          <SortTh column="hosts" label="Your hosts" sortBy={order.by} sortOrder={order.direction} onSort={onSort}
            className="text-right" />
        </TableHead>
        <tbody ref={body}>
          {message ?? list("makers", "makers", makers, MAKERS_SHOWN, 0, (maker) => `maker:${maker.key}`, makerRows)}
        </tbody>
      </DataTable>
    </TableCard>
  );
}

function Chevron({ open }: { open: boolean }) {
  const Icon = open ? ChevronDown : ChevronRight;
  return <Icon className="size-3.5 text-text-muted" aria-hidden />;
}
