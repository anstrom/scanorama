#!/usr/bin/env python3
"""Tests .claude/hooks/approval-scope.py against the ask list in .claude/settings.json."""
import json
import pathlib
import subprocess
import sys
import time

HOOK = pathlib.Path(__file__).parent.parent / ".claude/hooks/approval-scope.py"

SENT_BACK = {
    "after another command": "gh run watch 1; gh release create v1",
    "on its own line": "echo start\ngit tag v1.0.0\necho done",
    "after cd": "cd /repo && git tag v1.0.0",
    "with a pipe": "git push origin main 2>&1 | tail -5",
    "without arguments": "git fetch && git tag",
    "in a condition": "if true; then git clean -fd; fi",
    "in a substitution": 'echo "latest: $(git tag -l)"',
    "after an assignment": "A=1 git reset --hard; echo done",
    "after a here-document": "cat > /tmp/a <<'END'\ntext\nEND\ngh pr close 1",
    "after a comment": "echo a # note\ngit tag v1",
    "after a comment with an apostrophe": "git status  # don't stop\ngit push origin main",
    "after a # in a word": "curl http://192.0.2.1/#a; git tag v1",
    "in its own message": 'git tag -a v1 -m "$(cat /tmp/notes)"',
    "in a wrapper": "timeout 5 git tag v1; echo",
    "after xargs": "ls | xargs git tag -d",
    "after a redirect": "cd x && 2>/dev/null git tag v1",
    "after an apostrophe in double quotes": """echo "it's" "$(git tag v1)" 'x'""",
    "after a quoted here-document sign": "git status && echo '<<EOF'\ngit tag v1\nEOF",
    "in an open here-document": "cat <<END\n$(git tag v1)\nEND\necho",
    "in a subshell": "(cd x; git tag v1)",
    "deleting an asset": "echo; gh release delete-asset v1 a.zip",
    "with the other name for create": "echo; gh release new v1",
    "with a flag first": "echo; gh release -R a/b delete v1",
    "over two lines": "echo a && gh api repos/a/b \\\n  -X PUT",
}
UNTOUCHED = {
    "alone": "git tag v1.0.0",
    "alone with a quoted separator": "gh release create v1 --notes 'a; b && c'",
    "script without such a command": "git fetch origin && git status | head",
    "named in a string": "git commit -m 'explain git tag v1'; git status",
    "named in a here-document": "cat > /tmp/a <<'END'\ngit tag v1\nEND\ngit status",
    "reading a release": "gh run list; gh release view v1.0.0 --json assets",
    "alone with its errors in the output": "git tag v1 2>&1",
    "alone with a log file": "make dev &> /tmp/x.log",
    "alone after a comment": "# the release\ngit tag v1",
    "named in a comment": "git status # see `git tag`\ngit log",
    "here-document with a hyphen": "cat <<'END-A'\ngit tag v1\nEND-A\ngit status",
    "unbalanced quotes": "echo 'a; git tag v1",
}


def sent_back(command):
    call = json.dumps({"tool_name": "Bash", "tool_input": {"command": command}})
    run = subprocess.run([sys.executable, HOOK], input=call, capture_output=True, text=True, check=True)
    return bool(run.stdout) and json.loads(run.stdout)["hookSpecificOutput"]["permissionDecision"] == "deny"


failures = 0
for expected, cases in ((True, SENT_BACK), (False, UNTOUCHED)):
    for name, command in cases.items():
        ok = sent_back(command) == expected
        failures += not ok
        print("ok  " if ok else "FAIL", name)
for name, command in {
    "deep nesting": "$(" * 300 + "a" + ")" * 300,
    "long output": "cat <<A\n" + "\n" * 100_000,
    "long word": "echo " + "a" * 200_000,
}.items():
    started = time.monotonic()
    sent_back(command)
    ok = time.monotonic() - started < 5
    failures += not ok
    print("ok  " if ok else "FAIL", name, "is fast")
sys.exit(bool(failures))
