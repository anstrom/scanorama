#!/usr/bin/env python3
"""Generate the Roborock catalog and model code rules from a reviewed snapshot."""

import argparse
import json
from pathlib import Path
import re
import sys

import upstream

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))
import modelcodes

ROOT = HERE.parents[1]
HARDWARE = Path("internal/identity/assets/catalog/hardware")
RULES = Path("internal/identity/assets/model-codes-roborock.yaml")
GENERATED = modelcodes.marker("roborock")
ID = re.compile(r"roborock-[a-z0-9]+(?:-[a-z0-9]+)*")
CASING = {"MAXV": "MaxV", "QREVO": "Qrevo", "TF": "TF", "SG": "SG"}


def read_json(name):
    return modelcodes.read_json(HERE / name)


def model_names(codes, decisions):
    for code, decision in decisions.items():
        if (code not in codes or decision["upstream"] != codes[code]
                or not decision["model"].strip() or not decision["reason"].strip()):
            raise ValueError(f"reviewed decision for {code} no longer matches upstream or lacks a name/reason")
    names = {}
    seen = set()
    for code, records in codes.items():
        for record in records:
            if record["name"] in seen:
                raise ValueError(f"duplicate model declaration {record['name']} (code {code})")
            seen.add(record["name"])
        if code in decisions:
            names[code] = decisions[code]["model"]
        elif len(records) != 1 or "note" in records[0]:
            raise ValueError(f"review the names for {code}: {upstream.describe(records)}")
        else:
            tokens = records[0]["name"].split("_")[1:]
            names[code] = " ".join(CASING.get(token, token.title()) for token in tokens)
    return names


def output(snapshot, decisions, products):
    commit, codes = snapshot["commit"], snapshot["codes"]
    if not upstream.COMMIT.fullmatch(commit):
        raise ValueError("snapshot needs a full upstream commit SHA")
    if len(codes) < upstream.MIN_VACUUMS:
        raise ValueError(f"suspiciously small vacuum list: {len(codes)} codes")
    targets = modelcodes.stable_targets(model_names(codes, decisions), products, ID, re.compile(upstream.CODE).fullmatch)
    files = {}
    for product, entry in sorted(products.items()):
        model = entry["model"]
        files[HARDWARE / f"{product}.yaml"] = GENERATED + (
            f"kind: hardware\nid: {product}\nname: {json.dumps('Roborock ' + model)}\n"
            f"vendor: Roborock\nfamily: Robot Vacuum\nmodel: {json.dumps(model)}\n"
            "relations:\n  parent: roborock\nsource:\n  provider: python-roborock\n"
        )
    files[RULES] = GENERATED + (
        f"# Source: {upstream.REPOSITORY}/blob/{commit}/roborock/const.py\n"
        "version: 1\nmodel_codes:\n"
        "  - input: network_name\n"
        "    device_type: appliance\n"
        "    table:\n"
        "      id: roborock-vacuum\n"
        f"      source: {upstream.REPOSITORY}/blob/{commit}/roborock/const.py\n"
        "      license: Apache-2.0\n"
        f"      pattern: '^roborock-vacuum-(?P<code>{upstream.CODE})$'\n"
        "      fallback: roborock\n"
        "      adapter_brand: Roborock\n"
        "      codes:\n"
        + "".join(f"        {code}: {product}\n" for code, product in targets.items())
    )
    return files


def check_or_write(root, files, check):
    modelcodes.check_or_write(root, files, check, HARDWARE, "roborock")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    command = parser.add_subparsers(dest="command", required=True)
    command.add_parser("generate")
    command.add_parser("check")
    refresh = command.add_parser("refresh", help="read const.py of the given commit from standard input")
    refresh.add_argument("commit")
    refresh.add_argument("--check", action="store_true", help="print upstream differences without writing")
    args = parser.parse_args()
    try:
        snapshot, decisions = read_json("upstream.json"), read_json("decisions.json")
        if args.command == "refresh":
            latest = upstream.snapshot(args.commit, sys.stdin.buffer.read().decode("utf-8"))
            changed = modelcodes.compare(snapshot["codes"], latest["codes"], upstream.describe)
            model_names(latest["codes"], decisions)
            if args.check:
                return int(changed)
            (HERE / "upstream.json").write_text(json.dumps(latest, indent=2) + "\n", encoding="utf-8")
        else:
            files = output(snapshot, decisions, read_json("products.json"))
            check_or_write(ROOT, files, args.command == "check")
    except (OSError, SyntaxError, ValueError, KeyError, TypeError) as err:
        print(f"Roborock catalog: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
