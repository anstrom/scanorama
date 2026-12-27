import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useProducts } from "../../api/hooks/use-products";
import type { components } from "../../api/types";
import { Button, Skeleton } from "../../components";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { LengthError } from "../../components/length-error";
import { matchingModels } from "./model-choices";
import { MAX_REASON_LENGTH, type ProductAnswerState } from "./use-product-answer";

/** Catalog hits listed before the search has to be narrowed. */
const MAX_RESULTS = 8;

type UserProduct = components["schemas"]["products.UserProduct"];

export function ConfirmButton({
  name,
  busy,
  onClick,
}: {
  name: string;
  busy: boolean;
  onClick: () => void;
}) {
  return (
    <Button
      type="button"
      variant="secondary"
      className="px-2 py-0.5 text-[11px]"
      aria-label={`Confirm ${name}`}
      disabled={busy}
      onClick={onClick}
    >
      Confirm
    </Button>
  );
}

function AnswerText({ answer }: { answer: UserProduct }) {
  if (answer.status === "none") return <p>None of these</p>;
  if (answer.status === "unknown") return <p>Unknown</p>;
  return (
    <p>
      Confirmed:{" "}
      {answer.product_name ? (
        <>
          <Link
            className="text-accent hover:underline"
            to="/products"
            search={{ id: answer.product_id }}
          >
            {answer.product_name}
          </Link>
          <span className="text-[11px] text-text-muted">
            {" "}
            {answer.manufacturer !== answer.product_name && answer.manufacturer}
          </span>
        </>
      ) : (
        <span>{answer.product_id} (not in the catalog)</span>
      )}
    </p>
  );
}

/** The saved answer. It sits apart from the automatic match, which it never changes. */
export function UserAnswer({
  answer,
  state,
}: {
  answer: UserProduct;
  state: ProductAnswerState;
}) {
  return (
    <div
      role="group"
      aria-label="Your answer"
      className="space-y-1 rounded border border-border bg-surface-raised p-2"
    >
      <p className="text-[11px] text-text-muted">Your answer</p>
      <AnswerText answer={answer} />
      {answer.model && <p className="wrap-anywhere">Model: {answer.model}</p>}
      {answer.reason && (
        <p className="break-words text-[11px] text-text-muted">
          {answer.reason}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        {state.canSet && !state.changing && answer.product_name && (
          <Button
            type="button"
            variant="secondary"
            className="px-2 py-0.5 text-[11px]"
            disabled={state.busy}
            onClick={() => state.setEditing({ id: answer.product_id, name: answer.product_name })}
          >
            {answer.model ? "Edit model" : "Choose model"}
          </Button>
        )}
        {state.canSet && !state.changing && (
          <Button
            type="button"
            variant="ghost"
            className="px-2 py-0.5 text-[11px]"
            disabled={state.busy}
            onClick={() => state.change(answer.reason)}
          >
            Change
          </Button>
        )}
        {state.canClear && (
          <Button
            type="button"
            variant="ghost"
            className="px-2 py-0.5 text-[11px]"
            disabled={state.busy}
            onClick={() => void state.remove()}
          >
            Clear
          </Button>
        )}
      </div>
    </div>
  );
}

function CatalogPicker({ state, answer }: { state: ProductAnswerState; answer?: UserProduct }) {
  const { data, isLoading, isError } = useProducts();
  const [query, setQuery] = useState("");
  const term = query.trim().toLowerCase();
  const hits = term
    ? (data?.products ?? []).filter(
        (p) =>
          p.kind === "product" &&
          (matchingModels(p.models, term).length > 0 || [p.name, p.manufacturer, p.id, ...p.aliases].some((text) =>
            text.toLowerCase().includes(term),
          )),
      )
    : [];

  return (
    <div className="space-y-1">
      <input
        type="search"
        aria-label="Search the product catalog"
        placeholder="Search the catalog"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        className={cn(controlStyles.field, "w-full")}
      />
      {term === "" ? null : isLoading ? (
        <Skeleton className="h-6 w-40" />
      ) : isError ? (
        <p className="text-danger">Could not load the product catalog.</p>
      ) : hits.length === 0 ? (
        <p className="text-text-muted">No products match.</p>
      ) : (
        <ul aria-label="Catalog results" className="space-y-1">
          {hits.slice(0, MAX_RESULTS).map((p) => (
            <li key={p.id} className="flex items-center justify-between gap-2">
              <span className="min-w-0 break-words">
                {p.name}
                <span className="text-[11px] text-text-muted">
                  {" "}
                  {p.manufacturer !== p.name && p.manufacturer}
                </span>
              </span>
              {!!p.models?.length && (
                <Button
                  type="button"
                  variant="secondary"
                  className="px-2 py-0.5 text-[11px]"
                  disabled={state.cannotSave}
                  onClick={() => state.setEditing({ id: p.id, name: p.name })}
                >
                  Choose model
                </Button>
              )}
              <ConfirmButton
                name={p.name}
                busy={state.cannotSave}
                onClick={() => void state.save("confirmed", p.id, answer?.product_id === p.id ? answer.model : undefined)}
              />
            </li>
          ))}
        </ul>
      )}
      {hits.length > MAX_RESULTS && (
        <p className="text-[11px] text-text-muted">
          {hits.length - MAX_RESULTS} more. Narrow the search to see them.
        </p>
      )}
    </div>
  );
}

/** The answers that are not a listed candidate, and an optional reason. */
export function AnswerChoices({ state, answer }: { state: ProductAnswerState; answer?: UserProduct }) {
  return (
    <div className="space-y-1">
      <p>Which product is this?</p>
      <input
        type="text"
        aria-label="Reason (optional)"
        placeholder="Reason (optional)"
        value={state.reason}
        onChange={(e) => state.setReason(e.target.value)}
        className={cn(controlStyles.field, "w-full")}
      />
      <LengthError label="Reason" value={state.reason} max={MAX_REASON_LENGTH} />
      <CatalogPicker state={state} answer={answer} />
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          variant="secondary"
          className="px-2 py-0.5 text-[11px]"
          disabled={state.cannotSave}
          onClick={() => void state.save("none")}
        >
          None of these
        </Button>
        <Button
          type="button"
          variant="secondary"
          className="px-2 py-0.5 text-[11px]"
          disabled={state.cannotSave}
          onClick={() => void state.save("unknown")}
        >
          Don&apos;t know
        </Button>
        {state.changing && (
          <Button
            type="button"
            variant="ghost"
            className="px-2 py-0.5 text-[11px]"
            disabled={state.busy}
            onClick={state.cancel}
          >
            Cancel
          </Button>
        )}
      </div>
    </div>
  );
}
