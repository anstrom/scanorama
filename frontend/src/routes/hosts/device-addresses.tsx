import { useState, type KeyboardEvent } from "react";
import { Link } from "@tanstack/react-router";
import { useDeviceEdit, type DeviceEdit } from "../../api/hooks/use-device-edit";
import { useHosts } from "../../api/hooks/use-hosts";
import { getErrorMessage } from "../../api/errors";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { joinable } from "./identity";
import type { HostResponse } from "./types";

export function AddressList({ host }: { host: HostResponse }) {
  if (!host.addresses?.length) return <span title={host.ip_address} className="truncate">{host.ip_address ?? "—"}</span>;
  return <span className="flex flex-col font-mono">
    {host.addresses.map((a) => <span key={a.id}>{a.ip_address}</span>)}
  </span>;
}

/** Closes a form in the host panel on Escape. The panel then keeps the key from closing it too. */
function onEscape(close: () => void) {
  return (e: KeyboardEvent) => {
    if (e.key !== "Escape" || e.defaultPrevented || e.nativeEvent.isComposing) return;
    e.preventDefault();
    close();
  };
}

export function ConfirmEdit({ edit, address, close, done }: {
  edit: DeviceEdit;
  /** The address to join, where the question doesn't stand beside it. */
  address?: string;
  close: () => void;
  done?: () => void;
}) {
  const save = useDeviceEdit();
  const { toast } = useToast();
  const joining = "ids" in edit;
  const question = joining ? `Join ${address ? `${address} with this address` : "these addresses"} as one device? Each keeps its history and settings.`
    : edit.all ? "Separate all addresses on this device?" : "Separate this address from the device?";
  return (
    <div tabIndex={-1} onKeyDown={onEscape(() => { if (!save.isPending) close(); })}
      className="flex flex-wrap items-center gap-2 text-xs text-text-secondary outline-none">
      <p>{question}</p>
      {!joining && <p>{edit.all
        ? "Scanorama won't join these addresses automatically again, but you can join them at any time."
        : "Scanorama won't join this address automatically again, but you can join it at any time."}</p>}
      <Button size="sm" loading={save.isPending} onClick={() => save.mutate(edit, {
        onSuccess: () => {
          toast.success(joining ? "Addresses joined." : "Addresses separated.");
          close();
          done?.();
        },
      })}>{joining ? "Confirm join" : "Confirm separation"}</Button>
      <Button autoFocus size="sm" variant="ghost" disabled={save.isPending} onClick={close}>Cancel</Button>
      {save.isError && <p role="alert" className="text-danger">{getErrorMessage(save.error, "Could not update addresses.")}</p>}
    </div>
  );
}

export function DeviceAction({ edit, done }: { edit: DeviceEdit; done?: () => void }) {
  // False once the question was closed: its button then takes the focus back.
  const [review, setReview] = useState<boolean>();
  return review
    ? <ConfirmEdit edit={edit} close={() => setReview(false)} done={done} />
    : <Button autoFocus={review === false} variant="secondary" size="sm" onClick={() => setReview(true)}>
        {"ids" in edit ? "Join" : edit.all ? "Separate all" : "Separate"}
      </Button>;
}

function JoinPicker({ host, close }: { host: HostResponse; close: () => void }) {
  const [search, setSearch] = useState("");
  const query = search.trim();
  const { data, isLoading, isError } = useHosts({ search: query, enabled: !!query, page_size: 10 });
  const current = new Set([host.id, ...(host.addresses ?? []).map((a) => a.id)]);
  const choices = data?.data?.filter((row) => joinable(row) && !current.has(row.id)) ?? [];
  return (
    <div tabIndex={-1} onKeyDown={onEscape(close)} className="space-y-2 text-xs outline-none">
      <div className="flex items-center gap-2">
        <input autoFocus type="search" aria-label="Find another address" placeholder="Search by address or name"
          className="w-full rounded border border-border bg-surface px-2 py-1.5 text-text-primary"
          value={search} onChange={(e) => setSearch(e.target.value)} />
        <Button variant="ghost" size="sm" onClick={close}>Cancel</Button>
      </div>
      {query && (isLoading ? <p>Searching…</p> : isError ? <p role="alert">Could not search hosts.</p>
        : !choices.length ? <p>No other addresses found.</p> : choices.map((row) => (
          <div key={row.id} className="flex flex-wrap items-center justify-between gap-2">
            <AddressList host={row} />
            {row.display_name_source !== "ip" && <span className="truncate">{row.display_name}</span>}
            <DeviceAction edit={{ ids: [host.id!, row.id!] }} done={close} />
          </div>
        )))}
    </div>
  );
}

export function DeviceAddresses({ host, canEdit }: { host: HostResponse; canEdit: boolean }) {
  // False once the box was closed: its button then takes the focus back.
  const [joining, setJoining] = useState<boolean>();
  const members = host.addresses ?? [];
  if (!members.length && !(canEdit && joinable(host))) return null;
  return (
    <section aria-label="Device addresses" className="space-y-2 border-b border-border py-3 text-xs text-text-secondary">
      <div className="flex items-center gap-2">
        <h3 className="mr-auto font-medium text-text-primary">Addresses</h3>
        {canEdit && !joining && <Button autoFocus={joining === false} variant="secondary" size="sm" onClick={() => setJoining(true)}>Join</Button>}
        {canEdit && members.length > 2 && <DeviceAction edit={{ id: host.id!, all: true }} />}
      </div>
      {joining && <JoinPicker host={host} close={() => setJoining(false)} />}
      {members.map((a) => (
        <div key={a.id} className="flex items-center justify-between gap-3">
          <div className="min-w-0">
            {a.id === host.id ? <span className="font-mono text-text-primary">{a.ip_address}</span>
              : <Link to="/hosts" search={{ hostId: a.id }} className="font-mono text-accent hover:underline">{a.ip_address}</Link>}
            <span className="ml-2">{a.status}</span>
            {a.ports && <p className="wrap-anywhere">{a.ports.map((p) =>
              [p.port + "/" + p.protocol, p.service].filter(Boolean).join(" ")).join(" · ") || "No open ports recorded"}</p>}
          </div>
          {canEdit && <DeviceAction edit={{ id: a.id, all: false }} />}
        </div>
      ))}
      {!!members.length && <p>Notes, settings and scans below belong to {host.ip_address}.</p>}
    </section>
  );
}
