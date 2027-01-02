import { z } from "../../lib/zod";
import { enumParam, pageSizeParam, positiveIntParam, textParam } from "../../lib/url-state";

export const reportSearchSchema = z.object({
  q: textParam,
  expiry: enumParam(["expired", "next_30_days"]),
  open: textParam,
  devicePage: positiveIntParam,
  deviceSize: pageSizeParam,
  sort: enumParam(["name", "version", "issuer", "expires", "host_count"]),
  order: enumParam(["asc", "desc"]),
  page: positiveIntParam,
  size: pageSizeParam,
});

export type ReportSearch = z.infer<typeof reportSearchSchema>;
