#!/bin/bash

# Checks a commit subject or pull request title against the format in CLAUDE.md:
#   <type>(<subsystem>): <description>
# The scope is optional, for changes that belong to no single subsystem.
#
# Usage: check-subject.sh SUBJECT

set -euo pipefail

subject=${1-}
types='feat|fix|docs|refactor|test|chore|ci|perf'
format="^($types)(\([a-z][a-z0-9_/-]*\))?!?: [^[:space:]]"

if [[ ! $subject =~ $format ]]; then
    cat >&2 <<MSG
Not in the commit format: $subject
Expected: <type>(<subsystem>): <description>
Types:    ${types//|/, }
Example:  fix(scanning): keep results of other hosts when one fails
MSG
    exit 1
fi
