import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ChevronDown, ChevronRight, TriangleAlert } from "lucide-react";
import { useAddressReviews } from "../api/hooks/use-devices";
import type { components } from "../api/types";
import { PaginationBar, Skeleton } from "../components";

type Device = components["schemas"]["db.DeviceSummary"];
type Review = components["schemas"]["db.AddressReview"];

function ReviewGroup({
  review,
  names,
}: {
  review: Review;
  names: Map<string, string>;
}) {
  const records = review.records ?? [];
  return (
    <li className="rounded border border-border bg-surface px-3 py-2 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <span className="font-mono text-text-primary">{review.ip_address}</span>
        <span className="text-xs text-text-muted">
          {records.length > 1
            ? `${records.length} current records share this IP`
            : "One record has a shortened prefix"}
        </span>
      </div>
      <ul className="mt-1 divide-y divide-border">
        {records.map(({ host_id, stored_ip, device_id }) => (
          <li
            key={host_id}
            className="grid gap-x-4 gap-y-1 py-1.5 text-xs sm:grid-cols-2"
          >
            {host_id ? (
              <Link
                to="/hosts"
                search={{ hostId: host_id }}
                className="font-mono text-accent hover:underline"
              >
                {stored_ip || host_id}
              </Link>
            ) : (
              <span>{stored_ip}</span>
            )}
            {device_id ? (
              <Link
                to="/devices/$id"
                params={{ id: device_id }}
                className="text-accent hover:underline"
              >
                <bdi>{names.get(device_id) || device_id}</bdi>
              </Link>
            ) : (
              <span className="text-text-muted">Unassigned</span>
            )}
          </li>
        ))}
      </ul>
    </li>
  );
}

export function AddressPrefixReviews({ devices }: { devices?: Device[] }) {
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState(false);
  const { data, isLoading, isError, refetch } = useAddressReviews(page);

  if (isLoading) return <Skeleton className="h-10 w-full" />;
  if (isError)
    return (
      <p role="alert" className="text-sm text-danger">
        Could not check IP address prefixes.{" "}
        <button
          type="button"
          onClick={() => void refetch()}
          className="text-accent hover:underline"
        >
          Retry
        </button>
      </p>
    );
  const rows = data?.data ?? [];
  if (!rows.length && (page === 1 || data?.pagination?.total_items === 0))
    return null;
  const total = data?.pagination?.total_items ?? rows.length;
  const pages = data?.pagination?.total_pages ?? 0;
  const names = new Map<string, string>();
  if (open) {
    for (const device of devices ?? []) {
      if (device.id && device.name?.trim())
        names.set(device.id, device.name.trim());
    }
  }
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <section
      aria-label="IP address prefix review"
      className="rounded-lg border border-warning/30 bg-warning/5 text-sm text-text-secondary"
    >
      <button
        type="button"
        className="flex w-full items-center gap-2 p-3 text-left font-medium text-text-primary"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <TriangleAlert
          className="h-4 w-4 shrink-0 text-warning"
          aria-hidden="true"
        />
        {!rows.length
          ? "IP address review list changed"
          : total === 1
            ? "1 IP address needs prefix review"
            : `${total} IP addresses need prefix review`}
        <Chevron className="ml-auto h-4 w-4 shrink-0" aria-hidden="true" />
      </button>
      {open && (
        <div className="space-y-3 px-3 pb-3">
          {rows.length ? (
            <>
              <p>
                Discovery and MAC enrichment skip new reports for these IPs.
                Open a stored address to check its history and device link
                before deciding who owns it.
              </p>
              <ul className="space-y-2">
                {rows.map((review) => (
                  <ReviewGroup
                    key={review.ip_address}
                    review={review}
                    names={names}
                  />
                ))}
              </ul>
              {pages > 1 && (
                <PaginationBar
                  page={page}
                  totalPages={pages}
                  onPrev={() => setPage(page - 1)}
                  onNext={() => setPage(page + 1)}
                />
              )}
            </>
          ) : (
            <button
              type="button"
              className="text-accent hover:underline"
              onClick={() => setPage(1)}
            >
              Return to first page
            </button>
          )}
        </div>
      )}
    </section>
  );
}
