import { useState } from "react";
import { useCatalog } from "../../api/hooks/use-catalog";
import type { DecisionRequest } from "../../api/hooks/use-host-decisions";
import { Button, Skeleton } from "../../components";
import { MAX_OVERRIDE_REASON } from "../../components/override-reason";
import { isOSFamily, MAX_OS_VERSION, OS_FAMILIES } from "../../lib/os-families";
import { searchProducts } from "../../lib/product-search";
import { controlStyles } from "../../lib/table-styles";
import { decisionFor, kindName, matchesName, unlistedSoftware, type Kind } from "./decision";
import { scopeLabel, type Answer, type Identity, type Target } from "./identity";

export interface Edit {
  kind: Kind;
  answer?: Answer;
  suggestion?: Target;
  identity: Identity;
}

const field = controlStyles.field + " block w-full mt-1";

export function DecisionForm({ edit, softwareRows, onUndo, address, signedIn, pending, blocked, onSave, onCancel }: {
  edit: Edit;
  softwareRows: Identity["software"];
  onUndo: (ids: string[]) => void;
  address?: string;
  signedIn: boolean;
  pending: boolean;
  blocked: boolean;
  onSave: (request: DecisionRequest) => void;
  onCancel: () => void;
}) {
  const { kind, answer, suggestion } = edit;
  const target = suggestion ?? answer;
  const os = kind === "os";
  const software = kind === "software";
  const catalog = useCatalog();
  const [query, setQuery] = useState("");
  const [parent, setParent] = useState("");
  const [product, setProduct] = useState(target?.product_id ?? "");
  const [unlisted, setUnlisted] = useState(!!target?.label && !target.product_id);
  const [label, setLabel] = useState(unlisted ? target?.label ?? "" : "");
  const [family, setFamily] = useState(answer && "family" in answer ? answer.family ?? "" : "");
  const [port, setPort] = useState("");
  const [transport, setTransport] = useState("tcp");
  const [virtualHost, setVirtualHost] = useState("");
  const [reason, setReason] = useState("");

  // Never turn observed details into operator statements while editing.
  const release = !suggestion && answer && "stated" in answer ? answer : undefined;
  const [version, setVersion] = useState(release?.stated.includes("version") ? release.version ?? "" : "");
  const [edition, setEdition] = useState(release && "edition" in release && release.stated.includes("edition") ? release.edition ?? "" : "");
  const [build, setBuild] = useState(release && "build" in release && release.stated.includes("build") ? release.build ?? "" : "");

  const products = (catalog.data?.products ?? []).filter((p) =>
    p.kind === kind && (p.source === "bundled" || (signedIn && !os)));
  const parents = new Set(products.map((p) => p.parent));
  const families = products.filter((p) => parents.has(p.id));
  const matches = searchProducts(products.filter((p) => !parent || p.parent === parent || p.id === parent), query);
  const exact = unlisted ? products.filter((p) => matchesName(p, label)) : [];
  const ambiguous = exact.length > 1;
  const selected = unlisted ? (ambiguous ? undefined : exact[0]) : matches.find((p) => p.id === product);
  const scope: Answer["scope"] = answer?.scope ?? {
    type: "endpoint", address, port: Number(port), transport,
    ...(virtualHost.trim() && { virtual_host: virtualHost.trim().toLowerCase().replace(/\.$/, "") }),
  };

  // A software label and a product ID are separate server targets. Replacing
  // the former requires an explicit undo before the catalog choice.
  const previous = software && selected
    ? unlistedSoftware(softwareRows, scope).find((row) => row.label && matchesName(selected, row.label))
    : undefined;
  const validTarget = !previous && (unlisted
    ? !!label.trim() && catalog.isSuccess && !ambiguous
    : !!selected || (os && !product && !query));

  const needsFamily = os && !selected?.firmware;
  const canSave = validTarget && (!needsFamily || isOSFamily(family));

  function selectProduct(id: string) {
    setProduct(id);
    setUnlisted(false);
    if (id === (unlisted ? selected?.id : product)) return;
    setVersion("");
    setEdition("");
    setBuild("");
  }

  function save() {
    if (blocked || !canSave) return;
    onSave(decisionFor(edit.identity, {
      kind, action: "select", scope,
      ...(selected ? { product_id: selected.id } : unlisted ? { label: label.trim() } : {}),
      ...(os && isOSFamily(family) && { family }),
      ...(version.trim() && { version: version.trim() }),
      ...(software && edition.trim() && { edition: edition.trim() }),
      ...(software && build.trim() && { build: build.trim() }),
      ...(signedIn && reason.trim() && { reason: reason.trim() }),
    }));
  }

  return (
    <form autoComplete="off" aria-label={`Choose ${kindName[kind]}`} data-unsaved-draft
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          if (!pending) onCancel();
        }
      }}
      onSubmit={(e) => { e.preventDefault(); save(); }}>
      <fieldset disabled={pending} className="min-w-0 space-y-2 rounded border border-border p-3">
        <legend className="font-medium">Choose {kindName[kind]}</legend>
        {software && (answer ? <>
          <p>{scopeLabel(scope)}</p>
          <p>Choosing a different product adds it alongside this one.</p>
        </> : <>
          <p>{address}</p>
          <div className="grid grid-cols-2 gap-2">
            <label>Port<input className={field} autoFocus type="number" min={1} max={65535} required
              value={port} onChange={(e) => setPort(e.target.value)} /></label>
            <label>Transport<select className={field} value={transport} onChange={(e) => setTransport(e.target.value)}>
              <option>tcp</option><option>udp</option>
            </select></label>
          </div>
          <label className="block">Virtual host (optional)<input className={field}
            value={virtualHost} onChange={(e) => setVirtualHost(e.target.value)} /></label>
        </>)}
        {os && <label className="block">OS family
          <select autoFocus required={needsFamily} className={field} value={family} onChange={(e) => setFamily(e.target.value)}>
            <option value="">{needsFamily ? "Choose a family" : "No family"}</option>
            {OS_FAMILIES.map((f) => <option key={f}>{f}</option>)}
          </select>
        </label>}
        <label className="block">Search catalog
          <input autoFocus={!os && (!software || !!answer)} type="search" className={field} value={query}
            onChange={(e) => setQuery(e.target.value)} />
        </label>
        {catalog.isLoading ? <Skeleton className="h-7 w-full" /> :
          catalog.isError ? <p role="alert">Could not load the catalog.</p> : <>
            {families.length > 0 && <label className="block">Product family
              <select className={field} value={parent} onChange={(e) => {
                setParent(e.target.value);
                setQuery("");
                selectProduct(e.target.value);
              }}>
                <option value="">All families</option>
                {families.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </label>}
            <label className="block">Catalog product
              <select className={field} value={unlisted ? "" : selected?.id ?? ""} onChange={(e) => {
                if (ambiguous) {
                  setParent("");
                  setQuery("");
                }
                selectProduct(e.target.value);
              }}>
                <option value="">{os ? "OS family only" : "Choose a product"}</option>
                {(ambiguous ? exact : matches).map((p) => <option key={p.id} value={p.id}>{p.name} · {p.id}</option>)}
              </select>
            </label>
            {!matches.length && !ambiguous && <p>No matching products.</p>}
          </>}
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={unlisted} onChange={(e) => {
            selectProduct("");
            setUnlisted(e.target.checked);
          }} />Enter an unlisted name
        </label>
        {unlisted && <label className="block">Unlisted name
          <input required maxLength={120} className={field} value={label} onChange={(e) => setLabel(e.target.value)} />
        </label>}
        {unlisted && ambiguous && <p role="alert">Several products match. Choose one in Catalog product.</p>}
        {unlisted && selected && (
          <p role="status">Recognized catalog product · {selected.name} · {selected.id}</p>
        )}
        {previous && <div role="alert" className="space-y-1">
          <p>Undo the unlisted choice for {previous.label} on {scopeLabel(scope)} before saving the catalog product.</p>
          <Button type="button" variant="secondary" disabled={blocked}
            onClick={() => onUndo(previous.decision_ids)}>Undo {previous.label} · {scopeLabel(scope)}</Button>
        </div>}
        {(os || software) && <label className="block">Version (optional)
          <input className={field} maxLength={os ? MAX_OS_VERSION : undefined} value={version}
            onChange={(e) => setVersion(e.target.value)} />
        </label>}
        {software && <div className="grid grid-cols-2 gap-2">
          <label>Edition<input className={field} value={edition} onChange={(e) => setEdition(e.target.value)} /></label>
          <label>Build<input className={field} value={build} onChange={(e) => setBuild(e.target.value)} /></label>
        </div>}
        {signedIn && <label className="block">Reason (optional)
          <input className={field} maxLength={MAX_OVERRIDE_REASON} value={reason} onChange={(e) => setReason(e.target.value)} />
        </label>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" loading={pending} disabled={blocked || !canSave}>
            Save {kindName[kind]}
          </Button>
          <Button type="button" variant="secondary" onClick={onCancel}>Cancel</Button>
        </div>
      </fieldset>
    </form>
  );
}
