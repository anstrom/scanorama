import type { components } from "../../api/types";

type Evidence = components["schemas"]["db.HostIdentityEvidence"];

const labels = {
  mac: "MAC address",
  name: "name",
  ssh_key: "SSH key fingerprint",
  certificate_metadata: "certificate metadata",
};

function Values({ values }: { values?: string[] }) {
  return values?.map((value) => (
    <bdi key={value} className="block font-mono text-text-primary">{value}</bdi>
  ));
}

function Difference({ evidence, address }: { evidence: Evidence; address?: string }) {
  const { kind, values, other_values } = evidence;
  if (!values?.length || !other_values?.length) return null;
  return (
    <div className="border-t border-border/60 pt-2">
      <p className="font-medium first-letter:uppercase">{kind && labels[kind]} differs</p>
      <dl className="mt-1 grid grid-cols-2 gap-x-3">
        <div>
          <dt className="text-text-muted">This host</dt>
          <dd><Values values={values} /></dd>
        </div>
        <div>
          <dt className="text-text-muted">{address ?? "Other host"}</dt>
          <dd><Values values={other_values} /></dd>
        </div>
      </dl>
    </div>
  );
}

// IdentityEvidence lists what two hosts share and where they differ. In a
// difference, values belong to the host on screen and other_values to the
// host at otherAddress.
export function IdentityEvidence({ shared, differences, otherAddress }: {
  shared?: Evidence[];
  differences?: Evidence[];
  otherAddress?: string;
}) {
  return (
    <>
      <dl className="space-y-1">
        {shared?.map(({ kind, values }) => (
          <div key={kind}>
            <dt className="text-text-muted">Shared {kind && labels[kind]}</dt>
            <dd><Values values={values} /></dd>
          </div>
        ))}
      </dl>
      {differences?.map((evidence) => (
        <Difference key={evidence.kind} evidence={evidence} address={otherAddress} />
      ))}
    </>
  );
}

// Device names are not unique. Keep the full ID available without linking
// to a device that may no longer exist.
export function DeviceLabel({ id, name }: { id?: string; name?: string }) {
  return (
    <>
      <bdi className="text-text-primary">{name || id}</bdi>
      {name && id && name !== id && (
        <span title={id} className="ml-2 font-mono text-text-muted">{id.slice(0, 8)}</span>
      )}
    </>
  );
}

export function Owner({ id, name }: { id?: string; name?: string }) {
  if (!id) return <span className="text-text-muted">no device</span>;
  return <>device <DeviceLabel id={id} name={name} /></>;
}
