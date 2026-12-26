import type {
  HTMLAttributes,
  ReactNode,
  TableHTMLAttributes,
  TdHTMLAttributes,
  ThHTMLAttributes,
} from "react";
import { cn } from "../lib/utils";
import { tableStyles } from "../lib/table-styles";
import { SortHeader } from "./sort-header";
import type { SortHeaderProps } from "./sort-header";

/** Bordered card that holds a table and an optional footer (pagination). */
export function TableCard({
  children,
  footer,
  className,
}: {
  children: ReactNode;
  footer?: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn(tableStyles.card, className)}>
      {children}
      {footer != null && footer !== false && (
        <div className={tableStyles.footer}>{footer}</div>
      )}
    </div>
  );
}

/** Horizontally scrollable compact table. */
export function DataTable({
  className,
  children,
  ...props
}: TableHTMLAttributes<HTMLTableElement>) {
  return (
    <div className={tableStyles.scroll}>
      <table className={cn(tableStyles.table, className)} {...props}>
        {children}
      </table>
    </div>
  );
}

export function TableHead({
  className,
  children,
  ...props
}: HTMLAttributes<HTMLTableSectionElement>) {
  return (
    <thead {...props}>
      <tr className={cn(tableStyles.headRow, className)}>{children}</tr>
    </thead>
  );
}

export function Th({
  className,
  ...props
}: ThHTMLAttributes<HTMLTableCellElement>) {
  return <th className={cn(tableStyles.th, className)} {...props} />;
}

/** Sortable header cell with the compact header style. */
export function SortTh<C extends string = string>({
  className,
  ...props
}: SortHeaderProps<C>) {
  return <SortHeader {...props} className={cn(tableStyles.th, className)} />;
}

export function Td({
  className,
  ...props
}: TdHTMLAttributes<HTMLTableCellElement>) {
  return <td className={cn(tableStyles.td, className)} {...props} />;
}

/** Full-width row for the empty and error states. */
export function TableMessage({
  colSpan,
  tone = "muted",
  children,
}: {
  colSpan: number;
  tone?: "muted" | "danger";
  children: ReactNode;
}) {
  return (
    <tr>
      <td
        colSpan={colSpan}
        className={cn(
          tableStyles.message,
          tone === "danger" ? "text-danger" : "text-text-muted",
        )}
      >
        {children}
      </td>
    </tr>
  );
}
