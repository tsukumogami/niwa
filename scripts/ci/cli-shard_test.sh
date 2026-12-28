#!/usr/bin/env bash
# cli-shard_test.sh -- checks scripts/ci/cli-shard.sh.
#
# Runs the selection on lists written here: three parts, and four, partition a
# sample list with no gaps or overlaps, pinned names land in their part, the
# rest go in turn over the list with the pinned names removed, a name pinned to
# the fourth of three parts goes in turn too, a pinned name the list doesn't
# hold warns and is skipped, malformed and repeated lines warn without putting a
# test in two parts, an unreadable pinned list falls back to the index alone,
# the committed pinned list parses cleanly and splits with nothing lost, and bad
# arguments exit 2.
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

# run_parts <list> <pinned> [<parts>]: writes each part, of three unless it's
# told, to $work/s0, $work/s1 and so on and its stderr to $work/err0 and so on,
# and sets st to 0 when all of them exit 0.
run_parts() {
  local i parts=${3:-3}
  st=0
  rm -f "$work"/s[0-9] "$work"/err[0-9]
  for ((i = 0; i < parts; i++)); do
    bash "$shard" "$i" "$parts" "$1" "$2" > "$work/s$i" 2> "$work/err$i" || st=1
  done
}

# check_partition <label> <list>: the parts together hold every name in the
# list once, and no name outside it.
check_partition() {
  if [ "$st" -ne 0 ]; then
    fail "$1: a part failed; stderr: $(cat "$work"/err[0-9])"
    return 1
  fi
  if ! diff <(LC_ALL=C sort "$2") <(cat "$work"/s[0-9] | LC_ALL=C sort) > "$work/diff"; then
    fail "$1: the parts don't partition the list (< missing, > extra or repeated): $(cat "$work/diff")"
    return 1
  fi
  return 0
}

# expect_quiet <label>: no part warned.
expect_quiet() {
  if [ -n "$(cat "$work"/err[0-9])" ]; then
    fail "$1: unexpected stderr: $(cat "$work"/err[0-9])"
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

# expect_err <label> <text>: every part's stderr holds the text.
expect_err() {
  local f
  for f in "$work"/err[0-9]; do
    if ! grep -qF -- "$2" "$f"; then
      fail "$1: $(basename "$f") lacks [$2]; got: $(cat "$f")"
      return 1
    fi
  done
  return 0
}

printf '%s\n' TestA TestB TestC TestD TestE TestF TestG TestH TestI TestJ ExampleK > "$work/list"
LC_ALL=C sort -o "$work/list" "$work/list"

# Plain modulo 3 with an empty pinned list.
: > "$work/none"
run_parts "$work/list" "$work/none"
if check_partition "no pins" "$work/list" &&
  expect_lines "no pins, part 0" "$work/s0" "ExampleK TestC TestF TestI" &&
  expect_lines "no pins, part 1" "$work/s1" "TestA TestD TestG TestJ" &&
  expect_lines "no pins, part 2" "$work/s2" "TestB TestE TestH" &&
  expect_quiet "no pins"; then
  pass "an empty pinned list gives plain modulo 3 over the sorted list"
fi

# The same in four parts.
run_parts "$work/list" "$work/none" 4
if check_partition "no pins, four parts" "$work/list" &&
  expect_lines "no pins, part 0 of four" "$work/s0" "ExampleK TestD TestH" &&
  expect_lines "no pins, part 1 of four" "$work/s1" "TestA TestE TestI" &&
  expect_lines "no pins, part 2 of four" "$work/s2" "TestB TestF TestJ" &&
  expect_lines "no pins, part 3 of four" "$work/s3" "TestC TestG" &&
  expect_quiet "no pins, four parts"; then
  pass "with four parts it gives plain modulo 4"
fi

# Pins: TestB to 0, TestC to 1, TestD and TestH to 2. The rest are ExampleK
# TestA TestE TestF TestG TestI TestJ, in turn from part 0.
cat > "$work/pins" <<'PINS'
# a comment line
0 TestB   # trailing comment
  1 TestC
2 TestH
2 TestD
PINS
run_parts "$work/list" "$work/pins"
if check_partition "pins" "$work/list" &&
  expect_lines "pins, part 0" "$work/s0" "ExampleK TestB TestF TestJ" &&
  expect_lines "pins, part 1" "$work/s1" "TestA TestC TestG" &&
  expect_lines "pins, part 2" "$work/s2" "TestD TestE TestH TestI" &&
  expect_quiet "pins"; then
  pass "pinned names land in their part and the rest go in turn without them"
fi

# A pin to the fourth part. With four, TestB is in it and the rest are the other
# ten in turn. With three, TestB goes in turn as if it had no pin.
printf '%s\n' "3 TestB" "0 TestC" > "$work/fourth"
run_parts "$work/list" "$work/fourth" 4
if check_partition "a pin to part 3" "$work/list" &&
  expect_lines "a pin to part 3, part 0" "$work/s0" "ExampleK TestC TestF TestJ" &&
  expect_lines "a pin to part 3, part 1" "$work/s1" "TestA TestG" &&
  expect_lines "a pin to part 3, part 2" "$work/s2" "TestD TestH" &&
  expect_lines "a pin to part 3, part 3" "$work/s3" "TestB TestE TestI" &&
  expect_quiet "a pin to part 3"; then
  pass "a name pinned to the fourth part lands there when there are four"
fi
run_parts "$work/list" "$work/fourth"
if check_partition "a pin to part 3 of three" "$work/list" &&
  expect_lines "a pin to part 3 of three, part 0" "$work/s0" "ExampleK TestC TestD TestG TestJ" &&
  expect_lines "a pin to part 3 of three, part 1" "$work/s1" "TestA TestE TestH" &&
  expect_lines "a pin to part 3 of three, part 2" "$work/s2" "TestB TestF TestI" &&
  expect_quiet "a pin to part 3 of three"; then
  pass "a name pinned to the fourth part goes in turn when there are three"
fi

# A pinned name the list doesn't hold.
cat > "$work/gone" <<'PINS'
0 TestGone
1 TestB
PINS
run_parts "$work/list" "$work/gone"
if check_partition "missing pin" "$work/list" &&
  expect_err "missing pin" "::warning::cli-shard.sh: pinned test TestGone is not in internal/cli; skipped"; then
  if grep -qx TestGone "$work"/s[0-9]; then
    fail "missing pin: TestGone was printed"
  elif ! grep -qx TestB "$work/s1"; then
    fail "missing pin: TestB is not in part 1"
  else
    pass "a pinned name the list doesn't hold warns, is skipped and stops nothing"
  fi
fi

# Malformed and repeated lines.
cat > "$work/bad" <<'PINS'
4 TestA
0
- TestA
0 notatest
1 TestD
0 TestD
0 1 TestE
0 TestF extra
PINS
run_parts "$work/list" "$work/bad"
if check_partition "bad lines" "$work/list" &&
  expect_err "bad lines" "line 1 of the pinned list is not" &&
  expect_err "bad lines" "line 2 of the pinned list is not" &&
  expect_err "bad lines" "line 3 of the pinned list is not" &&
  expect_err "bad lines" "line 4 of the pinned list is not" &&
  expect_err "bad lines" "TestD is pinned twice; line 6 skipped" &&
  expect_err "bad lines" "line 7 of the pinned list is not" &&
  expect_err "bad lines" "line 8 of the pinned list is not"; then
  if ! grep -qx TestD "$work/s1"; then
    fail "bad lines: TestD is not in part 1, where its first line put it"
  else
    pass "malformed and repeated pinned lines warn and put no test in two parts"
  fi
fi

# An unreadable pinned list.
run_parts "$work/list" "$work/no-such-file"
if check_partition "no pinned file" "$work/list" &&
  expect_lines "no pinned file, part 0" "$work/s0" "ExampleK TestC TestF TestI" &&
  expect_err "no pinned file" "cannot read the pinned list"; then
  pass "an unreadable pinned list warns and falls back to the index alone"
fi

# The committed pinned list parses cleanly: run it against a list of its own
# names plus a few others, and expect no warning.
{
  sed -e 's/#.*//' "$committed" | awk 'NF == 2 { print $2 }'
  printf '%s\n' TestZzOther1 TestZzOther2 TestZzOther3
} | LC_ALL=C sort > "$work/committed-list"
pinned_count=$(sed -e 's/#.*//' "$committed" | awk 'NF > 0' | wc -l | tr -d ' ')
for parts in 3 4; do
  run_parts "$work/committed-list" "$committed" "$parts"
  if check_partition "committed list, $parts parts" "$work/committed-list"; then
    if [ "$pinned_count" -eq 0 ]; then
      fail "committed list: no pinned lines found in $committed"
    elif expect_quiet "committed list, $parts parts"; then
      pass "the committed pinned list's $pinned_count lines parse with no warning, $parts parts"
    fi
  fi
done

# Bad arguments.
for args in "" "3 3 $work/list $work/none" "4 4 $work/list $work/none" "- 3 $work/list $work/none" \
  "0 2 $work/list $work/none" "0 5 $work/list $work/none" "0 $work/list $work/none" \
  "0 3 $work/no-such-list $work/none" "0 3 $work/list" "0 3 $work/list $work/none 3"; do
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
