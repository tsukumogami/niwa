#!/usr/bin/env bash
# macos-packages_test.sh -- checks scripts/ci/macos-packages.sh.
#
# Each part gets the packages its index names, "own" and "alone" the ones that
# word names, and "other" the ones on "first" lines and then the ones the file
# doesn't name, a new one included. A name is printed as the file gives it, so
# unit-suite.sh's check sees one that is there twice, gone, or given a part that
# doesn't exist. A malformed line, a file that names nothing or can't be read, and
# bad arguments exit 2.
#
# Usage: scripts/ci/macos-packages_test.sh   (exit 0 when every case passes)

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
pick="$root/scripts/ci/macos-packages.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0

# expect <label> <exit status> <what it prints, joined with spaces> <argument>...
# An exit other than 0 has to print an ::error:: or the usage too.
expect() {
  local label=$1 want=$2 text=$3 st=0 got
  shift 3
  "$pick" "$@" > "$work/out" 2> "$work/err" || st=$?
  got=$(paste -s -d ' ' "$work/out")
  if [ "$st" -ne "$want" ] || { [ "$want" -eq 0 ] && [ "$got" != "$text" ]; }; then
    echo "FAIL: $label: exit $st with [$got], want $want with [$text]; $(cat "$work/err")"
    failures=$((failures + 1))
  elif [ "$want" -ne 0 ] && ! grep -qE '^(::error::macos-packages.sh: |usage: )' "$work/err"; then
    echo "FAIL: $label: exit $st without a reason"
    failures=$((failures + 1))
  else
    echo "PASS: $label"
  fi
}

printf '%s\n' m/a m/gate m/removal m/z > "$work/list"
cat > "$work/beside" <<'LIST'
# a comment

0 m/gate
  2	m/removal   # with a reason
alone m/a
LIST
expect "part 1 gets its package" 0 m/gate beside 0 "$work/beside"
expect "part 2 has none" 0 "" beside 1 "$work/beside"
expect "part 3 gets its package, blanks and a comment beside it" 0 m/removal beside 2 "$work/beside"
expect "part 4 has none" 0 "" beside 3 "$work/beside"
expect "alone gets its package" 0 m/a alone "$work/list" "$work/beside"
expect "other gets the rest" 0 m/z other "$work/list" "$work/beside"

printf '%s\n' m/a m/gate m/new m/removal m/z > "$work/list"
expect "a new package goes to other" 0 "m/new m/z" other "$work/list" "$work/beside"
expect "a new package doesn't go to alone" 0 m/a alone "$work/list" "$work/beside"

printf '%s\n' "0 m/gate" "alone m/gate" "alone m/gone" > "$work/beside"
expect "a package named for a part and alone goes to both, first" 0 m/gate beside 0 "$work/beside"
expect "a package named for a part and alone goes to both, second; a name that's no package is printed" 0 \
  "m/gate m/gone" alone "$work/list" "$work/beside"
printf '%s\n' "0 m/gate" "alnoe m/a" > "$work/beside"
expect "a misspelled alone puts its package in no run, first" 0 "" alone "$work/list" "$work/beside"
expect "a misspelled alone puts its package in no run, second" 0 "m/new m/removal m/z" other "$work/list" "$work/beside"

printf '%s\n' "0 m/gate" "first m/z" "alone m/a" "first m/new" > "$work/beside"
expect "other gets the first ones first, in the file's order" 0 "m/z m/new m/removal" other "$work/list" "$work/beside"
expect "the first ones go to other only, not to alone" 0 m/a alone "$work/list" "$work/beside"
expect "the first ones go to other only, not to a part" 0 m/gate beside 0 "$work/beside"
printf '%s\n' "0 m/gate" "first m/gate" "first m/gone" "first m/z" "first m/z" > "$work/beside"
expect "a first one that's named twice or gone is printed as the file gives it" 0 \
  "m/gate m/gone m/z m/z m/a m/new m/removal" other "$work/list" "$work/beside"

printf '%s\n' "own m/gate" "alone m/a" "first m/z" "2 m/removal" > "$work/beside"
expect "own gets its package" 0 m/gate own "$work/beside"
expect "the one with its own job doesn't go to other" 0 "m/z m/new" other "$work/list" "$work/beside"
expect "the one with its own job doesn't go to alone" 0 m/a alone "$work/list" "$work/beside"
for index in 0 1 3; do
  expect "with no line for a part, part $((index + 1)) has none" 0 "" beside "$index" "$work/beside"
done
printf '%s\n' "own m/gate" "own m/gate" "own m/gone" "0 m/gate" > "$work/beside"
expect "own prints one named twice or gone as the file gives it" 0 "m/gate m/gate m/gone" own "$work/beside"
expect "a package named for its own job and a part goes to both" 0 m/gate beside 0 "$work/beside"
printf '%s\n' "onw m/gate" "alone m/a" > "$work/beside"
expect "a misspelled own puts its package in no run, first" 0 "" own "$work/beside"
expect "a misspelled own puts its package in no run, second" 0 "m/new m/removal m/z" other "$work/list" "$work/beside"

printf '%s\n' "0 m/gate" "2 m/gate" "4 m/z" "1 m/gone" > "$work/beside"
expect "a package named twice goes to both parts, first" 0 m/gate beside 0 "$work/beside"
expect "a package named twice goes to both parts, second" 0 m/gate beside 2 "$work/beside"
expect "a name that's no package is printed" 0 m/gone beside 1 "$work/beside"
expect "a package given no real part goes nowhere" 0 "m/a m/new m/removal" other "$work/list" "$work/beside"

printf '%s\n' "0 m/gate" "m/removal" > "$work/beside"
expect "a line without an index exits 2" 2 "" other "$work/list" "$work/beside"
expect "a line without an index exits 2 for a part too" 2 "" beside 0 "$work/beside"
printf '%s\n' "0 m/gate m/removal" > "$work/beside"
expect "a line with two packages exits 2" 2 "" beside 0 "$work/beside"

echo "# nothing" > "$work/beside"
expect "a file that names nothing exits 2" 2 "" beside 0 "$work/beside"
expect "a file that names nothing exits 2 for other too" 2 "" other "$work/list" "$work/beside"
expect "a file that names nothing exits 2 for alone too" 2 "" alone "$work/list" "$work/beside"
expect "a file that names nothing exits 2 for own too" 2 "" own "$work/beside"
expect "a missing file exits 2" 2 "" other "$work/list" "$work/gone"
expect "a missing file exits 2 for own too" 2 "" own "$work/gone"
expect "a missing package list exits 2" 2 "" other "$work/gone" "$work/beside"
echo "3 m/gate" > "$work/beside"
expect "part 4 gets its package" 0 m/gate beside 3 "$work/beside"
expect "an index past the last part exits 2" 2 "" beside 4 "$work/beside"
expect "an empty index exits 2" 2 "" beside "" "$work/beside"
expect "alone as an index exits 2" 2 "" beside alone "$work/beside"
expect "another first word exits 2" 2 "" all "$work/list" "$work/beside"
expect "too few arguments exit 2" 2 "" beside 0
expect "own as an index exits 2" 2 "" beside own "$work/beside"
expect "own with a package list exits 2" 2 "" own "$work/list" "$work/beside"
expect "no argument exits 2" 2 ""

if [ "$failures" -ne 0 ]; then
  echo "macos-packages_test: $failures case(s) failed"
  exit 1
fi
echo "macos-packages_test: all cases passed"
