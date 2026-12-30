#!/bin/bash
# Runs a command, and when it fails puts the reason on the workflow's page, so nobody has to open
# the log. Usage: tools/say-why.sh <command> [arguments]
set -o pipefail
out=$(mktemp)
"$@" 2>&1 | tee "$out"
code=$?
if [ $code -ne 0 ]; then
  # The lines from each failed test, or else the end of what it said. GitHub shows only the start of a long one.
  why=$(tr -d '\r' < "$out" | grep -vE '^(=== |--- PASS|ok |PASS$|\?  )' | grep -E -A12 -- '--- FAIL|panic:|FAILED|error|Error' | head -c 12000)
  [ -n "$why" ] || why=$(tr -d '\r' < "$out" | tail -40)
  why=${why//'%'/'%25'}
  echo "::error title=Why it failed::${why//$'\n'/'%0A'}"
fi
exit $code
