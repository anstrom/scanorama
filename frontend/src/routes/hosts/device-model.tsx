import { useId, useState } from "react";
import { getErrorMessage } from "../../api/errors";
import { useHostProducts, useProducts, useSetHostProduct } from "../../api/hooks/use-products";
import { Button, Skeleton } from "../../components";
import { LengthError } from "../../components/length-error";
import { useToast } from "../../components/toast-provider";
import { controlStyles } from "../../lib/table-styles";
import { cn, overLimit } from "../../lib/utils";
import { matchingModels, detectionSourceLabel, prioritizeModels, type DeviceChoice } from "./model-choices";

const MODEL_LIMIT = 120;

/** Load the saved answer before editing so model changes preserve its reason. */
export function DeviceModelForm({
  hostId, device, reason, modelHints = [], onDone,
}: {
  hostId: string;
  device: DeviceChoice;
  reason?: string;
  modelHints?: string[][];
  onDone: () => void;
}) {
  const { data, isError, isFetching } = useHostProducts(hostId);
  const catalog = useProducts();
  const choices = catalog.data?.products.find((p) => p.id === device.id)?.models;
  const { toast } = useToast();
  const save = useSetHostProduct();
  const detectedId = useId();
  const [draft, setDraft] = useState<string>();
  const previous = data?.user_product;
  const same = previous?.product_id === device.id;
  const unavailable = same && previous.product_name === "";
  const existing = same ? previous.model : undefined;
  const detected = existing ? undefined : detectionSourceLabel(device.detectionSource);
  const inferred = detected ? device.model : undefined;
  const value = draft ?? existing ?? inferred ?? "";
  const query = draft === undefined ? inferred : choices?.includes(draft) ? "" : draft;
  const matching = matchingModels(choices, query ?? "");
  const models = existing || inferred ? matching : prioritizeModels(matching, modelHints, device.name);
  const note = reason === undefined ? (same ? previous.reason : undefined) : reason.trim() || undefined;
  const clearing = !!existing && !value.trim();

  async function submit() {
    if (!data || isError || unavailable || isFetching || save.isPending || overLimit(value, MODEL_LIMIT)) return;
    if (!value.trim() && !clearing) return;
    try {
      await save.mutateAsync({
        hostId,
        answer: {
          status: "confirmed",
          product_id: device.id,
          model: value.trim() || undefined,
          reason: note,
        },
      });
      toast.success(clearing ? "Model cleared." : "Model saved.");
      onDone();
    } catch (error) {
      toast.error(getErrorMessage(error, "Failed to save the model."));
    }
  }

  return (
    <form
      aria-label="Device model"
      className="space-y-2 rounded border border-border bg-surface-raised/40 p-2"
      onSubmit={(event) => { event.preventDefault(); void submit(); }}
    >
      <p className="break-words font-medium text-text-primary">{device.name}</p>
      {detected && !inferred && <p className="text-text-muted">{detected}</p>}
      {isError ? (
        <p className="text-danger">Could not load the saved product.</p>
      ) : unavailable ? (
        <p className="text-warning">
          This device is no longer in the catalog. Cancel and open Device product match to change or clear the saved answer.
        </p>
      ) : !data ? (
        <Skeleton className="h-6 w-full" />
      ) : (
        <>
          {previous && !same && (
            <p className="text-warning">
              Saving replaces the current device answer{previous.product_name ? ` for ${previous.product_name}` : ""}.
            </p>
          )}
          <label className="block space-y-1">
            <span>Model</span>
            <input
              autoFocus
              autoComplete="off"
              aria-describedby={inferred ? detectedId : undefined}
              value={value}
              onChange={(event) => setDraft(event.target.value)}
              disabled={save.isPending}
              placeholder={models.length ? "Choose a model or type another" : "Enter the device model"}
              className={cn(controlStyles.field, "w-full")}
            />
          </label>
          {inferred && <p id={detectedId} className="text-text-muted">{inferred} · {detected}</p>}
          <LengthError label="Model" value={value} max={MODEL_LIMIT} />
          {catalog.isLoading && <p role="status">Loading model suggestions…</p>}
          {catalog.isError && (
            <p role="status" className="text-warning">
              Could not load model suggestions. Type a model or{" "}
              <button
                type="button"
                className="underline"
                disabled={catalog.isFetching}
                onClick={() => void catalog.refetch()}
              >
                retry
              </button>.
            </p>
          )}
          {models.length > 0 && (
            <ul aria-label="Suggested models" className="max-h-36 overflow-y-auto">
              {models.map((model) => (
                <li key={model}>
                  <button
                    type="button"
                    aria-pressed={model === value}
                    disabled={save.isPending}
                    onClick={() => setDraft(model)}
                    className="w-full rounded px-2 py-1.5 text-left hover:bg-surface-raised aria-pressed:text-accent"
                  >
                    {model}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      <div className="flex flex-wrap gap-2">
        {data && !isError && !unavailable && (
          <Button type="submit" loading={save.isPending}
            disabled={isFetching || (!value.trim() && !clearing) || overLimit(value, MODEL_LIMIT)}>
            {clearing ? "Clear model" : "Save model"}
          </Button>
        )}
        <Button type="button" variant="ghost" disabled={save.isPending} onClick={onDone}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
