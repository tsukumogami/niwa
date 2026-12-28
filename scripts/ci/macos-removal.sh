#!/usr/bin/env bash
# macos-removal.sh -- internal/removal's tests on macOS, in two halves.
#
# The package came near its limit of 20 minutes there, so its tests run as two
# go test processes in two jobs of macos-unit in .github/workflows/test.yml: one
# half beside internal/cli 3 of 4, the other beside internal/cli 4 of 4. Every
# other job runs none of them. On Linux the package runs whole.
#
# Usage: scripts/ci/macos-removal.sh pick <index> <sorted-list> <pinned-file>
#        scripts/ci/macos-removal.sh run <index> <folder>
#        scripts/ci/macos-removal.sh report <index> <folder>
#
#   <index>        the internal/cli part the job runs, 0 to 3 (CLI_INDEX in
#                  test.yml). 2 and 3 have a half, and for 0 and 1 nothing is
#                  printed and nothing runs.
#   <sorted-list>  internal/removal's top-level test names, one per line, sorted
#   <pinned-file>  "<index> <TestName>" lines
#                  (scripts/ci/removal-pinned-tests.txt); "#" starts a comment
#   <folder>       where run leaves its files for report
#
# "pick" prints the half's names. cli-shard.sh picks them: it splits the list
# in four, and the half beside index 2 is its parts 0 and 2, the one beside index
# 3 its parts 1 and 3. So a pinned test goes to the job its line names, every
# other one goes by its name alone, and a test that's added, renamed or removed
# moves no other. cli-shard.sh's warnings say internal/cli whatever list it's
# given: here they are about internal/removal and <pinned-file>.
#
# "run" lists the tests, checks that the two halves hold each exactly once, and
# runs its own half. It's meant for the background: it prints nothing, and
# leaves go test's exit status and the seconds it took in the folder.
#
# "report" prints what run left, through go-test-report.sh, and one line that
# says how it ended. It exits 1 when the half failed, when it left no result, or
# when the tests that finished aren't the ones on its list: go test passes too
# when it ran fewer than it was asked for.
#
# unit-suite.sh compares the two halves with the whole list on Linux, before any
# test runs. This checks them again because a test can be built on macOS only.
#
# Exit 2 for bad arguments. The macOS runner's /bin/bash is 3.2.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
pkg=internal/removal

usage() {
  echo "usage: macos-removal.sh pick <index> <sorted-list> <pinned-file> | run <index> <folder> | report <index> <folder>" >&2
  exit 2
}

# pick <index> <sorted-list> <pinned-file>
pick() {
  local part
  case "$1" in 2 | 3) ;; *) return 0 ;; esac
  for part in $(($1 - 2)) "$1"; do
    scripts/ci/cli-shard.sh "$part" 4 "$2" "$3" || return
  done | LC_ALL=C sort
}

# run_half <index> <folder>: exits with go test's status, or that of the step
# before it that failed.
run_half() {
  go test -race -list '.*' "./$pkg" > "$2/listed.txt" || { status=$?; cat "$2/listed.txt"; exit "$status"; }
  grep -E '^(Test|Example|Fuzz)' "$2/listed.txt" | LC_ALL=C sort > "$2/all.txt"
  pick 2 "$2/all.txt" scripts/ci/removal-pinned-tests.txt > "$2/half-2.txt"
  pick 3 "$2/all.txt" scripts/ci/removal-pinned-tests.txt > "$2/half-3.txt"
  scripts/ci/check-split.sh "$pkg tests, macOS halves" "$2/all.txt" "$2/half-2.txt" "$2/half-3.txt"
  go test -race -count=1 -timeout 20m -json -run "^($(paste -s -d '|' "$2/half-$1.txt"))\$" "./$pkg" > "$2/test.json"
}

[ "$#" -ge 3 ] || usage
what=$1
index=$2
case "$index" in [0-3]) ;; *) usage ;; esac
case "$what/$#" in
  pick/4)
    pick "$index" "$3" "$4"
    exit
    ;;
  run/3 | report/3) dir=$3 ;;
  *) usage ;;
esac
case "$index" in 2 | 3) ;; *) exit 0 ;; esac

if [ "$what" = run ]; then
  mkdir -p "$dir"
  start=$SECONDS
  # Not "|| status=$?" after the subshell: that would turn -e off inside it.
  set +e
  (
    set -e
    run_half "$index" "$dir"
  ) > "$dir/log.txt" 2>&1
  status=$?
  set -e
  echo "$status $((SECONDS - start))" > "$dir/status.txt"
  exit 0
fi

name="$pkg, the half beside internal/cli $((index + 1)) of 4"
echo
echo "== $name"
cat "$dir/log.txt" || true
if [ -e "$dir/test.json" ]; then
  report=0
  scripts/ci/go-test-report.sh "$dir/test.json" 25 || report=$?
  [ "$report" -eq 0 ] || echo "::warning::the go test report of $pkg didn't work (exit $report)"
fi
echo
status=""
took=""
if [ -e "$dir/status.txt" ]; then read -r status took < "$dir/status.txt" || true; fi
fault=""
if [ "$status" != 0 ]; then
  fault="exit ${status:-unknown: the run left no status}"
elif ! jq -n -R -r '
    inputs | try fromjson catch empty
    | select(type == "object" and (.Test | type) == "string")
    | select(.Action == "pass" or .Action == "fail" or .Action == "skip")
    | .Test | select(contains("/") | not)
  ' "$dir/test.json" > "$dir/finished.txt"; then
  fault="the tests that finished couldn't be read"
elif ! scripts/ci/check-split.sh "$name, asked for and finished" "$dir/half-$index.txt" "$dir/finished.txt"; then
  fault="it didn't run the tests it was given"
fi
if [ -n "$fault" ]; then
  echo "::error::$name: FAILED ($fault)"
  exit 1
fi
echo "$name: passed in $took s, building included"
