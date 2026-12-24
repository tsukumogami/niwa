#!/usr/bin/env bash
# check-split_test.sh -- checks scripts/ci/check-split.sh.
#
# A whole split passes. Each fault planted in one fails and is named: a name
# left out, a name in two parts, a name twice in one part, a name the full
# list lacks, an empty part, an empty full list, and a full list that repeats
# a name.
#
# Usage: scripts/ci/check-split_test.sh   (exit 0 when every case passes)

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
check="$root/scripts/ci/check-split.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0

# list <file> <name>...: writes the names, one per line.
list() {
  local file=$work/$1
  shift
  : > "$file"
  [ "$#" -eq 0 ] || printf '%s\n' "$@" > "$file"
}

# expect <label> <exit status> <text>...: runs the check on full, a and b, and
# wants the status and each text in the output.
expect() {
  local label=$1 want=$2 st=0 text
  shift 2
  bash "$check" "sample names" "$work/full" "$work/a" "$work/b" > "$work/out" 2>&1 || st=$?
  if [ "$st" -ne "$want" ]; then
    echo "FAIL: $label: exit $st, want $want; output: $(cat "$work/out")"
    failures=$((failures + 1))
    return
  fi
  for text in "$@"; do
    if ! grep -qF -- "$text" "$work/out"; then
      echo "FAIL: $label: the output lacks [$text]; got: $(cat "$work/out")"
      failures=$((failures + 1))
      return
    fi
  done
  echo "PASS: $label"
}

list full TestC TestA TestB TestD
list a TestA TestD
list b TestB TestC
expect "a whole split passes, in any order" 0 "sample names: 2 + 2 = 4, each in exactly one part"

list b TestB
expect "a name left out fails" 1 "::error::check-split.sh: sample names: no part has these:" "  TestC"

list b TestA TestB TestC
expect "a name in two parts fails" 1 "the parts have these more than once:" "  TestA"

list b TestB TestC TestC
expect "a name twice in one part fails" 1 "the parts have these more than once:" "  TestC"

list b TestB TestC TestX
expect "a name the full list lacks fails" 1 "the full list lacks these:" "  TestX"

# The counts are right here, so only the names can show it.
list b TestB TestX
expect "one name in place of another fails twice" 1 "no part has these:" "  TestC" "the full list lacks these:" "  TestX"

# TestA is the start of a longer name, which must not stand in for it.
list full TestA TestAB
list a TestAB
list b TestAB
expect "a longer name doesn't stand in for a shorter one" 1 "no part has these:" "the parts have these more than once:"

list full TestA TestB
list a TestA TestB
list b
expect "an empty part fails" 1 "the part b is empty"

list full
list a
expect "an empty full list fails" 1 "the full list is empty"

list full TestA TestA TestB
list a TestA
list b TestB
expect "a full list with a name twice fails" 1 "the full list has these more than once:" "  TestA"

rm "$work/b"
expect "a part that can't be read exits 2" 2 "cannot read"

st=0
bash "$check" "sample names" "$work/full" > /dev/null 2>&1 || st=$?
if [ "$st" -eq 2 ]; then
  echo "PASS: no parts exits 2"
else
  echo "FAIL: no parts: exit $st, want 2"
  failures=$((failures + 1))
fi

if [ "$failures" -ne 0 ]; then
  echo "check-split_test: $failures case(s) failed"
  exit 1
fi
echo "check-split_test: all cases passed"
