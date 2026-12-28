import { useState } from "react";
import { getErrorMessage } from "../../api/errors";
import {
  useAddManualIdentity,
  useIdentityCatalog,
  type CatalogProduct,
} from "../../api/hooks/use-identities";
import { useProducts } from "../../api/hooks/use-products";
import { matchingModels, type DeviceChoice } from "./model-choices";
import { Button, Skeleton } from "../../components";
import { useToast } from "../../components/toast-provider";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";

/** Catalog hits listed before the search has to be narrowed. */
const MAX_RESULTS = 8;

const matches = (product: CatalogProduct, term: string) =>
  [
    product.name,
    product.vendor,
    product.id,
    product.family,
    product.model,
    ...(product.aliases ?? []),
  ].some((text) => text?.toLowerCase().includes(term));

function CatalogResults({
  query,
  onPick,
  onChooseDevice,
}: {
  query: string;
  onChooseDevice?: (device: DeviceChoice) => void;
  onPick: (product: CatalogProduct) => void;
}) {
  const { data, isLoading, isError } = useIdentityCatalog();
  const devices = useProducts();
  const term = query.trim().toLowerCase();
  if (term === "") return null;
  // A known hardware family can accept a typed model even with no named variants.
  const hardware = new Map(data?.filter((p) => p.kind === "hardware" && !p.model).map((p) => [p.id, p]));
  const brands = onChooseDevice ? (devices.data?.products ?? []).filter((p) =>
    p.kind === "product" && (p.models?.length || hardware.get(p.id)?.vendor === p.manufacturer) &&
    ([p.name, p.manufacturer, ...p.aliases].some((text) => text.toLowerCase().includes(term)) ||
      matchingModels(p.models, term).length > 0)
  ) : [];
  const hits = (data ?? []).filter((p) => matches(p, term) &&
    !(p.kind === "hardware" && !p.model && brands.some((brand) => brand.id === p.id)));
  const limit = Math.max(0, MAX_RESULTS - brands.length);
  const more = hits.length + brands.length - MAX_RESULTS;
  if (!hits.length && !brands.length) {
    if (isLoading || (onChooseDevice && devices.isLoading)) return <Skeleton className="h-6 w-40" />;
    if (isError || (onChooseDevice && devices.isError)) {
      return <p className="text-danger">Could not load the product catalog.</p>;
    }
    return <p className="text-text-muted">No products match.</p>;
  }
  return (
    <>
      <ul aria-label="Matching products" className="space-y-0.5">
        {brands.slice(0, MAX_RESULTS).map((p) => (
          <li key={`device-${p.id}`}>
            <button
              type="button"
              className="w-full rounded px-2 py-1 text-left hover:bg-surface-raised"
              onClick={() => onChooseDevice?.({ id: p.id, name: p.name })}
            >
              <span className="text-text-primary">{p.name}</span> · Choose model
            </button>
          </li>
        ))}
        {hits.slice(0, limit).map((p) => (
          <li key={p.id}>
            <button
              type="button"
              className="w-full rounded px-2 py-1 text-left break-words hover:bg-surface-raised focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
              onClick={() => onPick(p)}
            >
              <span className="text-text-primary">{p.name}</span>{" "}
              <span className="text-[11px] text-text-muted">
                {p.vendor} · {p.kind === "os" ? "OS" : p.kind}
              </span>
            </button>
          </li>
        ))}
      </ul>
      {more > 0 && (
        <p className="text-[11px] text-text-muted">
          {more} more. Narrow the search to see them.
        </p>
      )}
    </>
  );
}

/** Records a product the operator knows is on the host. */
export function ManualProductForm({
  hostId,
  onDone,
  onChooseDevice,
}: {
  hostId: string;
  onChooseDevice?: (device: DeviceChoice) => void;
  onDone: () => void;
}) {
  const { toast } = useToast();
  const add = useAddManualIdentity(hostId);
  const [query, setQuery] = useState("");
  const [picked, setPicked] = useState<CatalogProduct>();
  const [version, setVersion] = useState("");

  async function save() {
    if (!picked) return;
    try {
      await add.mutateAsync({
        product: picked.id,
        version: version.trim() || undefined,
      });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to add the product."));
      return;
    }
    toast.success(`${picked.name} added.`);
    onDone();
  }

  return (
    <form
      aria-label="Add product"
      className="space-y-2 rounded border border-border bg-surface-raised/40 p-2"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      {picked ? (
        <>
          <div className="flex items-center justify-between gap-2">
            <p className="min-w-0 break-words text-text-primary">
              {picked.name}{" "}
              <span className="text-[11px] text-text-muted">
                {picked.vendor}
              </span>
            </p>
            <Button
              type="button"
              variant="ghost"
              className="px-2 py-0.5 text-[11px]"
              disabled={add.isPending}
              onClick={() => setPicked(undefined)}
            >
              Change
            </Button>
          </div>
          <input
            type="text"
            autoFocus
            aria-label="Version (optional)"
            placeholder="Version (optional)"
            value={version}
            disabled={add.isPending}
            onChange={(e) => setVersion(e.target.value)}
            className={cn(controlStyles.field, "w-full")}
          />
        </>
      ) : (
        <>
          <input
            type="search"
            autoFocus
            aria-label="Search products"
            placeholder="Search by name, vendor or model"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className={cn(controlStyles.field, "w-full")}
          />
          <CatalogResults query={query} onPick={setPicked} onChooseDevice={onChooseDevice} />
        </>
      )}
      <div className="flex gap-2">
        {picked && (
          <Button
            type="submit"
            className="px-2 py-0.5 text-[11px]"
            loading={add.isPending}
          >
            Add to host
          </Button>
        )}
        <Button
          type="button"
          variant="ghost"
          className="px-2 py-0.5 text-[11px]"
          disabled={add.isPending}
          onClick={onDone}
        >
          Cancel
        </Button>
      </div>
    </form>
  );
}
