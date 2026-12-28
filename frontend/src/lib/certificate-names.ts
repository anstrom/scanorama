// DNS SANs are stored in certificate order. Keep the first spelling for
// display and only show the legacy CN separately if it adds a name.
export function certificateNames(cert: { sans?: string[]; subject_cn?: string }) {
  const names = new Set<string>();
  function distinct(name: string) {
    const key = name.toLowerCase().replace(/\.$/, "");
    if (!key || names.has(key)) return false;
    names.add(key);
    return true;
  }
  const sans = (cert.sans ?? []).map((name) => name.trim()).filter(distinct);
  const cn = cert.subject_cn?.trim();
  return { sans, cn: cn && distinct(cn) ? cn : undefined };
}
