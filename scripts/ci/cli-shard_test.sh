#!/usr/bin/env bash
# cli-shard_test.sh -- checks scripts/ci/cli-shard.sh.
#
# Runs the selection on lists written here: three parts, and four, partition a
# sample list with no gaps or overlaps, pinned names land in their part, the
# rest go where their names put them, which is written out here so that every awk
# has to agree, a test that's added, renamed or removed and a pin that's added or
# removed move no other test, a name pinned to the fourth of three parts goes by
# its name too, a pinned name the list doesn't hold warns and is skipped,
# malformed and repeated lines warn without putting a test in two parts, an
# unreadable pinned list falls back to the names alone, the committed pinned list
# parses cleanly and splits with nothing lost, and bad arguments exit 2. The two
# halves of each part of four are checked the same way: they hold the part's names
# once, by the names or by their pins, and nothing in the lists moves another test
# from one half to the other.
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

# run_halves <list> <pinned>: writes the halves of each part of four to $work/s0a,
# $work/s0b, $work/s1a and so on, with the parts beside them as run_parts does.
run_halves() {
  local index
  run_parts "$1" "$2" 4
  rm -f "$work"/s[0-9][ab] "$work"/err[0-9][ab]
  for index in 0a 0b 1a 1b 2a 2b 3a 3b; do
    bash "$shard" "$index" 4 "$1" "$2" > "$work/s$index" 2> "$work/err$index" || st=1
  done
}

# check_halves <label> <list>: the parts partition the list, and the two halves
# of each hold its names once, in the list's order.
check_halves() {
  local i
  check_partition "$1" "$2" || return 1
  for i in 0 1 2 3; do
    if ! diff "$work/s$i" <(LC_ALL=C sort "$work/s${i}a" "$work/s${i}b") > "$work/diff"; then
      fail "$1: the halves don't partition part $i (< missing, > extra or repeated): $(cat "$work/diff")"
      return 1
    fi
  done
  return 0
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

# The names alone, with an empty pinned list. These parts are fixed: an awk that
# computes another number for a name fails here.
: > "$work/none"
run_parts "$work/list" "$work/none"
if check_partition "no pins" "$work/list" &&
  expect_lines "no pins, part 0" "$work/s0" "TestC TestF TestI" &&
  expect_lines "no pins, part 1" "$work/s1" "ExampleK TestA TestD TestG TestJ" &&
  expect_lines "no pins, part 2" "$work/s2" "TestB TestE TestH" &&
  expect_quiet "no pins"; then
  pass "with an empty pinned list every name goes by itself"
fi

# The same in four parts.
run_parts "$work/list" "$work/none" 4
if check_partition "no pins, four parts" "$work/list" &&
  expect_lines "no pins, part 0 of four" "$work/s0" "ExampleK TestA TestE TestI" &&
  expect_lines "no pins, part 1 of four" "$work/s1" "TestB TestF TestJ" &&
  expect_lines "no pins, part 2 of four" "$work/s2" "TestC TestG" &&
  expect_lines "no pins, part 3 of four" "$work/s3" "TestD TestH" &&
  expect_quiet "no pins, four parts"; then
  pass "so it does with four parts"
fi

# Longer names, with digits, an underscore and a letter outside ASCII, which
# counts for nothing: TestCafé_9 goes where TestCaf_9 goes.
printf '%s\n' FuzzReadName TestApplyCmd_HasInstanceFlag TestBuildAuditAuthRows_Empty TestCaf_9 TestCafé_9 TestReap_StepBudget \
  TestSourceInspect_GzipBombRejected TestWatchCallers_Discard Test_9 | LC_ALL=C sort > "$work/long"
run_parts "$work/long" "$work/none"
if check_partition "longer names" "$work/long" &&
  expect_lines "longer names, part 0" "$work/s0" "TestApplyCmd_HasInstanceFlag TestBuildAuditAuthRows_Empty" &&
  expect_lines "longer names, part 1" "$work/s1" "TestWatchCallers_Discard Test_9" &&
  expect_lines "longer names, part 2" "$work/s2" "FuzzReadName TestCaf_9 TestCafé_9 TestReap_StepBudget TestSourceInspect_GzipBombRejected"; then
  pass "longer names land in their fixed parts of three"
fi
run_parts "$work/long" "$work/none" 4
if check_partition "longer names, four parts" "$work/long" &&
  expect_lines "longer names, part 0 of four" "$work/s0" "TestApplyCmd_HasInstanceFlag" &&
  expect_lines "longer names, part 1 of four" "$work/s1" "FuzzReadName TestBuildAuditAuthRows_Empty Test_9" &&
  expect_lines "longer names, part 2 of four" "$work/s2" "TestSourceInspect_GzipBombRejected TestWatchCallers_Discard" &&
  expect_lines "longer names, part 3 of four" "$work/s3" "TestCaf_9 TestCafé_9 TestReap_StepBudget"; then
  pass "longer names land in their fixed parts of four"
fi

# The halves of the four parts, by the names alone: fixed like the parts.
run_halves "$work/long" "$work/none"
if check_halves "longer names, halves" "$work/long" &&
  expect_lines "longer names, half 0a" "$work/s0a" "TestApplyCmd_HasInstanceFlag" &&
  expect_lines "longer names, half 0b" "$work/s0b" "" &&
  expect_lines "longer names, half 1a" "$work/s1a" "TestBuildAuditAuthRows_Empty" &&
  expect_lines "longer names, half 1b" "$work/s1b" "FuzzReadName Test_9" &&
  expect_lines "longer names, half 2a" "$work/s2a" "TestWatchCallers_Discard" &&
  expect_lines "longer names, half 2b" "$work/s2b" "TestSourceInspect_GzipBombRejected" &&
  expect_lines "longer names, half 3a" "$work/s3a" "" &&
  expect_lines "longer names, half 3b" "$work/s3b" "TestCaf_9 TestCafé_9 TestReap_StepBudget"; then
  pass "longer names land in their fixed halves"
fi

# Pins to a half: TestB and TestF to 0a, TestC to 0b, TestD to part 0 alone,
# where its name gives the half.
printf '%s\n' "0a TestB" "0b TestC" "0a TestF" "0 TestD" > "$work/half-pins"
run_halves "$work/list" "$work/half-pins"
if check_halves "pins to a half" "$work/list" &&
  expect_lines "pins to a half, part 0" "$work/s0" "ExampleK TestA TestB TestC TestD TestE TestF TestI" &&
  expect_lines "pins to a half, half 0a" "$work/s0a" "ExampleK TestB TestE TestF" &&
  expect_lines "pins to a half, half 0b" "$work/s0b" "TestA TestC TestD TestI" &&
  expect_quiet "pins to a half"; then
  pass "a name pinned to a half lands there, and one pinned to a part goes to the half its name gives"
fi
# Three parts have no halves: such a pin gives the part there.
run_parts "$work/list" "$work/half-pins"
if check_partition "pins to a half, three parts" "$work/list" &&
  expect_lines "pins to a half, part 0 of three" "$work/s0" "TestB TestC TestD TestF TestI" &&
  expect_quiet "pins to a half, three parts"; then
  pass "a pin to a half gives the part when there are three"
fi

# Pins: TestB to 0, TestC to 1, TestD and TestH to 2. The rest are ExampleK
# TestA TestE TestF TestG TestI TestJ, each by its name.
cat > "$work/pins" <<'PINS'
# a comment line
0 TestB   # trailing comment
  1 TestC
2 TestH
2 TestD
PINS
run_parts "$work/list" "$work/pins"
if check_partition "pins" "$work/list" &&
  expect_lines "pins, part 0" "$work/s0" "TestB TestF TestI" &&
  expect_lines "pins, part 1" "$work/s1" "ExampleK TestA TestC TestG TestJ" &&
  expect_lines "pins, part 2" "$work/s2" "TestD TestE TestH" &&
  expect_quiet "pins"; then
  pass "pinned names land in their part and the rest where they were without pins"
fi

# parts_of <list> <pinned> <parts>: every name with its part, of four with its
# half too, sorted, on stdout.
parts_of() {
  local index indexes="0 1 2"
  if [ "$3" -eq 4 ]; then indexes="0a 0b 1a 1b 2a 2b 3a 3b"; fi
  for index in $indexes; do
    bash "$shard" "$index" "$3" "$1" "$2" 2> /dev/null | awk -v index_="$index" '{ print $0, index_ }'
  done | LC_ALL=C sort
}

# expect_unmoved <label> <parts> <list> <pinned> <changed name>...: the list and
# pins give every name the part it has in $work/list with $work/pins, the changed
# names left out on both sides.
expect_unmoved() {
  local label=$1 parts=$2 list=$3 pinned=$4 name
  shift 4
  parts_of "$work/list" "$work/pins" "$parts" > "$work/before"
  parts_of "$list" "$pinned" "$parts" > "$work/after"
  for name in "$@"; do
    awk -v name="$name" '$1 != name' "$work/before" > "$work/kept" && mv "$work/kept" "$work/before"
    awk -v name="$name" '$1 != name' "$work/after" > "$work/kept" && mv "$work/kept" "$work/after"
  done
  if [ ! -s "$work/before" ]; then
    fail "$label, $parts parts: no name is left to compare"
  elif ! diff "$work/before" "$work/after" > "$work/diff"; then
    fail "$label, $parts parts: other tests moved: $(paste -s -d ' ' "$work/diff")"
  else
    pass "$label moves no other test, $parts parts"
  fi
}

# A test that comes, goes or gets another name, and a pin that does. TestAa and
# ExampleA sort before most of the list, where an index would shift the rest.
{ cat "$work/list"; echo TestAa; } | LC_ALL=C sort > "$work/added"
grep -vx TestA "$work/list" > "$work/removed"
{ grep -vx TestJ "$work/list"; echo ExampleA; } | LC_ALL=C sort > "$work/renamed"
{ cat "$work/pins"; echo "0 TestA"; } > "$work/pin-added"
grep -v TestC "$work/pins" > "$work/pin-removed"
for parts in 3 4; do
  expect_unmoved "a test that's added" "$parts" "$work/added" "$work/pins" TestAa
  expect_unmoved "a test that's removed" "$parts" "$work/removed" "$work/pins" TestA
  expect_unmoved "a test that's renamed" "$parts" "$work/renamed" "$work/pins" TestJ ExampleA
  expect_unmoved "a pin that's added" "$parts" "$work/list" "$work/pin-added" TestA
  expect_unmoved "a pin that's removed" "$parts" "$work/list" "$work/pin-removed" TestC
done

# A pin to the fourth part. With four, TestB is in it and the rest go by their
# names. With three, TestB goes by its name as if it had no pin.
printf '%s\n' "3 TestB" "0 TestC" > "$work/fourth"
run_parts "$work/list" "$work/fourth" 4
if check_partition "a pin to part 3" "$work/list" &&
  expect_lines "a pin to part 3, part 0" "$work/s0" "ExampleK TestA TestC TestE TestI" &&
  expect_lines "a pin to part 3, part 1" "$work/s1" "TestF TestJ" &&
  expect_lines "a pin to part 3, part 2" "$work/s2" "TestG" &&
  expect_lines "a pin to part 3, part 3" "$work/s3" "TestB TestD TestH" &&
  expect_quiet "a pin to part 3"; then
  pass "a name pinned to the fourth part lands there when there are four"
fi
run_parts "$work/list" "$work/fourth"
if check_partition "a pin to part 3 of three" "$work/list" &&
  expect_lines "a pin to part 3 of three, part 0" "$work/s0" "TestC TestF TestI" &&
  expect_lines "a pin to part 3 of three, part 1" "$work/s1" "ExampleK TestA TestD TestG TestJ" &&
  expect_lines "a pin to part 3 of three, part 2" "$work/s2" "TestB TestE TestH" &&
  expect_quiet "a pin to part 3 of three"; then
  pass "a name pinned to the fourth part goes by its name when there are three"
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
0c TestA
a TestA
0ab TestA
PINS
run_parts "$work/list" "$work/bad"
if check_partition "bad lines" "$work/list" &&
  expect_err "bad lines" "line 1 of the pinned list is not" &&
  expect_err "bad lines" "line 2 of the pinned list is not" &&
  expect_err "bad lines" "line 3 of the pinned list is not" &&
  expect_err "bad lines" "line 4 of the pinned list is not" &&
  expect_err "bad lines" "TestD is pinned twice; line 6 skipped" &&
  expect_err "bad lines" "line 7 of the pinned list is not" &&
  expect_err "bad lines" "line 8 of the pinned list is not" &&
  expect_err "bad lines" "line 9 of the pinned list is not" &&
  expect_err "bad lines" "line 10 of the pinned list is not" &&
  expect_err "bad lines" "line 11 of the pinned list is not"; then
  if ! grep -qx TestD "$work/s1"; then
    fail "bad lines: TestD is not in part 1, where its first line put it"
  else
    pass "malformed and repeated pinned lines warn and put no test in two parts"
  fi
fi

# An unreadable pinned list.
run_parts "$work/list" "$work/no-such-file"
if check_partition "no pinned file" "$work/list" &&
  expect_lines "no pinned file, part 0" "$work/s0" "TestC TestF TestI" &&
  expect_err "no pinned file" "cannot read the pinned list"; then
  pass "an unreadable pinned list warns and falls back to the names alone"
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

run_halves "$work/committed-list" "$committed"
if check_halves "committed list, halves" "$work/committed-list" &&
  expect_quiet "committed list, halves"; then
  pass "the committed pinned list splits in halves with nothing lost"
fi

# The unit the committed list's header describes is in one half.
sed -n -e 's/^\([0-3][ab]*\) .*# unit;.*/\1/p' "$committed" | LC_ALL=C sort | uniq -c > "$work/unit"
# A test added to it later makes the count larger, never smaller.
if [ "$(wc -l < "$work/unit" | tr -d ' ')" -ne 1 ] || ! awk '$1 < 5 || $2 !~ /^[0-3][ab]$/ { exit 1 }' "$work/unit"; then
  fail "the unit's lines, five or more, don't name one half: $(paste -s -d ' ' "$work/unit")"
else
  pass "the unit's lines name one half"
fi

# Bad arguments.
for args in "" "3 3 $work/list $work/none" "4 4 $work/list $work/none" "- 3 $work/list $work/none" \
  "0c 4 $work/list $work/none" "4a 4 $work/list $work/none" "a 4 $work/list $work/none" "0ab 4 $work/list $work/none" \
  "0a 3 $work/list $work/none" "0 2 $work/list $work/none" "0 5 $work/list $work/none" "0 $work/list $work/none" \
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
