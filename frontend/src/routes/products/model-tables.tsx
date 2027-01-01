import { Fragment } from "react";
import type { IdentityRecognitionPath, IdentityRecognitionTable } from "../../api/generated";
import { deviceTypeLabel, isDeviceType } from "../../lib/device-types";

type TablePath = IdentityRecognitionPath & { model_table: IdentityRecognitionTable };

/** A short name for the list, such as the repository that it comes from. */
function sourceName(source: string) {
  if (!URL.canParse(source)) return source;
  const { hostname, pathname } = new URL(source);
  return hostname === "github.com" ? pathname.split("/")[2] || hostname : hostname.replace(/^www\./, "");
}

function Codes({ values }: { values: string[] }) {
  const parts = new Intl.ListFormat("en-US", { type: "disjunction" }).formatToParts(values);
  return <>
    the model code{" "}
    {parts.map((part, i) => part.type === "element"
      ? <code key={i}>{part.value}</code> : <Fragment key={i}>{part.value}</Fragment>)}
  </>;
}

// Name every condition of the table. The format stands for its pattern.
function TableMatch({ path, nameOf }: { path: TablePath; nameOf: (productId: string) => string | undefined }) {
  const values = (field: string) => path.conditions.find((c) => c.field === field)?.values ?? [];
  const unknown = path.conditions.some((c) => c.field === "model_code" && c.operator === "unmapped");
  const adapter = path.conditions.find((c) => c.field === "adapter_vendor");
  const maker = adapter?.values[0];
  const knownMakerOnly = adapter?.operator === "if_known_brand";
  const [type] = values("device_type");
  const reported = path.signal === "mdns.device";
  const local = path.source === "local_rule";
  const { fallback, example } = path.model_table;
  const family = <>“{nameOf(fallback) ?? fallback}”</>;
  return (
    <div className="space-y-1">
      <p>
        {reported ? "The model that the device reports over mDNS" : "The network name"}{" "}
        {knownMakerOnly ? "has the expected format"
          : maker && !local ? <>has the format that {maker} uses</> : "matches the table's pattern"},
        {" "}with {unknown ? "a model code that is not in the list" : <Codes values={values("model_code")} />}
        {type && <>, the device type is {isDeviceType(type) ? deviceTypeLabel(type) : type}</>}
        {knownMakerOnly
          ? <>. If the adapter maker is known, it must be {maker}. A private MAC address is fine.</>
          : <>{maker && <>, and the network adapter is made by {maker}</>}.</>}
      </p>
      {local && !unknown && <p>When these conditions match, Scanorama suggests this model.</p>}
      <p className="text-text-secondary">
        {!unknown && "With an unknown code, "}
        {local ? <>Scanorama suggests {family}.</>
          : reported && !knownMakerOnly ? <>{unknown ? "Scanorama" : "Scanorama only"} suggests {family}.</>
            : <>{unknown ? "The" : "the"} {knownMakerOnly ? "host list shows" : "host shows as"} {family}.</>}
      </p>
      {example && (
        <div className="pt-2">
          <h4 className="mb-1 text-xs font-medium text-text-secondary">
            {reported ? "Example of a reported model" : "Example name"}
          </h4>
          <code>{example}</code>
        </div>
      )}
    </div>
  );
}

/** Explains the products that a list of model codes names, without its pattern. */
export function ModelTables({ paths, nameOf }: {
  paths: IdentityRecognitionPath[];
  nameOf: (productId: string) => string | undefined;
}) {
  const tables = paths.filter((p): p is TablePath => !!p.model_table);
  if (!tables.length) return null;
  const sources = new Map(tables.map((p) => p.model_table).filter((t) => t.source || t.license)
    .map((t) => [`${t.source ?? ""}\n${t.license ?? ""}`, t]));
  return <>
    {tables.map((path, i) => <TableMatch key={i} path={path} nameOf={nameOf} />)}
    {sources.size > 0 && (
      <div>
        <h4 className="mb-1 text-xs font-medium text-text-secondary">
          {tables.some((p) => p.model_table.source) ? "Where the model list comes from" : "Model list license"}
        </h4>
        <ul>
          {Array.from(sources, ([key, { source, license }]) => (
            <li key={key}>
              {source && (
                <a href={source} target="_blank" rel="noreferrer" className="text-accent hover:underline">{sourceName(source)}</a>
              )}
              {source && license && ", "}
              {license && <>{license}{/licen[cs]e/i.test(license) ? "" : " license"}</>}
            </li>
          ))}
        </ul>
      </div>
    )}
  </>;
}
