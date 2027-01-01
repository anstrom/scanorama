#!/usr/bin/env python3
"""PreToolUse(Bash): send a script back to Claude when one of its commands needs the user's approval.

The approval prompt shows the whole script. Run alone, the command is short enough to judge.
The ask list in settings.json stays the only list of such commands. On any error the normal
permission check decides.
"""
import json
import pathlib
import re
import sys

REDIRECT = re.compile(r"&>>?|<<<|<<-?|[<>]+[&|]?")
PREFIX = re.compile(r"[A-Za-z_]\w*=.*|if|then|elif|else|do|while|until|!|\{|time", re.S)
WRAPPERS = {"command", "env", "exec", "nice", "nohup", "sudo", "timeout", "xargs"}


class Script:
    """Collects every simple command of a shell script, also those in substitutions."""

    def __init__(self, text):
        self.text, self.found = text, []
        self.scan(0, None)

    def add(self, words):
        while words and (PREFIX.fullmatch(words[0]) or words[0] in WRAPPERS):
            if words.pop(0) in WRAPPERS:
                while words and re.match(r"-|[\d.]+[smhd]?$", words[0]):
                    words.pop(0)
        if words:
            self.found.append(" ".join(words))

    def substitution(self, at):
        """The position after a substitution that starts at this one, or None."""
        if self.text.startswith("$((", at):
            return self.text.index("))", at) + 2
        if self.text.startswith(("$(", "<(", ">("), at):
            return self.scan(at + 2, ")")
        return self.scan(at + 1, "`") if self.text[at] == "`" else None

    def quoted(self, at, end):
        """Reads double-quoted text up to end. Substitutions in it still run."""
        start = at
        while at < len(self.text) and not self.text.startswith(end, at):
            at = at + 2 if self.text[at] == "\\" else self.substitution(at) or at + 1
        return self.text[start:at], at + len(end)

    def heredoc(self, at, delimiter, literal):
        """The position after the body of a here-document."""
        close = re.compile(rf"^\t*{re.escape(delimiter)}$", re.M).search(self.text, at)
        if not close:
            return len(self.text)
        while not literal and at < close.start():
            at = at + 2 if self.text[at] == "\\" else self.substitution(at) or at + 1
        return close.end()

    def scan(self, at, end):
        """Reads commands up to end and returns the position after it."""
        text, words, word, redirected, heredocs = self.text, [], None, False, []

        def finish_word():
            nonlocal word, redirected
            if word is not None and not redirected:
                words.append(word)
            redirected = redirected and word is None
            word = None

        def finish_command():
            nonlocal words, redirected
            finish_word()
            self.add(words)
            words, redirected = [], False

        while at < len(text):
            char = text[at]
            if char == end:
                finish_command()
                return at + 1
            if char == "\\":
                if text[at + 1:at + 2] != "\n":
                    word = (word or "") + text[at + 1:at + 2]
                at += 2
            elif char == "'":
                close = text.index("'", at + 1)
                word = (word or "") + text[at + 1:close]
                at = close + 1
            elif char == '"':
                inner, at = self.quoted(at + 1, '"')
                word = (word or "") + inner
            elif after := self.substitution(at):
                word, at = (word or "") + text[at:after], after
            elif char == "#" and word is None:
                at = text.find("\n", at) if "\n" in text[at:] else len(text)
            elif operator := REDIRECT.match(text, at):
                if word is not None and word.isdigit():
                    word = None
                finish_word()
                redirected, at = True, operator.end()
                if operator[0] in ("<<", "<<-"):
                    name = re.compile(r"[ \t]*(['\"\\]?)([^\s'\";&|<>()]+)['\"]?").match(text, at)
                    heredocs.append((name[2], bool(name[1])))
                    redirected, at = False, name.end()
            elif char == "(":
                finish_command()
                at = self.scan(at + 1, ")")
            elif char in ";&|)\n":
                finish_command()
                at += 1
                while char == "\n" and heredocs:
                    at = self.heredoc(at, *heredocs.pop(0))
            else:
                if char.isspace():
                    finish_word()
                else:
                    word = (word or "") + char
                at += 1
        finish_command()
        return at


def matcher(rule):
    """A Bash(...) rule as a regular expression. A final " *" also matches no arguments."""
    pattern = rule.removeprefix("Bash(").removesuffix(")")
    optional = pattern.endswith(" *")
    body = ".*".join(map(re.escape, pattern.removesuffix(" *").split("*")))
    return re.compile(body + ("(?: .*)?" if optional else ""), re.S)


def main():
    script = json.load(sys.stdin)["tool_input"]["command"]
    settings = pathlib.Path(__file__).parent.parent / "settings.json"
    rules = json.loads(settings.read_text())["permissions"]["ask"]
    found = Script(script).found
    if len(found) < 2:
        return
    needs_approval = [c for c in found if any(matcher(r).fullmatch(c) for r in rules)]
    if needs_approval:
        print(json.dumps({"hookSpecificOutput": {
            "hookEventName": "PreToolUse",
            "permissionDecision": "deny",
            "permissionDecisionReason": f"`{needs_approval[0][:200]}` needs the user's approval, and the prompt "
            "would show this whole script. Explain it to the user, then run it alone in its own call, "
            "without cd, pipes or other commands. Or leave it out if you don't need it.",
        }}))


try:
    main()
except Exception:  # the normal permission check still applies
    sys.exit(0)
