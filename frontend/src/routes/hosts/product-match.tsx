import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useHostProducts } from "../../api/hooks/use-products";
import type { components } from "../../api/types";
import { Button, Skeleton } from "../../components";
import { DeviceModelForm } from "./device-model";
import type { DeviceChoice } from "./model-choices";
import { AnswerChoices, ConfirmButton, UserAnswer } from "./product-answer";
import { useProductAnswer } from "./use-product-answer";

function Evidence({
  match,
  action,
}: {
  match: components["schemas"]["products.SignalMatch"];
  action?: ReactNode;
}) {
  return (
    <div className="flex items-center justify-between gap-2">
      <div className="min-w-0">
        <Link
          className="text-accent hover:underline"
          to="/products"
          search={{ id: match.id }}
        >
          {match.name}
        </Link>
        <div className="text-[11px] text-text-muted">
          {match.signals.join(", ")}
        </div>
      </div>
      {action}
    </div>
  );
}

function PlatformCandidates({
  candidates,
  action,
}: {
  candidates: components["schemas"]["products.ProductRef"][];
  action: (id: string, name: string) => ReactNode;
}) {
  return (
    <div className="space-y-1">
      <p>Products on this platform</p>
      <p className="text-[11px] text-text-muted">
        The platform is shared, so the evidence cannot tell these apart.
      </p>
      {candidates.map((c) => (
        <div key={c.id} className="flex items-center justify-between gap-2">
          <div className="min-w-0">
            <Link
              className="text-accent hover:underline"
              to="/products"
              search={{ id: c.id }}
            >
              {c.name}
            </Link>
            <span className="text-[11px] text-text-muted">
              {" "}
              {c.manufacturer}
            </span>
          </div>
          {action(c.id, c.name)}
        </div>
      ))}
    </div>
  );
}

type ProductMatchProps = { hostId: string; detectedDevice?: DeviceChoice; modelHints?: string[][] };

export function ProductMatch(props: ProductMatchProps) {
  // Keyed so a typed reason or an open choice never carries to another host.
  return <HostProductMatch key={props.hostId} {...props} />;
}

function HostProductMatch({ hostId, detectedDevice, modelHints }: ProductMatchProps) {
  const { data, isLoading, isError } = useHostProducts(hostId);
  const state = useProductAnswer(hostId);
  const resolved = data?.candidates.find((m) => m.id === data.product_id);
  const others = data?.candidates.filter((m) => m !== resolved) ?? [];
  const answer = data?.user_product;
  if (state.editing && state.canSet) {
    return (
      <DeviceModelForm
        hostId={hostId}
        device={state.editing.id === detectedDevice?.id ? detectedDevice : state.editing}
        modelHints={modelHints}
        reason={answer && !state.changing ? answer.reason : state.reason}
        onDone={state.cancel}
      />
    );
  }
  // Candidates take a click until the user has answered, and again on Change.
  const open = state.canSet && (!answer || state.changing);
  const confirm = (id: string, name: string) =>
    open && answer?.product_id !== id ? (
      <ConfirmButton
        name={name}
        busy={state.cannotSave}
        onClick={() => void state.save("confirmed", id)}
      />
    ) : null;

  return (
    <section className="space-y-2 text-xs text-text-secondary">
      <h3 className="font-medium text-text-primary">Product match</h3>
      {isLoading ? (
        <Skeleton className="h-6 w-40" />
      ) : isError ? (
        <p className="text-danger">Could not load product evidence.</p>
      ) : (
        <>
          {answer && <UserAnswer answer={answer} state={state} />}
          {resolved ? (
            <Evidence
              match={resolved}
              action={
                <div className="flex flex-wrap justify-end gap-1">
                  {open && !state.changing && (
                    <Button
                      type="button"
                      variant="secondary"
                      className="px-2 py-0.5 text-[11px]"
                      disabled={state.cannotSave}
                      onClick={() => state.setEditing({ id: resolved.id, name: resolved.name })}
                    >
                      Choose model
                    </Button>
                  )}
                  {confirm(resolved.id, resolved.name)}
                  {open && !state.changing && (
                    <Button
                      type="button"
                      variant="ghost"
                      className="px-2 py-0.5 text-[11px]"
                      disabled={state.busy}
                      onClick={() => state.change()}
                    >
                      Not this
                    </Button>
                  )}
                </div>
              }
            />
          ) : (
            <p>{detectedDevice ? "No definitive catalog match" : "Product unresolved"}</p>
          )}
          {others.length > 0 && (
            <div className="space-y-1">
              <p>
                {data?.ambiguous ? "Competing candidates" : "Other candidates"}
              </p>
              {others.map((m) => (
                <Evidence key={m.id} match={m} action={confirm(m.id, m.name)} />
              ))}
            </div>
          )}
          {data && data.platforms.length > 0 && (
            <div className="space-y-1">
              <p>Platform</p>
              {data.platforms.map((m) => (
                <Evidence key={m.id} match={m} />
              ))}
            </div>
          )}
          {!resolved && data && data.platform_candidates.length > 0 && (
            <PlatformCandidates
              candidates={data.platform_candidates}
              action={confirm}
            />
          )}
          {data && open && (state.changing || !resolved) && (
            <AnswerChoices state={state} answer={answer} />
          )}
        </>
      )}
    </section>
  );
}
