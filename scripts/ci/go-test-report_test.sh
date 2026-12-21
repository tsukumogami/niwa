#!/usr/bin/env bash
# go-test-report_test.sh -- checks scripts/ci/go-test-report.sh.
#
# Runs the report on `go test -json` streams written here, shaped as go test
# writes them: a passing run, a failing subtest beside a passing test, a test
# a timeout stopped, a build failure, a stray non-JSON line, the slowest list's
# order and length, a PATH without jq, and bad arguments.
#
# Usage: scripts/ci/go-test-report_test.sh   (exit 0 when every case passes)
# Requires jq and awk, as the report does.

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
report="$root/scripts/ci/go-test-report.sh"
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

# run_report <file> [count]: sets out and status.
run_report() {
  status=0
  out=$(bash "$report" "$@" 2>&1) || status=$?
}

# expect <label> <status> <text that must appear>...
expect() {
  local label=$1 want_status=$2 text
  shift 2
  if [ "$status" -ne "$want_status" ]; then
    fail "$label: exit $status, want $want_status; output: $out"
    return
  fi
  for text in "$@"; do
    if ! printf '%s\n' "$out" | grep -qF -- "$text"; then
      fail "$label: output lacks [$text]; output: $out"
      return
    fi
  done
  pass "$label"
}

# refute <label> <text that must not appear>...
refute() {
  local label=$1 text
  shift
  for text in "$@"; do
    if printf '%s\n' "$out" | grep -qF -- "$text"; then
      fail "$label: output has [$text]; output: $out"
      return
    fi
  done
  pass "$label"
}

# ev <action> <test or -> [output or -] [elapsed]: one go test -json event.
ev() {
  jq -cn --arg a "$1" --arg t "$2" --arg o "${3:--}" --arg e "${4:-}" '
    {Action: $a, Package: "example.com/p"}
    + (if $t == "-" then {} else {Test: $t} end)
    + (if $o == "-" then {} else {Output: ($o + "\n")} end)
    + (if $e == "" then {} else {Elapsed: ($e | tonumber)} end)'
}

# A passing run: package lines only, no test's output.
f="$work/pass.json"
{
  ev start -
  ev run TestA
  ev output TestA "=== RUN   TestA"
  ev output TestA "--- PASS: TestA (1.50s)"
  ev pass TestA - 1.5
  ev run TestB
  ev output TestB "=== RUN   TestB"
  ev pass TestB - 30.25
  ev run TestB/sub
  ev pass TestB/sub - 99
  ev run TestC
  ev pass TestC - 0.1
  ev output - "PASS"
  ev output - "ok  	example.com/p	31.9s"
  ev pass - - 31.9
} >"$f"
run_report "$f"
expect "a passing run prints its package line" 0 "ok  	example.com/p	31.9s" "3 top-level tests finished, 31.9s summed"
refute "a passing run prints no test output" "=== RUN   TestA" "did not finish"
# The slowest list is in descending order and leaves subtests out.
want=$'    30.25s  TestB\n     1.50s  TestA\n     0.10s  TestC'
got=$(printf '%s\n' "$out" | grep -E '^ +[0-9.]+s  Test')
if [ "$got" = "$want" ]; then pass "the slowest list is ordered and holds top-level tests only"; else fail "slowest list: got [$got], want [$want]"; fi
run_report "$f" 2
got=$(printf '%s\n' "$out" | grep -cE '^ +[0-9.]+s  Test')
if [ "$got" = 2 ]; then pass "the slowest list stops at the count"; else fail "slowest list with count 2 has $got lines"; fi

# A failing subtest: its parent's and its own output print, a passing
# sibling's doesn't.
f="$work/fail.json"
{
  ev run TestOK
  ev output TestOK "=== RUN   TestOK"
  ev output TestOK "quiet line from TestOK"
  ev pass TestOK - 2
  ev run TestBad
  ev output TestBad "=== RUN   TestBad"
  ev output TestBad "setup line from TestBad"
  ev run TestBad/case
  ev output TestBad/case "    x_test.go:9: want 1, got 2"
  ev output TestBad/case "--- FAIL: TestBad/case (0.00s)"
  ev fail TestBad/case - 0
  ev output TestBad "--- FAIL: TestBad (0.01s)"
  ev fail TestBad - 0.01
  ev output - "FAIL"
  ev output - "FAIL	example.com/p	2.1s"
  ev fail - - 2.1
} >"$f"
run_report "$f"
expect "a failing test prints its and its subtests' output" 0 "setup line from TestBad" "x_test.go:9: want 1, got 2" "--- FAIL: TestBad (0.01s)" "FAIL	example.com/p	2.1s"
refute "a passing test beside a failure prints nothing" "quiet line from TestOK"
# Output keeps go test's order.
order=$(printf '%s\n' "$out" | grep -oE 'setup line|want 1, got 2|--- FAIL: TestBad \(' | tr '\n' '|')
if [ "$order" = "setup line|want 1, got 2|--- FAIL: TestBad (|" ]; then
  pass "failure output keeps stream order"
else
  fail "failure output out of order: [$order]"
fi

# A timeout: the test that was running has a run event and no end, and the
# panic is attributed to it.
f="$work/timeout.json"
{
  ev run TestFast
  ev pass TestFast - 0.2
  ev run TestHang
  ev output TestHang "=== RUN   TestHang"
  ev output TestHang "panic: test timed out after 20m0s"
  ev output TestHang "	running tests:"
  ev output - "FAIL	example.com/p	1200.1s"
  ev fail - - 1200.1
} >"$f"
run_report "$f"
expect "a timed-out test prints its panic and is named" 0 "panic: test timed out after 20m0s" "Tests that started and did not finish:" "  TestHang" "1 top-level tests finished"

# A build failure: the compiler's lines print.
f="$work/build.json"
{
  printf '%s\n' '{"ImportPath":"example.com/p [example.com/p.test]","Action":"build-output","Output":"# example.com/p [example.com/p.test]\n"}'
  printf '%s\n' '{"ImportPath":"example.com/p [example.com/p.test]","Action":"build-output","Output":"./x_test.go:3:27: undefined: thing\n"}'
  printf '%s\n' '{"ImportPath":"example.com/p [example.com/p.test]","Action":"build-fail"}'
  ev output - "FAIL	example.com/p [build failed]"
  ev fail - -
} >"$f"
run_report "$f"
expect "a build failure prints the compiler's lines" 0 "./x_test.go:3:27: undefined: thing" "FAIL	example.com/p [build failed]" "0 top-level tests finished"

# A line that isn't JSON prints as it is.
f="$work/stray.json"
{
  ev run TestA
  ev pass TestA - 1
  printf '%s\n' "go: some message the go command printed"
} >"$f"
run_report "$f"
expect "a non-JSON line prints as it is" 0 "go: some message the go command printed"

# No jq: the stream prints raw and the script exits 1. The PATH holds every
# program the report needs except jq.
dir="$work/path-nojq"
mkdir -p "$dir"
for prog in bash cat mktemp rm awk; do
  ln -sf "$(command -v "$prog")" "$dir/$prog"
done
status=0
out=$(PATH="$dir" "$dir/bash" "$report" "$work/fail.json" 2>&1) || status=$?
expect "without jq the stream prints raw" 1 "jq not found" '"Output":"    x_test.go:9: want 1, got 2\n"'

# Bad arguments exit 2.
run_report "$work/missing.json"
expect "a missing file exits 2" 2 "usage:"
run_report "$work/pass.json" ten
expect "a count that isn't a number exits 2" 2 "count must be a whole number"

if [ "$failures" -ne 0 ]; then
  echo "go-test-report_test: $failures case(s) failed"
  exit 1
fi
echo "go-test-report_test: all cases passed"
