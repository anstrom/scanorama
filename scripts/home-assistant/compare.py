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

CATALOG = Path(__file__).resolve().parents[2] / "internal/productrules/device.yaml"
HINTS = CATALOG.parents[1] / "identity/assets/device_hints.yaml"
# The attribution shipped with the catalog is the single source of the pin.
NOTICE = CATALOG.with_name("LICENSE.home-assistant")
pin = re.search(r"/blob/([0-9a-f]{40})/homeassistant/generated/zeroconf\.py", NOTICE.read_text(encoding="utf-8"))
if not pin:
    raise SystemExit(f"Missing Home Assistant commit in {NOTICE}")
COMMIT = pin.group(1)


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


def missing(sources, catalog, hints=()):
    services = assignment(sources["zeroconf"], "ZEROCONF")
    mdns = {}
    for name, matches in services.items():
        service = name.lower().removesuffix(".local.")
        if service not in catalog["mdns"] and service not in catalog.get("mdns_hints", {}):
            mdns.setdefault(service, []).extend(matches)

    # A hostname alone cannot cover a conjunction. Only subtract exact
    # pairs. Report possible overlaps with stricter label patterns separately.
    exact = set()
    patterns_by_mac = {}
    for hint in hints:
        for prefix in hint.get("mac_prefixes", []):
            mac = prefix + "*"
            if "name" in hint:
                exact.add((hint["name"].lower(), mac))
            else:
                patterns_by_mac.setdefault(mac, []).append(hint["pattern"])
    pairs, overlap, suggestions = [], [], []
    patterns = {row["pattern"] for row in catalog["hostname"]}
    for row in assignment(sources["dhcp"], "DHCP"):
        if not row.get("hostname"):
            continue
        if row.get("macaddress"):
            name, mac = row["hostname"].lower(), row["macaddress"].lower()
            if (name, mac) in exact:
                continue
            if re.fullmatch(r"[a-z0-9_-]+\*", name) and any(
                p.startswith("^" + name[:-1]) for p in patterns_by_mac.get(mac, ())
            ):
                overlap.append(row)
            else:
                pairs.append(row)
        elif not covered(row["hostname"].lower(), patterns):
            suggestions.append(row)
    return {
        "mdns": mdns,
        "hostname_mac": pairs,
        "hostname_mac_overlap": overlap,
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
    hints = yaml.safe_load(HINTS.read_text(encoding="utf-8"))
    report = missing(sources, yaml.safe_load(CATALOG.read_text(encoding="utf-8")), hints["name_hints"])
    print(json.dumps({"commit": COMMIT, **report}, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
