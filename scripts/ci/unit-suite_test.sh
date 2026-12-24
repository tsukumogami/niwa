#!/usr/bin/env bash
# unit-suite_test.sh -- checks scripts/ci/unit-suite.sh.
#
# Runs a copy of it in a scratch tree, with a stand-in for go that lists five
# tests and three packages, records each test run and fails the ones a case
# names. Checks that the three runs hold every package and every test once,
# that a failed run doesn't stop the others and still fails the script, that
# each run's time and limit are printed, that a selection that loses or repeats
# a test fails before any test runs, that a half can have more names than one
# argument holds, that a half that runs other tests than it was given fails, and
# that a time near the limit or one that can't be read gives a warning, which
# never changes the result.
#
# Usage: scripts/ci/unit-suite_test.sh   (exit 0 when every case passes)

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

tree="$work/tree"
mkdir -p "$tree/scripts/ci" "$work/bin"

cat > "$work/bin/go" <<'EOF'
#!/usr/bin/env bash
# Stand-in for go. FAKE holds what a case sets: fail-list, fail-other,
# fail-<TestName>, skip-<TestName>, more-tests with names beside the five, and
# ran, the names a half runs whatever it was given. Test runs are recorded in
# $FAKE/runs, one line each, a half with the names in its file. time-cli and
# time-other replace what a passing run's last package line gives as its time;
# with an empty one that line is left out.
set -euo pipefail
cli=example.com/niwa/internal/cli
case "$*" in
  "list ./internal/cli") echo "$cli" ;;
  "list ./...") printf '%s\n' example.com/niwa/cmd "$cli" example.com/niwa/internal/cliextra ;;
  "test -race -list .* ./internal/cli")
    if [ -e "$FAKE/fail-list" ]; then
      echo "internal/cli/x.go:1: does not build"
      exit 1
    fi
    printf '%s\n' TestE TestB TestD TestA TestC
    if [ -e "$FAKE/more-tests" ]; then cat "$FAKE/more-tests"; fi
    printf '%s\n' "ok  	$cli	0.01s"
    ;;
  "test -race -timeout 20m -json ./internal/cli -test.tests-from=/"*)
    names=$(cat "${7#-test.tests-from=}")
    echo "${*:1:6}" $names >> "$FAKE/runs"
    if [ -e "$FAKE/ran" ]; then names=$(cat "$FAKE/ran"); fi
    result=ok
    for name in $names; do
      action=pass
      if [ -e "$FAKE/skip-$name" ]; then action=skip; fi
      if [ -e "$FAKE/fail-$name" ]; then
        action=fail
        result=FAIL
      fi
      printf '{"Action":"run","Test":"%s"}\n{"Action":"%s","Test":"%s","Elapsed":1.5}\n' "$name" "$action" "$name"
    done
    if [ "$result" = ok ]; then
      took=601.4s
      if [ -e "$FAKE/time-cli" ]; then took=$(cat "$FAKE/time-cli"); fi
      if [ -n "$took" ]; then printf '{"Action":"output","Output":"ok  \\t%s\\t%s\\n"}\n' "$cli" "$took"; fi
    else
      printf '{"Action":"output","Output":"FAIL\\t%s\\t77.0s\\n"}\n' "$cli"
      exit 1
    fi
    ;;
  "test -race -timeout 20m -skip "*)
    echo "$*" >> "$FAKE/runs"
    if [ -e "$FAKE/fail-other" ]; then
      printf 'FAIL\texample.com/niwa/cmd\t3.2s\n'
      exit 1
    fi
    took=40.0s
    if [ -e "$FAKE/time-other" ]; then took=$(cat "$FAKE/time-other"); fi
    printf 'ok  \texample.com/niwa/cmd\t3.2s\n'
    if [ -n "$took" ]; then printf 'ok  \texample.com/niwa/internal/cliextra\t%s\n' "$took"; fi
    ;;
  *)
    echo "stand-in go: unexpected arguments: $*" >&2
    exit 64
    ;;
esac
EOF
chmod +x "$work/bin/go"

failures=0
fail() {
  echo "FAIL: $1"
  sed 's/^/    /' "$work/out"
  failures=$((failures + 1))
}

# setup [<file>...]: a clean tree, and a clean FAKE holding the named files.
setup() {
  cp "$root"/scripts/ci/{unit-suite,check-split,cli-shard,go-test-report}.sh "$tree/scripts/ci/"
  chmod +x "$tree"/scripts/ci/*.sh
  echo "1 TestA" > "$tree/scripts/ci/cli-pinned-tests.txt"
  rm -rf "$work/fake"
  mkdir "$work/fake"
  : > "$work/fake/runs"
  local f
  for f in "$@"; do : > "$work/fake/$f"; done
}

# suite: runs the copy from another folder; sets status and $work/out. It runs
# it by path, as the job does, so a wrong first line shows here: the hash in
# internal/verificationmap leaves that line out with the comments.
suite() {
  status=0
  (cd "$work" && FAKE="$work/fake" PATH="$work/bin:$PATH" "$tree/scripts/ci/unit-suite.sh") > "$work/out" 2>&1 || status=$?
}

# expect <label> <exit status> <number of test runs> <text>...
expect() {
  local label=$1 want=$2 runs=$3 got text
  shift 3
  got=$(wc -l < "$work/fake/runs" | tr -d ' ')
  if [ "$status" -ne "$want" ]; then
    fail "$label: exit $status, want $want"
    return
  fi
  if [ "$got" -ne "$runs" ]; then
    fail "$label: $got test runs, want $runs"
    return
  fi
  for text in "$@"; do
    if ! grep -qE -- "$text" "$work/out"; then
      fail "$label: the output lacks [$text]"
      return
    fi
  done
  echo "PASS: $label"
}

skip="-skip ^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)\$"

setup
suite
expect "three runs pass, each with its time and its limit" 0 3 \
  '^packages: 2 \+ 1 = 3, each in exactly one part$' \
  '^internal/cli tests: 2 \+ 3 = 5, each in exactly one part$' \
  '^functional suite not run: covered by the functional job$' \
  '^every package but internal/cli: passed in [0-9]+ s; slowest package example.com/niwa/internal/cliextra took 40 s, limit 1200 s for each package$' \
  '^internal/cli 1 of 2: passed in [0-9]+ s; slowest package example.com/niwa/internal/cli took 601 s, limit 1200 s for each package$' \
  '^internal/cli 2 of 2: passed in [0-9]+ s;' \
  '^internal/cli 1 of 2, asked for and finished: 2 = 2, each in exactly one part$' \
  '^internal/cli 2 of 2, asked for and finished: 3 = 3, each in exactly one part$' \
  '^Slowest 25 top-level tests:$'

# The pinned TestA goes to the second half, the rest in turn.
cat > "$work/want" <<EOF
test -race -timeout 20m $skip example.com/niwa/cmd example.com/niwa/internal/cliextra
test -race -timeout 20m -json ./internal/cli TestB TestD
test -race -timeout 20m -json ./internal/cli TestA TestC TestE
EOF
if diff "$work/want" "$work/fake/runs" > "$work/out"; then
  echo "PASS: the runs hold every package and every test once"
else
  fail "the runs hold every package and every test once"
fi

setup fail-other
suite
expect "a failure in the first run doesn't stop the halves" 1 3 \
  '^::error::unit-suite.sh: every package but internal/cli failed$' \
  '^every package but internal/cli: FAILED' \
  '^internal/cli 1 of 2: passed' \
  '^internal/cli 2 of 2: passed'

setup fail-TestB
suite
expect "a failure in the first half doesn't stop the second" 1 3 \
  '^every package but internal/cli: passed' \
  '^internal/cli 1 of 2: FAILED \(exit 1\) in [0-9]+ s; slowest package example.com/niwa/internal/cli took 77 s' \
  '^internal/cli 2 of 2: passed'

setup fail-TestC
suite
expect "a failure in the last run fails the script" 1 3 \
  '^internal/cli 1 of 2: passed' \
  '^internal/cli 2 of 2: FAILED'

setup fail-list
suite
expect "internal/cli that doesn't build stops it" 1 0 \
  'does not build' \
  "^::error::unit-suite.sh: internal/cli's tests couldn't be listed. No test ran.$"

# select_first <TestName>...: replaces cli-shard.sh with a selection that picks
# these for the first half, and always TestA, TestC and TestE for the second.
select_first() {
  printf '%s\n' "$@" > "$work/fake/half-0"
  printf '%s\n' TestA TestC TestE > "$work/fake/half-1"
  cat > "$tree/scripts/ci/cli-shard.sh" <<'EOF'
#!/bin/sh
cat "$FAKE/half-$1"
EOF
}

setup
select_first TestB
suite
expect "a test in neither half fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: no part has these:$' \
  '^  TestD$' \
  'No test ran.$'

setup
select_first TestB TestC TestD
suite
expect "a test in both halves fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: the parts have these more than once:$' \
  '^  TestC$'

setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/cli-shard.sh"
suite
expect "a selection that fails stops it" 1 0 'cli-shard.sh failed for half 1. No test ran.$'

setup
select_first TestB
: > "$work/fake/half-0"
suite
expect "an empty half fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: the part tests-1 is empty$' \
  'No test ran.$'

# 4,000 more names of 79 bytes: each half's come to about 160,000, and Linux
# lets one argument hold 131,071.
setup
awk 'BEGIN { for (i = 0; i < 4000; i++) printf "TestZ%04d%070d\n", i, 0 }' > "$work/fake/more-tests"
suite
expect "names past what one argument holds run" 0 3 \
  '^internal/cli 1 of 2, asked for and finished: 2002 = 2002, each in exactly one part$' \
  '^internal/cli 2 of 2, asked for and finished: 2003 = 2003, each in exactly one part$'

setup skip-TestB
suite
expect "a skipped test counts as run" 0 3 '^internal/cli 1 of 2: passed'

# As when the flag stops doing anything: go test runs everything and passes.
setup
printf '%s\n' TestA TestB TestC TestD TestE > "$work/fake/ran"
suite
expect "a half that runs more than its tests fails" 1 3 \
  '^::error::check-split.sh: internal/cli 1 of 2, asked for and finished: the full list lacks these:$' \
  '^  TestA$' \
  "^internal/cli 1 of 2: FAILED \\(it didn't run the tests it was given\\)" \
  "^internal/cli 2 of 2: FAILED \\(it didn't run the tests it was given\\)"

setup
echo TestB > "$work/fake/ran"
suite
expect "a half that leaves a test out fails" 1 3 \
  '^::error::check-split.sh: internal/cli 1 of 2, asked for and finished: no part has these:$' \
  '^  TestD$' \
  '^internal/cli 1 of 2: FAILED'

setup ran
suite
expect "a half that runs nothing fails" 1 3 \
  '^::error::check-split.sh: internal/cli 1 of 2, asked for and finished: the part finished is empty$' \
  '^internal/cli 1 of 2: FAILED'

setup
printf '#!/bin/sh\nexit 5\n' > "$work/bin/jq"
chmod +x "$work/bin/jq"
suite
rm "$work/bin/jq"
expect "a half whose finished tests can't be read fails" 1 3 \
  "^internal/cli 1 of 2: FAILED \\(the tests that finished couldn't be read\\)" \
  "^internal/cli 2 of 2: FAILED \\(the tests that finished couldn't be read\\)"

# The report only prints: its failure must not hide or change a result.
setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/go-test-report.sh"
suite
expect "a report that fails leaves the stream and the result" 0 3 \
  '^::warning::go-test-report.sh failed \(exit 2\)' \
  '"Action":"pass","Test":"TestB"' \
  '^internal/cli 1 of 2: passed in [0-9]+ s; no package time printed'

# expect_warnings <label> <exit status> [<line>...]: the suite ran all three
# runs, exited so, and its warnings are exactly these lines.
expect_warnings() {
  local label=$1 want=$2
  shift 2
  if [ "$status" -ne "$want" ] || [ "$(wc -l < "$work/fake/runs")" -ne 3 ]; then
    fail "$label: exit $status, want $want, with three test runs"
    return
  fi
  grep '^::warning::' "$work/out" > "$work/warnings" || true
  if [ $# -gt 0 ]; then printf '%s\n' "$@"; fi > "$work/want"
  if ! diff "$work/want" "$work/warnings" > "$work/diff"; then
    cat "$work/diff" >> "$work/out"
    fail "$label: other warnings than expected, see the end"
    return
  fi
  echo "PASS: $label"
}

warning="::warning::unit-suite.sh:"
other="every package but internal/cli"
cli=example.com/niwa/internal/cli

setup
echo 900.0s > "$work/fake/time-cli"
echo "(cached)" > "$work/fake/time-other"
suite
expect_warnings "900 seconds and a cached result give no warning" 0

setup
echo 900.1s > "$work/fake/time-cli"
echo 1100.0s > "$work/fake/time-other"
suite
expect_warnings "a package past 900 seconds gives a warning in every run" 0 \
  "$warning $other: package ${cli}extra took 1100.0 s; go test stops a package at 1200 s" \
  "$warning internal/cli 1 of 2: package $cli took 900.1 s; go test stops a package at 1200 s" \
  "$warning internal/cli 2 of 2: package $cli took 900.1 s; go test stops a package at 1200 s"

setup
echo "15m1s" > "$work/fake/time-cli"
echo "soon" > "$work/fake/time-other"
suite
expect_warnings "a time that can't be read says so" 0 \
  "$warning $other: the time of 1 of 2 packages could not be read to compare with the limit of 1200 s" \
  "$warning internal/cli 1 of 2: the time of 1 of 1 packages could not be read to compare with the limit of 1200 s" \
  "$warning internal/cli 2 of 2: the time of 1 of 1 packages could not be read to compare with the limit of 1200 s"

setup time-cli
suite
expect_warnings "no package line at all says so" 0 \
  "$warning internal/cli 1 of 2: go test printed no package time to compare with the limit of 1200 s" \
  "$warning internal/cli 2 of 2: go test printed no package time to compare with the limit of 1200 s"

# An awk that fails only for the warnings: the other scripts need theirs.
awk=$(command -v awk)
cat > "$work/bin/awk" <<EOF
#!/bin/sh
case "\$*" in *warn=*) exit 3 ;; esac
exec "$awk" "\$@"
EOF
chmod +x "$work/bin/awk"
broken=("$warning $other: the check of its packages' times failed"
  "$warning internal/cli 1 of 2: the check of its packages' times failed"
  "$warning internal/cli 2 of 2: the check of its packages' times failed")
setup
suite
expect_warnings "warnings that fail leave a green run green" 0 "${broken[@]}"
setup fail-TestB
suite
expect_warnings "warnings that fail leave a red run red" 1 "${broken[@]}"
rm "$work/bin/awk"

# The same for an error that ends the shell it happens in.
setup
sed 's/^warn_seconds=.*//' "$root/scripts/ci/unit-suite.sh" > "$tree/scripts/ci/unit-suite.sh"
suite
expect_warnings "an unset variable in the warnings leaves a green run green" 0 "${broken[@]}"

if [ "$failures" -ne 0 ]; then
  echo "unit-suite_test: $failures case(s) failed"
  exit 1
fi
echo "unit-suite_test: all cases passed"
