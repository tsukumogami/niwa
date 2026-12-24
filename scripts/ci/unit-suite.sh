#!/usr/bin/env bash
# unit-suite.sh -- runs the whole race unit suite in three go test runs.
#
# The Linux test job calls it (.github/workflows/test.yml). go test's -timeout
# applies to each package on its own, and internal/cli grew to nearly all of
# one, so its tests run in two halves, each with a limit of its own:
#
#   1. every package but internal/cli
#   2. internal/cli 1 of 2    picked by cli-shard.sh, as the macOS shards are
#   3. internal/cli 2 of 2
#
# The first run leaves out by name the two tests that need the niwa binary;
# the functional suite runs them.
#
# Before any test runs, check-split.sh compares the parts with the full list
# of packages and of internal/cli tests, and the script exits 1 unless each is
# in exactly one part. Nothing else would notice a test that no run picked. It
# also exits 1 there when a half's test names get too long for one argument.
#
# All three run even when one fails; the script then exits 1 at the end. The
# last lines give each run's result, how long it took, and the time of its
# slowest package next to the limit, so a limit that gets close shows there
# first.
#
# Each half of internal/cli runs with -json through go-test-report.sh, as the
# macOS shards do, for its list of the 25 slowest tests: when a half gets close
# to its limit, that list says which tests to speed up or pin to the other
# half. The cost is that a half's output comes only once its go test exits,
# and holds the failed and unfinished tests' output, not a passing test's.
# Plain go test holds a passing package's output back too.
#
# The caller sets the umask and the environment. Nothing is written in the
# checkout. internal/verificationmap holds a hash of this file, check-split.sh
# and cli-shard.sh without their comments: its failure says what to compare.
#
# Usage: scripts/ci/unit-suite.sh

# No -e: one failed run must not stop the others.
set -uo pipefail

limit_minutes=20
# The most one argument can hold on Linux (MAX_ARG_STRLEN). Each half's test
# names go to go test in one, and past this the run fails to start. The script
# stops at names_max, short of it: tests get added all the time, and splitting
# the suite further takes a while.
arg_max=131072
names_max=120000

cd "$(dirname "${BASH_SOURCE[0]}")/../.." || exit 1
work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT

stop() {
  echo "::error::unit-suite.sh: $1. No test ran."
  exit 1
}

go list ./internal/cli > "$work/packages-cli" || stop "go list failed for internal/cli"
go list ./... > "$work/packages" || stop "go list failed"
grep -v -x -F -f "$work/packages-cli" "$work/packages" > "$work/packages-other"
if ! go test -race -list '.*' ./internal/cli > "$work/listed"; then
  cat "$work/listed"
  stop "internal/cli's tests couldn't be listed"
fi
grep -E '^(Test|Example|Fuzz)' "$work/listed" | LC_ALL=C sort > "$work/tests"
for half in 1 2; do
  scripts/ci/cli-shard.sh $((half - 1)) "$work/tests" scripts/ci/cli-pinned-tests.txt > "$work/tests-$half" ||
    stop "cli-shard.sh failed for half $half"
done

whole=true
scripts/ci/check-split.sh "packages" "$work/packages" "$work/packages-other" "$work/packages-cli" || whole=false
scripts/ci/check-split.sh "internal/cli tests" "$work/tests" "$work/tests-1" "$work/tests-2" || whole=false
[ "$whole" = true ] || stop "the parts don't hold everything exactly once"

# names holds the -run argument that picks each half's tests, and names_size
# its length in bytes, which ${#names[half]} wouldn't give in every locale.
names=()
names_size=()
for half in 1 2; do
  names[half]="^($(paste -s -d '|' "$work/tests-$half"))\$"
  names_size[half]=$(($(printf '%s' "${names[half]}" | wc -c)))
  [ "${names_size[half]}" -lt "$names_max" ] ||
    stop "internal/cli $half of 2: the test names take ${names_size[half]} bytes, and this stops at $names_max of the $arg_max one argument can hold: split internal/cli into more than two parts"
done

failed=0
: > "$work/summary"

# finish <run> <exit status> <start, in SECONDS> <log>: adds the run's line to
# the summary. The log holds go test's package lines, which give each time.
finish() {
  local result=passed slowest
  if [ "$2" -ne 0 ]; then
    result="FAILED (exit $2)"
    failed=1
    echo "::error::unit-suite.sh: $1 failed"
  fi
  slowest=$(awk -F '\t' '
    /^(ok  |FAIL)\t/ && $3 + 0 > max { max = $3 + 0; pkg = $2 }
    END { if (pkg != "") printf "slowest package %s took %.0f s", pkg, max; else printf "no package time printed" }
  ' "$4")
  printf '%s: %s in %d s; %s, limit %d s for each package\n' \
    "$1" "$result" $((SECONDS - $3)) "$slowest" $((limit_minutes * 60)) >> "$work/summary"
}

echo
echo "== every package but internal/cli"
echo "functional suite not run: covered by the functional job"
start=$SECONDS
status=0
xargs go test -race -timeout "${limit_minutes}m" -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' \
  < "$work/packages-other" | tee "$work/log" || status=$?
finish "every package but internal/cli" "$status" "$start" "$work/log"

for half in 1 2; do
  run="internal/cli $half of 2"
  echo
  echo "== $run: the test names take ${names_size[half]} of the $arg_max bytes one argument can hold"
  start=$SECONDS
  status=0
  go test -race -timeout "${limit_minutes}m" -json -run "${names[half]}" ./internal/cli > "$work/json" || status=$?
  # 1 means the report printed the stream raw; past that it printed nothing.
  report=0
  scripts/ci/go-test-report.sh "$work/json" 25 > "$work/log" || report=$?
  cat "$work/log"
  if [ "$report" -gt 1 ]; then
    echo "::warning::go-test-report.sh failed (exit $report); the go test -json stream follows"
    cat "$work/json"
  fi
  finish "$run" "$status" "$start" "$work/log"
done

echo
echo "== unit suite"
cat "$work/summary"
exit "$failed"
