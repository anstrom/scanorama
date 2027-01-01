import { type ReactNode } from "react";
import type { IdentityRecognitionPath } from "../../api/generated";
import { deviceTypeLabel, isDeviceType } from "../../lib/device-types";
import { ModelTables } from "./model-tables";

type Path = IdentityRecognitionPath;
type Condition = Path["conditions"][number];

const fields: Record<string, string> = {
  network_name: "Network name", certificate_name: "Certificate name", cert_issuer: "Certificate issuer",
  device_type: "Device type", adapter_vendor: "Network adapter maker", mac: "MAC address",
  mdns_service: "Advertised service", http_title: "Web page title", http_server: "Web server",
  service_banner: "Service banner", tls_product: "Certificate product", hostname: "Network name",
  os_text: "OS description", snmp_text: "SNMP description", snmp_oid: "SNMP object ID",
  description: "SNMP description", model: "Model", type: "Service type", product: "Product in the banner",
  manufacturer: "Manufacturer", board: "Board", chipset: "Chipset", platform: "Platform",
};

const reports: Record<string, string> = {
  os: "OS name", hardware: "Hardware name", software: "Software name", service: "Service name",
  "imported-application": "Imported application", "imported-server": "Imported server",
};

const groups: Record<string, string> = {
  name: "Network names", brand: "Network names", model: "Model names",
  certificate: "Certificates", cert_issuer: "Certificates", corporation: "Certificates", adapter_vendor: "Network adapters",
  reported_model: "Device reports", os_name: "Operating system", fingerprint: "OS fingerprint",
  snmp: "SNMP", banner: "Service banners", report: "Reported names", evidence: "Network clues",
};

function group(path: Path) {
  if (path.conditions[0]?.field === "certificate_name") return "Certificates";
  switch (path.signal) {
    case "cast.info": return "Cast device information";
    case "airplay.info": return "AirPlay device information";
    case "hue.info": return "Hue bridge information";
    case "mdns-service":
    case "mdns.service": return "mDNS services";
    case "mdns.device": return "mDNS device reports";
    case "ubiquiti.discovery": return "Ubiquiti discovery";
    case "roon.discovery": return "Roon discovery";
    case "software": return path.scope === "host" ? "Host software" : "Software on a port";
    case "os": return "Operating system";
  }
  return groups[path.source] ?? (path.signal ?? path.source).replaceAll(/[._]/g, " ");
}

const verbs: Record<string, string> = {
  exact: "is", contains: "contains", prefix: "starts with", regex: "matches",
  normalized: "matches the model", similar: "matches or resembles", brand: "matches",
};

function describe(path: Path, { field, operator, values }: Condition, first: boolean): ReactNode {
  if (operator === "suffix_capture") return "the name includes the end of the MAC address";
  if (field === "snmp_oid" && operator === "regex") return "SNMP product ID belongs to this family";
  if (field === "model" && operator === "regex" && path.source === "identifier") {
    return "Reports a model code in this family with no exact catalog match";
  }
  if (field === "port_state" && operator === "exact" && values[0] === "open") {
    return "a scan confirms the advertised port is open";
  }
  if (field === "open_port" && operator === "exact") return `port ${values.join(" or ")} is open`;
  if (field === "adapter_vendor" && operator === "if_known_brand") {
    const makers = new Intl.ListFormat("en-US", { type: "disjunction" }).format(values);
    return `the adapter maker matches ${makers}, unless the maker is unknown or the MAC address is missing or randomized`;
  }
  const label = field === "name" ? reports[path.signal ?? ""] ?? "OS name"
    : fields[field] ?? field.replaceAll("_", " ");
  const name = first || /^[A-Z]{2}/.test(label) ? label : label.charAt(0).toLowerCase() + label.slice(1);
  const value = values.map((v) => field === "device_type" && isDeviceType(v) ? deviceTypeLabel(v) : v).join(" or ");
  const service = field === "mdns_service" || field === "type" || (field === "name" && path.signal === "mdns-service");
  if (service && operator === "exact") return `${first ? "Announces" : "announces"} ${value}`;
  if (first && field === "model" && operator === "exact" && path.signal === "mdns.service") return `Reports model ${value}`;
  if (operator === "regex") return <>{name} matches <code className="text-xs">{value}</code></>;
  if (field === "model" && operator === "normalized") return `Reports model ${value}`;
  return `${name} ${verbs[operator] ?? operator} ${value}`;
}

// Only combine a literal prefix with a fixed six-digit capture. Other name
// patterns can have optional parts or more than one possible suffix length.
function shortMACPrefix(path: Path) {
  const [label] = path.conditions;
  const suffix = "(?P<mac>[0-9a-f]{6})$";
  const pattern = label?.values[0] ?? "";
  if (label?.field !== "network_name" || label.operator !== "regex" || !pattern.endsWith(suffix) ||
      !path.conditions.some((c) => c.operator === "suffix_capture")) return;
  const prefix = pattern.slice(0, -suffix.length);
  return /^\^[a-z0-9_-]+$/i.test(prefix) ? prefix.slice(1) : undefined;
}

function productIDs(path: Path) {
  const [condition] = path.conditions;
  return path.conditions.length === 1 && condition.field === "snmp_oid" && condition.operator === "regex";
}

const visibleItems = 4;

export function ShortList({ values }: { values: string[] }) {
  return <>
    {values.slice(0, visibleItems).join(", ")}
    {values.length > visibleItems && (
      <details>
        <summary className="cursor-pointer text-accent">{values.length - visibleItems} more</summary>
        {values.slice(visibleItems).join(", ")}
      </details>
    )}
  </>;
}

function Conditions({ path }: { path: Path }) {
  if (path.source === "roon.discovery") {
    const port = path.conditions.find((c) => c.field === "udp_reply_port")?.values[0];
    return <>A valid SOOD reply on UDP port {port} must carry the Roon Server service ID.
      Smart Scan requires an open TCP port 9330 or a reply within 90 days during the current address assignment.
      After a reply, it waits at least seven days before checking again.
      A local scan can also check UDP port {port} when it is open or open|filtered.
      Rejecting Roon Server, stating its version, or choosing different software on that endpoint stops the check.</>;
  }
  if (path.source === "certificate") {
    const port = path.conditions.find((c) => c.field === "open_tcp_port")?.values[0];
    const names = path.conditions.filter((c) => c.field === "dns_san").flatMap((c) => c.values);
    return <>The TLS certificate on open TCP port {port} must list {names.join(" and ")}. This check skips floating addresses.</>;
  }
  const prefix = shortMACPrefix(path);
  if (prefix) {
    return <>Network name is <code>{prefix}</code> followed by the last six digits of the MAC address
      {path.conditions.slice(1).filter((c) => c.operator !== "suffix_capture").map((c, i) => (
        <span key={i}> and {describe(path, c, false)}</span>
      ))}
    </>;
  }
  return path.conditions.map((condition, j) => (
    <span key={j}>{j > 0 && " and "}{describe(path, condition, j === 0)}</span>
  ));
}

function Matches({ paths }: { paths: Path[] }) {
  return <ul className="space-y-1">
    {paths.map((path, i) => (
      <li key={i}>
        <Conditions path={path} />
        {path.suggestion_only && <span className="ml-2 text-xs text-text-muted">suggestion only</span>}
      </li>
    ))}
  </ul>;
}

export function Recognition({ paths, local, nameOf }: {
  paths: Path[];
  local: boolean;
  nameOf: (productId: string) => string | undefined;
}) {
  const byGroup = new Map<string, Path[]>();
  for (const path of paths.filter((p) => !p.model_table).toSorted((a, b) => Number(a.suggestion_only) - Number(b.suggestion_only))) {
    const key = group(path);
    const matches = byGroup.get(key) ?? [];
    // One family can span several bounded expressions in the rule engine.
    if (productIDs(path) && matches.some((p) => productIDs(p) && p.suggestion_only === path.suggestion_only)) continue;
    matches.push(path);
    byGroup.set(key, matches);
  }
  return (
    <section className="space-y-3">
      <h3 className="font-medium">How it is recognized</h3>
      {local ? <p>See Local rules for the patterns that suggest this product.</p> : !paths.length && (
        <p>Scanorama cannot recognize this by itself. You can choose it on a host's page.</p>
      )}
      <ModelTables paths={paths} nameOf={nameOf} />
      {Array.from(byGroup, ([label, matches]) => (
        <div key={label}>
          <h4 className="mb-1 text-xs font-medium text-text-secondary">{label}</h4>
          <Matches paths={matches.slice(0, visibleItems)} />
          {matches.length > visibleItems && (
            <details className="mt-1">
              <summary className="cursor-pointer text-accent">Show {matches.length - visibleItems} more</summary>
              <Matches paths={matches.slice(visibleItems)} />
            </details>
          )}
        </div>
      ))}
    </section>
  );
}
