#!/usr/bin/env python3
"""Print review candidates, never rules. Requires Python 3.10+ and PyYAML.

    python3 scripts/home-assistant/compare.py DIRECTORY
    python3 -B -m unittest discover -s scripts/home-assistant

See internal/productrules/README.md for how to fetch the pinned files.
"""

import argparse
import ast
import json
from pathlib import Path
import re

import yaml

COMMIT = "68d39055ca6a8875d727f7a27bfdc6a856778362"
CATALOG = Path(__file__).resolve().parents[2] / "internal/productrules/device.yaml"


def assignment(source, name):
    """Read one top-level literal, ignoring imports, annotations and other statements."""
    values = []
    for node in ast.parse(source).body:
        if isinstance(node, ast.AnnAssign):
            target = node.target
        elif isinstance(node, ast.Assign) and len(node.targets) == 1:
            target = node.targets[0]
        else:
            continue
        if isinstance(target, ast.Name) and target.id == name:
            values.append(ast.literal_eval(node.value))
    if len(values) != 1:
        raise ValueError(f"expected one {name} assignment")
    return values[0]


def covered(hostname, patterns):
    # Only subtract simple, provable matches. HA uses globs and Scanorama
    # uses Go regular expressions. Complex overlaps still need review.
    if not re.fullmatch(r"[a-z0-9-]+\*?", hostname):
        return False
    prefix = hostname.removesuffix("*")
    return any(p in (prefix, "^" + prefix, "^" + prefix + ".*$") for p in patterns)


def missing(sources, catalog):
    services = assignment(sources["zeroconf"], "ZEROCONF")
    mdns = {}
    for name, matches in services.items():
        service = name.lower().removesuffix(".local.")
        if service not in catalog["mdns"]:
            mdns.setdefault(service, []).extend(matches)

    # The catalog has neither combined DHCP predicates nor SSDP predicates.
    # A hostname match alone cannot cover a conjunction. Skip MAC-only rows.
    pairs, suggestions = [], []
    patterns = {row["pattern"] for row in catalog["hostname"]}
    for row in assignment(sources["dhcp"], "DHCP"):
        if not row.get("hostname"):
            continue
        if row.get("macaddress"):
            pairs.append(row)
        elif not covered(row["hostname"].lower(), patterns):
            suggestions.append(row)
    return {
        "mdns": mdns,
        "hostname_mac": pairs,
        "hostname_suggestions": suggestions,
        "ssdp": assignment(sources["ssdp"], "SSDP"),
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description="Compare local Home Assistant discovery data with Scanorama.")
    parser.add_argument("--commit", action="version", version=COMMIT, help="print the pinned Home Assistant commit")
    parser.add_argument("directory", type=Path, help="directory containing dhcp.py, zeroconf.py and ssdp.py")
    args = parser.parse_args(argv)
    try:
        sources = {
            name: (args.directory / f"{name}.py").read_text(encoding="utf-8")
            for name in ("dhcp", "zeroconf", "ssdp")
        }
    except OSError as error:
        parser.error(f"cannot read {error.filename}: {error.strerror}")
    report = missing(sources, yaml.safe_load(CATALOG.read_text(encoding="utf-8")))
    print(json.dumps({"commit": COMMIT, **report}, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
