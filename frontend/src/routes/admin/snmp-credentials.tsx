import { Link } from "@tanstack/react-router";
import { useSNMPCredentialWarnings } from "../../api/hooks/use-system";

/** The stored SNMP credentials that can't be read, and how to replace them. */
export function SNMPCredentialWarnings() {
  const { data, isError } = useSNMPCredentialWarnings();
  if (!data?.length && !isError) return null;

  return (
    <section role="alert" className="rounded-lg border border-danger/30 bg-danger/10 p-4 text-xs">
      <h2 className="font-semibold text-danger">SNMP credentials</h2>
      {isError && <p>Could not check stored SNMP credentials.</p>}
      {data?.map((c) => (
        <p key={c.id} className="mt-1 break-words">
          {c.network_id ?? "Global"} ({c.version}) — {c.credential_error}
        </p>
      ))}
      {!!data?.length && (
        <p className="mt-2">
          If credentials remain unreadable after configuring the key, replace them with{" "}
          <code>PUT /api/v1/admin/snmp/credentials</code> using the same network and version.
        </p>
      )}
    </section>
  );
}

/** One line for the other sections, leading to the details on Status. */
export function SNMPCredentialNotice() {
  const { data, isError } = useSNMPCredentialWarnings();
  const count = data?.length ?? 0;
  if (!count && !isError) return null;

  return (
    <p className="rounded-lg border border-danger/30 bg-danger/10 px-4 py-2 text-xs text-text-primary">
      {count === 0
        ? "Could not check stored SNMP credentials."
        : `${count} stored SNMP credential${count === 1 ? "" : "s"} can't be read.`}{" "}
      <Link to="/admin" className="text-accent underline">
        See Status
      </Link>
    </p>
  );
}
