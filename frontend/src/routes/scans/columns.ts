import type { ColumnDef } from "../../components/column-toggle";

export const SCAN_COLUMNS: ColumnDef[] = [
  { key: "what", label: "What", alwaysVisible: true },
  { key: "scan", label: "Scan" },
  { key: "result", label: "Result", alwaysVisible: true },
  { key: "started_by", label: "Started by" },
  { key: "started", label: "Started" },
  { key: "took", label: "Took" },
  { key: "name", label: "Scan name", defaultVisible: false },
  { key: "ports", label: "Ports", defaultVisible: false },
];

/** Columns that only a wide page has room for. */
export const WIDE_ONLY = "max-xl:hidden";
