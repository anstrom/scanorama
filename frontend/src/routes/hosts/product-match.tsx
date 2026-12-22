import { Link } from "@tanstack/react-router";
import { useHostProducts } from "../../api/hooks/use-products";
import type { components } from "../../api/types";
import { Skeleton } from "../../components";

function Evidence({
  match,
}: {
  match: components["schemas"]["products.SignalMatch"];
}) {
  return (
    <div>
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
  );
}

function PlatformCandidates({
  candidates,
}: {
  candidates: components["schemas"]["products.ProductRef"][];
}) {
  return (
    <div className="space-y-1">
      <p>Products on this platform</p>
      <p className="text-[11px] text-text-muted">
        The platform is shared, so the evidence cannot tell these apart.
      </p>
      {candidates.map((c) => (
        <div key={c.id}>
          <Link
            className="text-accent hover:underline"
            to="/products"
            search={{ id: c.id }}
          >
            {c.name}
          </Link>
          <span className="text-[11px] text-text-muted"> {c.manufacturer}</span>
        </div>
      ))}
    </div>
  );
}

export function ProductMatch({ hostId }: { hostId: string }) {
  const { data, isLoading, isError } = useHostProducts(hostId);
  const resolved = data?.candidates.find((m) => m.id === data.product_id);
  const others = data?.candidates.filter((m) => m !== resolved) ?? [];

  return (
    <section className="space-y-2 text-xs text-text-secondary">
      <h3 className="font-medium text-text-primary">Product match</h3>
      {isLoading ? (
        <Skeleton className="h-6 w-40" />
      ) : isError ? (
        <p className="text-danger">Could not load product evidence.</p>
      ) : (
        <>
          {resolved ? <Evidence match={resolved} /> : <p>Product unresolved</p>}
          {others.length > 0 && (
            <div className="space-y-1">
              <p>
                {data?.ambiguous ? "Competing candidates" : "Other candidates"}
              </p>
              {others.map((m) => (
                <Evidence key={m.id} match={m} />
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
            <PlatformCandidates candidates={data.platform_candidates} />
          )}
        </>
      )}
    </section>
  );
}
