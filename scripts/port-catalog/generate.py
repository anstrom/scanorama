#!/usr/bin/env python3
"""Generate the port catalog migration from the IANA registry and curated.psv.

Usage:
    curl -sSfLo /tmp/iana.csv \
      https://www.iana.org/assignments/service-names-port-numbers/service-names-port-numbers.csv
    python3 scripts/port-catalog/generate.py /tmp/iana.csv > /tmp/catalog-additions.sql

Review the output and put new rows in the next numbered migration. The baseline
keeps its existing rows. Use an explicit UPDATE to change an existing definition.
Curated entries take precedence over IANA system ports (1-1023, TCP and UDP).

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


SEED_ROW = re.compile(r"^\('(\d+)', '(tcp|udp)'", re.MULTILINE)


def load_seeded_keys():
    """Read the port definitions already shipped in the release baseline."""
    path = os.path.join(HERE, "..", "..", "internal", "db", "migrations", "001_baseline.sql")
    with open(path, encoding="utf-8") as f:
        keys = {(int(p), proto) for p, proto in SEED_ROW.findall(f.read())}
    if not keys:
        sys.exit("no port definitions found in the baseline")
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
    if not rows:
        return
    out.write("INSERT INTO port_definitions (port, protocol, service, description, category, "
              "os_families, is_standard) VALUES\n")
    lines = [
        f"({p}, {sql_str(proto)}, {sql_str(svc)}, {sql_str(desc)}, {sql_str(cat)}, "
        f"{sql_array(fams)}, {'true' if std else 'false'})"
        for p, proto, svc, desc, cat, fams, std in rows
    ]
    out.write(",\n".join(lines))
    out.write("\nON CONFLICT (port, protocol) DO NOTHING;\n")


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    seeded = load_seeded_keys()
    curated = [row for row in load_curated() if row[:2] not in seeded]
    taken = {(p, proto) for p, proto, *_ in curated} | seeded
    iana = load_iana(sys.argv[1], taken)
    out = sys.stdout
    out.write("-- ── Curated entries ──────────────────────────────────────────────────────────\n")
    emit(sorted(curated), out)
    out.write("\n-- ── IANA system ports (1-1023) ───────────────────────────────────────────────\n")
    emit(sorted(iana), out)
    print(f"curated={len(curated)} iana={len(iana)}", file=sys.stderr)


if __name__ == "__main__":
    main()
