"""Extract released Apple model identifiers from a pinned GitHub tar archive."""

from datetime import date, datetime, timezone
import gzip
import json
from pathlib import PurePosixPath
import re
import tarfile

REPOSITORY = "https://github.com/littlebyteorg/appledb"
COMMIT = re.compile(r"[0-9a-f]{40}")
NUMBER = r"[1-9][0-9]*,[1-9][0-9]*"
MAC_CODE = rf"(?:MacBook(?:Air|Pro)?|Macmini|MacPro|iMac(?:Pro)?|Mac|PowerBook|PowerMac|RackMac|Xserve){NUMBER}"
HOMEPOD_CODE = rf"AudioAccessory(?:{NUMBER}|Single5,1)"
CODE = re.compile(rf"{MAC_CODE}|{HOMEPOD_CODE}", re.IGNORECASE)
MAC_TYPES = {
    "MacBook", "MacBook Air", "MacBook Pro", "MacBook Neo", "Mac mini", "Mac Pro",
    "Mac Studio", "iMac", "eMac", "iBook", "PowerBook", "PowerMac", "Xserve", "Macintosh",
}
MIN_CODES = 150


def records(device, as_of):
    kind = device["type"]
    if kind != "HomePod" and kind not in MAC_TYPES:
        return
    name, released = device["name"], device.get("released")
    if (device.get("internal") or not released
            or re.search(r"unreleased|prototype|developer transition kit", name, re.I)):
        return
    dates = released if isinstance(released, list) else [released]
    first_release = min(date.fromisoformat(value) for value in dates)
    if first_release > as_of:
        return
    identifiers = device.get("identifier")
    if identifiers is None:
        return
    if isinstance(identifiers, str):
        identifiers = [identifiers]
    pattern = HOMEPOD_CODE if kind == "HomePod" else MAC_CODE
    for code in identifiers:
        # Legacy machine numbers lack the two-part reported-code format.
        if code.isdecimal() or code == "iMac,1":
            continue
        if not re.fullmatch(pattern, code, re.IGNORECASE):
            raise ValueError(f"review identifier {code!r} for {name}")
        yield code, (name, kind, first_release.year)


def snapshot(commit, stream, license_text):
    if not COMMIT.fullmatch(commit):
        raise ValueError("give a full upstream commit SHA")
    rows, paths = {}, set()
    with gzip.GzipFile(fileobj=stream) as compressed:
        with tarfile.open(fileobj=compressed, mode="r|") as archive:
            root = archive.next()
            if (root is None or not root.isdir() or root.name != f"appledb-{commit}"
                    or archive.pax_headers.get("comment") != commit):
                raise ValueError("archive does not match the pinned commit")
            as_of = datetime.fromtimestamp(root.mtime, timezone.utc).date()
            license_seen = False
            for member in archive:
                if member is root:
                    continue
                parts = PurePosixPath(member.name).parts
                path = parts[1:]
                if parts[0] != root.name or ".." in parts:
                    raise ValueError(f"unexpected archive path {member.name}")
                if path == ("LICENSE",) and member.isfile():
                    license_seen = archive.extractfile(member).read() == license_text
                if len(path) < 3 or path[0] != "deviceFiles" or not path[-1].endswith(".json"):
                    continue
                if not member.isfile() or path in paths:
                    raise ValueError(f"invalid or duplicate device file {member.name}")
                paths.add(path)
                device = json.load(archive.extractfile(member))
                for code, row in records(device, as_of):
                    rows.setdefault(code, set()).add(row)
        # Read through the gzip trailer so a truncated or corrupt download fails.
        while compressed.read(1024 * 1024):
            pass
    if not license_seen:
        raise ValueError("AppleDB license changed; review the bundled license")
    if len(rows) < MIN_CODES:
        raise ValueError(f"suspiciously small Apple device list: {len(rows)} codes")
    folded = {code.casefold() for code in rows}
    if len(folded) != len(rows):
        raise ValueError("case-insensitive duplicate identifier")
    return {"commit": commit, "released_by": as_of.isoformat(), "codes": {
        code: [{"name": name, "type": kind, "year": year} for name, kind, year in sorted(values)]
        for code, values in sorted(rows.items())
    }}


def describe(rows):
    return ", ".join(f"{row['name']} [{row['type']}, {row['year']}]" for row in rows)
