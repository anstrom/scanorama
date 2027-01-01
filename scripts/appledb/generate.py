#!/usr/bin/env python3
"""Generate Mac and HomePod products from a reviewed AppleDB snapshot."""

import argparse
from datetime import date
import json
from pathlib import Path
import re
import sys
import tarfile

import upstream

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
import modelcodes

ROOT = HERE.parents[1]
ASSETS = Path("internal/identity/assets")
HARDWARE = ASSETS / "catalog/hardware"
RULES = ASSETS / "model-codes-appledb.yaml"
LICENSE = Path("internal/productrules/LICENSE.appledb")
GENERATED = modelcodes.marker("appledb")
ID = re.compile(r"apple-[a-z0-9]+(?:-[a-z0-9]+)*")
VENDORS = ["Apple, Inc.", "Apple Inc.", "Apple Inc", "Apple Computer, Inc."]
MAC = "apple-mac"
HOMEPOD = "apple-homepod"
PATTERNS = {MAC: upstream.MAC_CODE, HOMEPOD: upstream.HOMEPOD_CODE}
YEAR = re.compile(r"(?:(?:Early|Mid|Late|Jan|Nov) )?((?:19|20)[0-9]{2})")


def name_parts(name, kind):
    name = name.removesuffix(" (China Mainland)")
    name = re.sub(r"^(MacBook Pro) ([0-9]+-inch) \(([^()]+)\)$", r"\1 (\2, \3)", name)
    parsed = re.fullmatch(r"([^()]+?)(?: \(([^()]+)\))?", name)
    if not parsed:
        raise ValueError(f"review name for {kind}: {name}")
    return parsed[1], [part for part in (parsed[2] or "").split(", ") if part]


def model_year(parts, release_year):
    for part in parts:
        match = YEAR.fullmatch(part)
        if match:
            return int(match[1])
    return release_year


def common_name(rows):
    variants = [name_parts(row["name"], row["type"]) for row in rows]
    base, parts = variants[0]
    bases = {other for other, _ in variants}
    if bases in ({"Mac Pro", "Mac Pro Server"}, {"Mac mini", "Mac mini Server"}):
        base = base.removesuffix(" Server")
    elif len(bases) != 1:
        raise ValueError("variants disagree on the model name")
    if all(parts == other for _, other in variants):
        return base + (f" ({', '.join(parts)})" if parts else "")

    # Use only qualifiers present on every variant. Differing release dates
    # reduce to the years the code covers, never one arbitrarily chosen date.
    common = [part for part in parts if all(part in other for _, other in variants)]
    if not any(YEAR.fullmatch(part) for part in common):
        # Where Apple names the model year (which can differ from the ship
        # date), preserve it. Otherwise use the first retail release year.
        years = sorted({model_year(qualifiers, row["year"])
                        for row, (_, qualifiers) in zip(rows, variants, strict=True)})
        common.append(str(years[0]) if len(years) == 1 else f"{years[0]}–{years[-1]}")
    return f"{base} ({', '.join(common)})"


def model_names(codes, decisions):
    for code, choice in decisions.items():
        if (code not in codes or choice["upstream"] != codes[code] or not choice["reason"].strip()
                or choice["model"] is not None and not choice["model"].strip()):
            raise ValueError(f"reviewed decision for {code} no longer matches upstream or lacks a name/reason")
    result = {}
    for code, rows in codes.items():
        if code in decisions:
            name = decisions[code]["model"]
        else:
            try:
                if len({row["type"] for row in rows}) != 1:
                    raise ValueError("variants disagree on the device type")
                name = common_name(rows)
            except ValueError as err:
                raise ValueError(f"review {code}: {upstream.describe(rows)} ({err})") from err
        if name is not None:
            result[code] = name
    return result


def targets_for(snapshot, decisions, products):
    if not upstream.COMMIT.fullmatch(snapshot["commit"]):
        raise ValueError("snapshot needs a full upstream commit SHA")
    date.fromisoformat(snapshot["released_by"])
    codes = snapshot["codes"]
    if len(codes) < upstream.MIN_CODES:
        raise ValueError(f"suspiciously small Apple device list: {len(codes)} codes")
    targets = modelcodes.stable_targets(model_names(codes, decisions), products, ID, upstream.CODE.fullmatch)
    for product, entry in products.items():
        family = entry["family"]
        if (family not in PATTERNS or product in PATTERNS
                or any(not re.fullmatch(PATTERNS[family], code, re.I) for code in entry["codes"])):
            raise ValueError(f"invalid family for {product}")
    return targets


def output(snapshot, decisions, products):
    targets = targets_for(snapshot, decisions, products)
    source = f"{upstream.REPOSITORY}/tree/{snapshot['commit']}/deviceFiles"
    files = {}
    for product, entry in sorted(products.items()):
        model, family = entry["model"], entry["family"]
        applicability = "general" if family == MAC else "embedded"
        os_product = "" if family == MAC else "os_product: apple-homepod-software\n"
        files[HARDWARE / f"{product}.yaml"] = GENERATED + (
            f"kind: hardware\nid: {product}\nname: {json.dumps(model, ensure_ascii=False)}\n"
            f"vendor: Apple\nmodel: {json.dumps(model, ensure_ascii=False)}\n"
            f"os_applicability: {applicability}\n{os_product}"
            f"relations:\n  parent: {family}\nsource:\n  provider: appledb\n"
        )
    table = f"{GENERATED}version: 1\nmodel_codes:\n"
    for family, pattern in PATTERNS.items():
        codes = [f"        {json.dumps(code)}: {product}\n" for code, product in targets.items()
                 if products[product]["family"] == family]
        if not codes:
            raise ValueError(f"expected at least one code for {family}")
        table += (
            f"  - input: mdns.device\n    vendor_aliases: {json.dumps(VENDORS)}\n"
            f"    table:\n      id: {family}\n      source: {source}\n      license: MIT\n"
            f"      pattern: '^(?P<code>{pattern})$'\n      fallback: {family}\n      codes:\n"
            + "".join(codes)
        )
    files[RULES] = table
    return files


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    command = parser.add_subparsers(dest="command", required=True)
    command.add_parser("generate")
    command.add_parser("check")
    command.add_parser("extract").add_argument("commit")
    command.add_parser("refresh").add_argument("--check", action="store_true")
    args = parser.parse_args()
    try:
        if args.command == "extract":
            latest = upstream.snapshot(args.commit, sys.stdin.buffer, (ROOT / LICENSE).read_bytes())
            print(json.dumps(latest, indent=2, ensure_ascii=False))
            return 0

        extract = HERE / "upstream.json"
        snapshot, decisions = modelcodes.read_json(extract), modelcodes.read_json(HERE / "decisions.json")
        products = modelcodes.read_json(HERE / "products.json")
        if args.command == "refresh":
            latest = json.load(sys.stdin, object_pairs_hook=modelcodes.unique_keys)
            changed = modelcodes.compare(snapshot["codes"], latest["codes"], upstream.describe)
            targets_for(latest, decisions, products)
            if args.check:
                return int(changed)
            extract.write_text(json.dumps(latest, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
        else:
            files = output(snapshot, decisions, products)
            modelcodes.check_or_write(ROOT, files, args.command == "check", HARDWARE, "appledb")
    except (OSError, EOFError, ValueError, KeyError, TypeError, tarfile.TarError) as err:
        print(f"AppleDB catalog: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
