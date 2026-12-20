#!/usr/bin/env bash
# cli-shard_test.sh -- checks scripts/ci/cli-shard.sh.
#
# Runs the selection on lists written here: the two shards partition a sample
# list with no gaps or overlaps, pinned names land in their half, the rest
# alternate over the list with the pinned names removed, a pinned name the
# list doesn't hold warns and is skipped, malformed and repeated lines warn
# without putting a test in both shards, an unreadable pinned list falls back
# to modulo 2, the committed pinned list parses cleanly, and bad arguments
# exit 2.
#
# Usage: scripts/ci/cli-shard_test.sh   (exit 0 when every case passes)

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
shard="$root/scripts/ci/cli-shard.sh"
committed="$root/scripts/ci/cli-pinned-tests.txt"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
fail() {
  echo "FAIL: $1"
  failures=$((failures + 1))
}
pass() {
  echo "PASS: $1"
}

# run_both <list> <pinned>: writes $work/s0, $work/s1 and $work/err0,
# $work/err1, and sets st0 and st1 to each shard's exit status.
run_both() {
  st0=0
  st1=0
  bash "$shard" 0 "$1" "$2" > "$work/s0" 2> "$work/err0" || st0=$?
  bash "$shard" 1 "$1" "$2" > "$work/s1" 2> "$work/err1" || st1=$?
}

# check_partition <label> <list>: both shards together hold every name in
# the list once, and no name outside it.
check_partition() {
  local label=$1 list=$2
  if [ "$st0" -ne 0 ] || [ "$st1" -ne 0 ]; then
    fail "$label: exit $st0 and $st1, want 0 and 0; stderr: $(cat "$work/err0" "$work/err1")"
    return 1
  fi
  if ! diff <(LC_ALL=C sort "$list") <(cat "$work/s0" "$work/s1" | LC_ALL=C sort) > "$work/diff"; then
    fail "$label: the shards don't partition the list (< missing, > extra or repeated): $(cat "$work/diff")"
    return 1
  fi
  local both
  both=$(LC_ALL=C comm -12 <(LC_ALL=C sort "$work/s0") <(LC_ALL=C sort "$work/s1"))
  if [ -n "$both" ]; then
    fail "$label: in both shards: $both"
    return 1
  fi
  return 0
}

# expect_lines <label> <file> <want>: the file's lines, joined by spaces.
expect_lines() {
  local got
  got=$(paste -s -d ' ' "$2")
  if [ "$got" != "$3" ]; then
    fail "$1: got [$got], want [$3]"
    return 1
  fi
  return 0
}

# expect_err <label> <text>: both shards' stderr hold the text.
expect_err() {
  local f
  for f in "$work/err0" "$work/err1"; do
    if ! grep -qF -- "$2" "$f"; then
      fail "$1: $(basename "$f") lacks [$2]; got: $(cat "$f")"
      return 1
    fi
  done
  return 0
}

printf '%s\n' TestA TestB TestC TestD TestE TestF TestG TestH TestI TestJ ExampleK > "$work/list"
LC_ALL=C sort -o "$work/list" "$work/list"

# Plain modulo 2 with an empty pinned list.
: > "$work/none"
run_both "$work/list" "$work/none"
if check_partition "no pins" "$work/list" &&
  expect_lines "no pins, shard 0" "$work/s0" "ExampleK TestB TestD TestF TestH TestJ" &&
  expect_lines "no pins, shard 1" "$work/s1" "TestA TestC TestE TestG TestI"; then
  if [ -s "$work/err0" ] || [ -s "$work/err1" ]; then
    fail "no pins: unexpected stderr: $(cat "$work/err0" "$work/err1")"
  else
    pass "an empty pinned list gives plain modulo 2 over the sorted list"
  fi
fi

# Pins: TestB and TestC to 1, TestH to 0. The rest, in order, are ExampleK
# TestA TestD TestE TestF TestG TestI TestJ and alternate from shard 0.
cat > "$work/pins" <<'PINS'
# a comment line
1 TestB   # trailing comment
  1 TestC
0 TestH
PINS
run_both "$work/list" "$work/pins"
if check_partition "pins" "$work/list" &&
  expect_lines "pins, shard 0" "$work/s0" "ExampleK TestD TestF TestH TestI" &&
  expect_lines "pins, shard 1" "$work/s1" "TestA TestB TestC TestE TestG TestJ"; then
  if [ -s "$work/err0" ] || [ -s "$work/err1" ]; then
    fail "pins: unexpected stderr: $(cat "$work/err0" "$work/err1")"
  else
    pass "pinned names land in their half and the rest alternate without them"
  fi
fi

# A pinned name the list doesn't hold.
cat > "$work/gone" <<'PINS'
0 TestGone
1 TestB
PINS
run_both "$work/list" "$work/gone"
if check_partition "missing pin" "$work/list" &&
  expect_err "missing pin" "::warning::cli-shard.sh: pinned test TestGone is not in internal/cli; skipped"; then
  if grep -qx TestGone "$work/s0" "$work/s1"; then
    fail "missing pin: TestGone was printed"
  elif ! grep -qx TestB "$work/s1"; then
    fail "missing pin: TestB is not in shard 1"
  else
    pass "a pinned name the list doesn't hold warns, is skipped and stops nothing"
  fi
fi

# Malformed and repeated lines.
cat > "$work/bad" <<'PINS'
2 TestA
0
0 TestA extra
0 notatest
1 TestD
0 TestD
PINS
run_both "$work/list" "$work/bad"
if check_partition "bad lines" "$work/list" &&
  expect_err "bad lines" "line 1 of the pinned list is not" &&
  expect_err "bad lines" "line 2 of the pinned list is not" &&
  expect_err "bad lines" "line 3 of the pinned list is not" &&
  expect_err "bad lines" "line 4 of the pinned list is not" &&
  expect_err "bad lines" "TestD is pinned twice; line 6 skipped"; then
  if ! grep -qx TestD "$work/s1"; then
    fail "bad lines: TestD is not in shard 1, where its first line put it"
  else
    pass "malformed and repeated pinned lines warn and put no test in both shards"
  fi
fi

# An unreadable pinned list.
run_both "$work/list" "$work/no-such-file"
if check_partition "no pinned file" "$work/list" &&
  expect_lines "no pinned file, shard 0" "$work/s0" "ExampleK TestB TestD TestF TestH TestJ" &&
  expect_err "no pinned file" "cannot read the pinned list"; then
  pass "an unreadable pinned list warns and falls back to modulo 2"
fi

# The committed pinned list parses cleanly: run it against a list of its own
# names plus a few others, and expect no warning.
{
  sed -e 's/#.*//' "$committed" | awk 'NF == 2 { print $2 }'
  printf '%s\n' TestZzOther1 TestZzOther2 TestZzOther3
} | LC_ALL=C sort > "$work/committed-list"
pinned_count=$(sed -e 's/#.*//' "$committed" | awk 'NF > 0' | wc -l | tr -d ' ')
run_both "$work/committed-list" "$committed"
if check_partition "committed list" "$work/committed-list"; then
  if [ "$pinned_count" -eq 0 ]; then
    fail "committed list: no pinned lines found in $committed"
  elif [ -s "$work/err0" ] || [ -s "$work/err1" ]; then
    fail "committed list: warnings: $(cat "$work/err0" "$work/err1")"
  else
    pass "the committed pinned list's $pinned_count lines parse with no warning"
  fi
fi

# Bad arguments.
for args in "" "2 $work/list $work/none" "0 $work/no-such-list $work/none" "0 $work/list"; do
  st=0
  # shellcheck disable=SC2086
  bash "$shard" $args > /dev/null 2>&1 || st=$?
  if [ "$st" -ne 2 ]; then
    fail "bad arguments [$args]: exit $st, want 2"
  else
    pass "bad arguments [${args:-none}] exit 2"
  fi
done

if [ "$failures" -ne 0 ]; then
  echo "cli-shard_test: $failures case(s) failed"
  exit 1
fi
echo "cli-shard_test: all cases passed"
