"""Read python-roborock's model constants without executing upstream code."""

import ast
import io
import re
import tokenize

REPOSITORY = "https://github.com/Python-roborock/python-roborock"
COMMIT = re.compile(r"[0-9a-f]{40}")
CODE = r"[a-z]{1,2}[0-9]{1,4}[a-z]?"
MODEL = re.compile(rf"roborock\.(vacuum|wetdryvac)\.({CODE})", re.IGNORECASE | re.ASCII)
PREFIXES = ("ROBOROCK_", "ROCKROBO_")
MIN_VACUUMS = 40


def vacuum_codes(source):
    """Keep all declared names and inline notes, including shared codes."""
    tree = ast.parse(source)
    comments = {
        token.start[0]: token.string[1:].strip()
        for token in tokenize.generate_tokens(io.StringIO(source).readline)
        if token.type == tokenize.COMMENT
    }
    top_level = set(tree.body)
    seen = set()
    codes = {}
    for node in ast.walk(tree):
        if not isinstance(node, (ast.Assign, ast.AnnAssign, ast.AugAssign)):
            continue
        targets = node.targets if isinstance(node, ast.Assign) else [node.target]
        names = [
            part.id for target in targets for part in ast.walk(target)
            if isinstance(part, ast.Name) and part.id.startswith(PREFIXES)
        ]
        # Catch new declaration styles or namespaces in addition to malformed values.
        value = node.value
        looks_like_model = (
            isinstance(value, ast.Constant) and isinstance(value.value, str)
            and value.value.lower().startswith("roborock.")
        )
        if not names and not looks_like_model:
            continue
        if (node not in top_level or not isinstance(node, ast.Assign)
                or len(targets) != 1 or not isinstance(targets[0], ast.Name)
                or len(names) != 1 or not looks_like_model
                or not (match := MODEL.fullmatch(value.value))):
            raise ValueError(f"unexpected model declaration on line {node.lineno}")
        category, code = (part.lower() for part in match.groups())
        name = names[0]
        if name in seen:
            raise ValueError(f"duplicate model declaration {name} (code {code})")
        seen.add(name)
        if category == "vacuum":
            record = {"name": name}
            if note := comments.get(node.end_lineno):
                record["note"] = note
            codes.setdefault(code, []).append(record)
    if len(codes) < MIN_VACUUMS:
        raise ValueError(f"suspiciously small vacuum list: {len(codes)} codes, expected at least {MIN_VACUUMS}")
    return {code: sorted(records, key=lambda record: record["name"]) for code, records in sorted(codes.items())}


def snapshot(commit, source):
    if not COMMIT.fullmatch(commit):
        raise ValueError("provide a full upstream commit SHA")
    return {"commit": commit, "codes": vacuum_codes(source)}


def compare(before, after):
    for code in sorted(before.keys() | after.keys()):
        old, new = before.get(code), after.get(code)
        if old == new:
            continue
        if old is None:
            print(f"added   {code}: {describe(new)}")
        elif new is None:
            print(f"removed {code}: {describe(old)}")
        else:
            print(f"changed {code}: {describe(old)} -> {describe(new)}")
    return before != after


def describe(records):
    return ", ".join(row["name"] + (f" ({row['note']})" if "note" in row else "") for row in records)
