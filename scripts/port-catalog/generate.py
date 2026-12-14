#!/usr/bin/env python3
"""Generate the port catalog migration from the IANA registry and curated.psv.

Usage:
    curl -sSfLo /tmp/iana.csv \
      https://www.iana.org/assignments/service-names-port-numbers/service-names-port-numbers.csv
    python3 scripts/port-catalog/generate.py /tmp/iana.csv > internal/db/038_port_catalog_expansion.sql

Sources (in precedence order; the first row for a port/protocol wins):
  1. Rows seeded by earlier migrations (012, 017, 028). They are kept as they are;
     curated.psv must not repeat them (the generator fails if it does), and any
     change to one is an explicit UPDATE in FOOTER.
  2. curated.psv — hand-written entries for real-world services and vendor defaults.
  3. The IANA Service Name and Transport Protocol Port Number Registry, system
     ports 1-1023 (TCP and UDP). Registered ports above 1023 are not imported
     wholesale: IANA names there often disagree with what actually listens
     (e.g. 8000 "irdmi"), which would mislabel services in banner enrichment.

Do not import nmap-services: its NPSL license is not compatible with redistribution here.
"""

import csv
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
SYSTEM_PORT_MAX = 1023
PROTOCOLS = ("tcp", "udp")

# Categories are a stable, documented vocabulary (see the Ports page help text).
CATEGORIES = {
    "camera", "container", "database", "devops", "email", "gaming", "iot", "linux",
    "media", "messaging", "monitoring", "network", "other", "printing", "proxy",
    "remote", "security", "smart-home", "storage", "transfer", "virtualization",
    "voip", "web", "windows",
}
OS_FAMILIES = {"linux", "windows", "macos", "network", "iot"}

# Keyword rules for IANA rows: first match on the service name wins.
IANA_CATEGORY_RULES = [
    (r"print|^lpd|^ipp|pdl", "printing"),
    (r"smtp|pop[23s]?$|imap|^mail|submission|lmtp|^qmtp|uucp", "email"),
    (r"^ftp|ftps?$|ftp-|^tftp|^sftp|^rsync|^nfs|^afp", "transfer"),
    (r"netbios|microsoft|^ms-|^msrpc|^epmap|^wins", "windows"),
    (r"sql|^oracle|^db2|ingres|^sybase", "database"),
    (r"ldap|kerberos|^kpasswd|^krb|^auth|ident|^radius|^tacacs|^isakmp|ipsec|^login-?sec", "security"),
    (r"^http|^www|^https|^web|gopher|^wais", "web"),
    (r"telnet|^ssh|^login$|^shell$|^exec$|^rlogin|^rsh|^rexec|^x11|^vnc|^xdmcp", "remote"),
    (r"nntp|^news|^irc|^talk|^ntalk|^chat|^xmpp|^sip", "messaging"),
    (r"snmp|syslog|^ntp|^time|^daytime|^netstat|^systat|^sgmp|^cmip", "monitoring"),
    (r"domain|^dns|bootp|dhcp|^bgp|^rip|^igmp|^rap|^router|^ospf|^svrloc|^ldp|^mdns", "network"),
]


def sql_str(s):
    return "'" + s.replace("'", "''") + "'"


def sql_array(families):
    return "'{" + ",".join(families) + "}'"


def iana_category(name):
    for pattern, cat in IANA_CATEGORY_RULES:
        if re.search(pattern, name):
            return cat
    return "other"


def load_curated():
    rows = []
    seen = set()
    path = os.path.join(HERE, "curated.psv")
    with open(path, encoding="utf-8") as f:
        for lineno, line in enumerate(f, 1):
            line = line.rstrip("\n")
            if not line or line.startswith("#"):
                continue
            parts = line.split("|")
            if len(parts) != 7:
                sys.exit(f"curated.psv:{lineno}: want 7 fields, got {len(parts)}")
            port, proto, service, cat, oses, std, desc = parts
            key = (int(port), proto)
            if key in seen:
                sys.exit(f"curated.psv:{lineno}: duplicate {port}/{proto}")
            if proto not in PROTOCOLS or cat not in CATEGORIES or std not in ("y", "n"):
                sys.exit(f"curated.psv:{lineno}: bad protocol/category/standard")
            families = oses.split() if oses else []
            if not set(families) <= OS_FAMILIES:
                sys.exit(f"curated.psv:{lineno}: unknown os family in {oses!r}")
            seen.add(key)
            rows.append((key[0], proto, service, desc, cat, families, std == "y"))
    return rows


SEED_MIGRATIONS = ("012_port_definitions.sql", "017_port_definitions_expanded.sql", "028_port_expansion.sql")
SEED_ROW = re.compile(r"^\s*\((\d+),\s*'(tcp|udp)'", re.MULTILINE)


def load_seeded_keys():
    """Port/protocol pairs seeded by earlier migrations; they keep their rows."""
    db_dir = os.path.join(HERE, "..", "..", "internal", "db")
    keys = set()
    for name in SEED_MIGRATIONS:
        with open(os.path.join(db_dir, name), encoding="utf-8") as f:
            keys.update((int(p), proto) for p, proto in SEED_ROW.findall(f.read()))
    return keys


def load_iana(path, taken):
    rows = []
    with open(path, encoding="utf-8") as f:
        for r in csv.DictReader(f):
            name = r["Service Name"].strip()
            port = r["Port Number"].strip()
            proto = r["Transport Protocol"].strip()
            if not name or not port.isdigit() or proto not in PROTOCOLS:
                continue
            p = int(port)
            if not 1 <= p <= SYSTEM_PORT_MAX or (p, proto) in taken:
                continue
            taken.add((p, proto))  # IANA lists aliases after the primary name; keep the first.
            desc = " ".join(r["Description"].split()) or name
            rows.append((p, proto, name.lower(), desc, iana_category(name.lower()), [], True))
    return rows


def emit(rows, out):
    out.write("INSERT INTO port_definitions (port, protocol, service, description, category, "
              "os_families, is_standard) VALUES\n")
    lines = [
        f"({p}, {sql_str(proto)}, {sql_str(svc)}, {sql_str(desc)}, {sql_str(cat)}, "
        f"{sql_array(fams)}, {'true' if std else 'false'})"
        for p, proto, svc, desc, cat, fams, std in rows
    ]
    out.write(",\n".join(lines))
    out.write("\nON CONFLICT (port, protocol) DO NOTHING;\n")


HEADER = """\
-- Migration 038: comprehensive port catalog.
--
-- GENERATED by scripts/port-catalog/generate.py — edit curated.psv and regenerate.
--
-- Grows port_definitions from ~200 hand-picked rows to roughly 2,000:
--   * hand-curated entries for real-world services (smart home, cameras,
--     printers, media servers, NAS, Kubernetes, exporters, ...)
--   * every IANA system port (1-1023, TCP and UDP) from the IANA Service Name
--     and Transport Protocol Port Number Registry.
--
-- Rows from earlier migrations are left untouched (ON CONFLICT DO NOTHING), so
-- the migration is idempotent and safe to re-run.
--
-- Categories added: camera, gaming, media, other, printing, smart-home, voip.
-- os_families is set only on curated Windows and macOS rows; IANA rows and new
-- Linux service ports stay untagged so smart-scan OS port selection keeps the
-- Linux ports it had before.

CREATE INDEX IF NOT EXISTS idx_port_definitions_category ON port_definitions (category);

"""

FOOTER = """
-- 8123/tcp: Home Assistant is far more common on home and lab networks than
-- ClickHouse's HTTP interface, which migration 028 seeded here. Its {linux}
-- tag stays: Home Assistant runs on Linux hosts too.
UPDATE port_definitions
   SET service = 'home-assistant',
       description = 'Home Assistant web UI and API (also ClickHouse HTTP)',
       category = 'smart-home'
 WHERE port = 8123 AND protocol = 'tcp' AND service = 'clickhouse-http';

-- 9100/tcp is both Prometheus node_exporter and HP JetDirect raw printing.
UPDATE port_definitions
   SET description = 'Prometheus node_exporter (also HP JetDirect / raw printing)'
 WHERE port = 9100 AND protocol = 'tcp' AND description = 'Prometheus Node Exporter';
"""


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    curated = load_curated()
    seeded = load_seeded_keys()
    overlap = sorted(f"{p}/{proto}" for p, proto, *_ in curated if (p, proto) in seeded)
    if overlap:
        sys.exit("curated.psv rows already seeded by an earlier migration would be ignored "
                 "(ON CONFLICT DO NOTHING); remove them or change the row with an UPDATE in FOOTER: "
                 + ", ".join(overlap))
    taken = {(p, proto) for p, proto, *_ in curated} | seeded
    iana = load_iana(sys.argv[1], taken)
    out = sys.stdout
    out.write(HEADER)
    out.write("-- ── Curated entries ──────────────────────────────────────────────────────────\n")
    emit(sorted(curated), out)
    out.write("\n-- ── IANA system ports (1-1023) ───────────────────────────────────────────────\n")
    emit(sorted(iana), out)
    out.write(FOOTER)
    print(f"curated={len(curated)} iana={len(iana)}", file=sys.stderr)


if __name__ == "__main__":
    main()
