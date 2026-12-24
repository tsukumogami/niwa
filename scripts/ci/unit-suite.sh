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
# in exactly one part. Nothing else would notice a test that no run picked.
#
# Each half gets its test names in a file, through internal/cli's own test flag
# -test.tests-from (internal/cli/tests_from_test.go): in one -run argument they'd
# outgrow what Linux lets an argument hold. After a half that passed, the tests
# that finished are compared with that file, and a difference fails the half.
#
# All three run even when one fails; the script then exits 1 at the end. The
# last lines give each run's result, how long it took, and the time of its
# slowest package next to the limit. A package that took more than 900 of its
# 1,200 seconds also gets a warning on the job, and so does a time that can't be
# read. Warnings never change the result.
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
warn_seconds=900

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

failed=0
: > "$work/summary"

# finish <run> <fault> <start, in SECONDS> <log>: adds the run's line to the
# summary. The fault is empty for a run that passed. The log holds go test's
# package lines, which give each time.
finish() {
  local result=passed slowest warnings
  if [ -n "$2" ]; then
    result="FAILED ($2)"
    failed=1
    echo "::error::unit-suite.sh: $1 failed"
  fi
  slowest=$(awk -F '\t' '
    /^(ok  |FAIL)\t/ && $3 + 0 > max { max = $3 + 0; pkg = $2 }
    END { if (pkg != "") printf "slowest package %s took %.0f s", pkg, max; else printf "no package time printed" }
  ' "$4")
  printf '%s: %s in %d s; %s, limit %d s for each package\n' \
    "$1" "$result" $((SECONDS - $3)) "$slowest" $((limit_minutes * 60)) >> "$work/summary"
  # Only in a subshell: an error in there, an unset variable too, ends the
  # subshell and not this script, and can't touch the result.
  warnings=$(time_warnings "$1" "$4") ||
    warnings="::warning::unit-suite.sh: $1: the check of its packages' times failed"
  [ -z "$warnings" ] || printf '%s\n' "$warnings"
}

# time_warnings <run> <log>: prints a warning for each package that took more
# than warn_seconds, and one when a package's time can't be read. A cached
# result has no time and needs none: its tests didn't run.
time_warnings() {
  awk -F '\t' -v run="$1" -v warn="$warn_seconds" -v limit=$((limit_minutes * 60)) '
    /^(ok  |FAIL)\t/ {
      lines++
      if ($3 ~ /^[0-9]+(\.[0-9]+)?s/) {
        if ($3 + 0 > warn)
          printf "::warning::unit-suite.sh: %s: package %s took %.1f s; go test stops a package at %d s\n", run, $2, $3, limit
      } else if ($3 !~ /^\(cached\)/) unread++
    }
    END {
      if (!lines)
        printf "::warning::unit-suite.sh: %s: go test printed no package time to compare with the limit of %d s\n", run, limit
      else if (unread)
        printf "::warning::unit-suite.sh: %s: the time of %d of %d packages could not be read to compare with the limit of %d s\n", run, unread, lines, limit
    }
  ' "$2"
}

echo
echo "== every package but internal/cli"
echo "functional suite not run: covered by the functional job"
start=$SECONDS
fault=""
xargs go test -race -timeout "${limit_minutes}m" -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' \
  < "$work/packages-other" | tee "$work/log" || fault="exit $?"
finish "every package but internal/cli" "$fault" "$start" "$work/log"

# finished_tests <go test -json stream>: the top-level tests that passed, failed
# or were skipped, one on each line. A line that isn't JSON holds none.
finished_tests() {
  jq -n -R -r '
    inputs | try fromjson catch empty
    | select(type == "object" and (.Test | type) == "string")
    | select(.Action == "pass" or .Action == "fail" or .Action == "skip")
    | .Test | select(contains("/") | not)
  ' "$1"
}

for half in 1 2; do
  run="internal/cli $half of 2"
  echo
  echo "== $run"
  start=$SECONDS
  fault=""
  go test -race -timeout "${limit_minutes}m" -json ./internal/cli -test.tests-from="$work/tests-$half" > "$work/json" || fault="exit $?"
  # 1 means the report printed the stream raw; past that it printed nothing.
  report=0
  scripts/ci/go-test-report.sh "$work/json" 25 > "$work/log" || report=$?
  cat "$work/log"
  if [ "$report" -gt 1 ]; then
    echo "::warning::go-test-report.sh failed (exit $report); the go test -json stream follows"
    cat "$work/json"
  fi
  # A run that failed may have stopped early, and is a failure as it is.
  if [ -z "$fault" ]; then
    if ! finished_tests "$work/json" > "$work/finished"; then
      fault="the tests that finished couldn't be read"
    elif ! scripts/ci/check-split.sh "$run, asked for and finished" "$work/tests-$half" "$work/finished"; then
      fault="it didn't run the tests it was given"
    fi
  fi
  finish "$run" "$fault" "$start" "$work/log"
done

echo
echo "== unit suite"
cat "$work/summary"
exit "$failed"
