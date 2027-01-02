export type ExportFormat = "csv" | "json";
export type ExportParams = Record<string, string | number | boolean | undefined>;

/** Builds the full download URL from a base path and a param map. */
export function buildExportURL(basePath: string, params: ExportParams, format: ExportFormat): string {
  const qs = new URLSearchParams();
  qs.set("format", format);
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== "" && value !== null) {
      qs.set(key, String(value));
    }
  }
  return `${basePath}?${qs.toString()}`;
}

/** Downloads a list; the browser saves the file, so no fetch is needed. */
export function downloadExport(basePath: string, params: ExportParams, format: ExportFormat) {
  window.location.href = buildExportURL(basePath, params, format);
}
