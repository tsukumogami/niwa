#!/usr/bin/env bash
# unit-suite.sh -- runs the race unit suite in five go test runs, or one part.
#
# The local race check calls it without an argument (go-test-race in .claude/
# shirabe-extensions/verification-map.json) and gets all five. Four Linux jobs
# of .github/workflows/test.yml call it with a part each, one of those in
# `parts` below, and together they make the same five runs: the second goes
# along with the third. go test's -timeout applies to each package on its
# own, and internal/cli grew to nearly all of one, so its tests run in parts,
# each with a limit of its own:
#
#   1. every package but internal/cli
#   2. internal/cli's tests that read files below docs/, in cli-docs-tests.txt
#   3. internal/cli 1 of 3    picked by cli-shard.sh, as macOS's four parts are
#   4. internal/cli 2 of 3
#   5. internal/cli 3 of 3
#
# The three thirds run side by side when this process may use eight processors
# or more, and one after the other below that. Each has a TMPDIR of its own. On
# hosted CI each has a job of its own.
#
# The first run leaves out by name the two tests that need the niwa binary;
# the functional suite runs them.
#
# Before any test runs, also in a call for one part, check-split.sh compares all
# the parts with the full list
# of packages and of internal/cli tests, and the script exits 1 unless each is
# in exactly one part. Nothing else would notice a test that no run picked. It
# checks the macOS job's four parts the same way: the same script picks them,
# from the whole list with the tests that read docs/ still in it, and that job
# doesn't check them. (The two halves each part runs in are the other way round:
# only that job checks them.) This script checks the packages of the six macOS
# jobs too:
# macos-packages.sh picks them there and here, from macos-beside-packages.txt,
# the one with a job of its own, and the ones the last job runs alone and the ones
# it runs after that among them.
# internal/removal's tests run there in two halves, beside two of the parts, and
# are compared with its full list here too: macos-removal.sh picks them, there
# and here.
# A name in cli-pinned-tests.txt that internal/cli doesn't have stops the script
# there too: that pin does nothing, and its part's time isn't the one planned.
# The same goes for removal-pinned-tests.txt and internal/removal.
#
# Each part of internal/cli gets its test names in a file, through internal/
# cli's own test flag -test.tests-from (internal/cli/tests_from_test.go): in
# one -run argument they'd outgrow what Linux lets an argument hold. After a
# part that passed, the tests that finished are compared with that file, and a
# difference fails the part.
#
# Of this package, a change to docs/ alone runs only cli-docs-tests.txt locally
# (docs-cli-scan in the verification map), so that list has to hold every test
# that reads there. A third whose tests used a file below docs/ fails, with the
# file named. Go's test log shows it: what the test process itself opened or
# asked about while its tests ran. It doesn't show what a program the tests
# start reads, what is read before the tests run, nor which test it was.
#
# Every run asked for is made even when one fails; the script then exits 1 at
# the end. The
# last lines give each run's result, how long it took, and the time of its
# slowest package next to the limit, so a limit that gets close shows there
# first.
#
# Each part of internal/cli runs with -json through go-test-report.sh, as the
# macOS shards do, for its list of the 25 slowest tests: when a part gets close
# to its limit, that list says which tests to speed up or pin to another part.
# The cost is that a part's output comes only once its go test exits, and
# holds the failed and unfinished tests' output, not a passing test's. Plain go
# test holds a passing package's output back too.
#
# The thirds run side by side from eight processors because that's what was
# measured: on eight cores, in one run each, internal/cli took 428 seconds in
# three parts at once and 936 in one piece. Fewer wasn't tried, and a part that
# shares its processors comes closer to its limit. On macOS each part has a job
# of its own, where its two halves share the processors with each other and with
# what macos-beside-packages.txt names.
#
# The local race check gives the whole script 2700 seconds (timeout_secs in the
# verification map). Measured on 25 December 2026, on six cores with the three
# thirds one after another, it took 1411 seconds: 369 for the other packages, 5
# for the tests that read docs/, and 326, 331 and 339 for the thirds. The
# machine's load was 2 at the start and 11 at its highest. That's one run, with
# some other work on the machine. The map's default of 1800 would cut off a run
# 28% slower than that one, and internal/cli keeps growing.
#
# The caller sets the umask and the environment. Nothing is written in the
# checkout. internal/verificationmap holds a hash of this file, check-split.sh
# and cli-shard.sh without their comments: its failure says what to compare.
#
# Usage: scripts/ci/unit-suite.sh [<part>]
#   <part>  one of `parts` below, such as "internal/cli 2 of 3"

# No -e: one failed run must not stop the others.
set -uo pipefail

limit_minutes=20
side_by_side_from=8
# The parts of internal/cli on macOS. The matrix of macos-unit in test.yml has
# as many, and internal/verificationmap compares the two.
macos_parts=4
# What a call can ask for. The matrix of linux-unit in test.yml has one job for
# each, and internal/verificationmap compares the two.
parts=(
  "other packages"
  "internal/cli 1 of 3"
  "internal/cli 2 of 3"
  "internal/cli 3 of 3"
)

cd "$(dirname "${BASH_SOURCE[0]}")/../.." || exit 1
work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT

stop() {
  echo "::error::unit-suite.sh: $1. No test ran."
  exit 1
}

# An empty argument is refused too: it isn't a call for everything.
only=""
if [ "$#" -gt 0 ]; then
  for part in "${parts[@]}"; do
    if [ "$#" -eq 1 ] && [ "$1" = "$part" ]; then only=$part; fi
  done
  if [ -z "$only" ]; then
    printf 'usage: scripts/ci/unit-suite.sh [<part>], and the parts are:\n'
    printf '  %s\n' "${parts[@]}"
    stop "there is no part [$*]"
  fi
fi

# wanted <part>: whether this call runs it.
wanted() {
  [ -z "$only" ] || [ "$only" = "$1" ]
}

go list ./internal/cli > "$work/packages-cli" || stop "go list failed for internal/cli"
go list ./... > "$work/packages" || stop "go list failed"
grep -v -x -F -f "$work/packages-cli" "$work/packages" > "$work/packages-other"
if ! go test -race -list '.*' ./internal/cli > "$work/listed"; then
  cat "$work/listed"
  stop "internal/cli's tests couldn't be listed"
fi
grep -E '^(Test|Example|Fuzz)' "$work/listed" | LC_ALL=C sort > "$work/tests"
cp scripts/ci/cli-docs-tests.txt "$work/tests-docs" || stop "the list of tests that read docs/ couldn't be read"
grep -v -x -F -f "$work/tests-docs" "$work/tests" > "$work/tests-rest"
for part in 1 2 3; do
  scripts/ci/cli-shard.sh $((part - 1)) 3 "$work/tests-rest" scripts/ci/cli-pinned-tests.txt > "$work/tests-$part" ||
    stop "cli-shard.sh failed for part $part"
done
macos_lists=()
for ((part = 1; part <= macos_parts; part++)); do
  scripts/ci/cli-shard.sh $((part - 1)) "$macos_parts" "$work/tests" scripts/ci/cli-pinned-tests.txt > "$work/macos-$part" ||
    stop "cli-shard.sh failed for macOS part $part"
  macos_lists+=("$work/macos-$part")
done
# The macOS jobs' packages: internal/cli with the ones beside its parts, the two
# runs of the job for the rest, and the one with a job of its own.
cp "$work/packages-cli" "$work/macos-cli-jobs" || stop "internal/cli's name couldn't be copied"
for ((part = 1; part <= macos_parts; part++)); do
  scripts/ci/macos-packages.sh beside $((part - 1)) scripts/ci/macos-beside-packages.txt >> "$work/macos-cli-jobs" ||
    stop "macos-packages.sh failed for macOS part $part, over scripts/ci/macos-beside-packages.txt"
done
# internal/removal, whose halves macos-removal.sh runs beside two of the parts.
# Every call checks them, as it does internal/cli's parts, so every one of the
# Linux unit jobs builds these tests and stops when they don't build.
go list ./internal/removal >> "$work/macos-cli-jobs" || stop "go list failed for internal/removal"
if ! go test -race -list '.*' ./internal/removal > "$work/removal-listed"; then
  cat "$work/removal-listed"
  stop "internal/removal's tests couldn't be listed"
fi
grep -E '^(Test|Example|Fuzz)' "$work/removal-listed" | LC_ALL=C sort > "$work/removal-tests"
removal_lists=()
for ((part = 1; part <= macos_parts; part++)); do
  scripts/ci/macos-removal.sh pick $((part - 1)) "$work/removal-tests" scripts/ci/removal-pinned-tests.txt > "$work/removal-beside-$part" ||
    stop "macos-removal.sh failed for macOS part $part"
  # Only two of the parts have a half beside them.
  [ ! -s "$work/removal-beside-$part" ] || removal_lists+=("$work/removal-beside-$part")
done
[ "${#removal_lists[@]}" -eq 2 ] || stop "internal/removal has ${#removal_lists[@]} macOS halves with tests, not two"
scripts/ci/macos-packages.sh alone "$work/packages-other" scripts/ci/macos-beside-packages.txt > "$work/macos-alone" ||
  stop "macos-packages.sh failed for the packages macOS runs alone"
scripts/ci/macos-packages.sh other "$work/packages-other" scripts/ci/macos-beside-packages.txt > "$work/macos-other" ||
  stop "macos-packages.sh failed for macOS's other packages"
scripts/ci/macos-packages.sh own scripts/ci/macos-beside-packages.txt > "$work/macos-own" ||
  stop "macos-packages.sh failed for the package with a macOS job of its own"

if grep -v -x -F -f "$work/tests" "$work/tests-docs" > "$work/docs-gone"; then
  echo "::error::unit-suite.sh: scripts/ci/cli-docs-tests.txt names tests that internal/cli doesn't have; rename or remove them there:"
  sed 's/^/  /' "$work/docs-gone"
fi
awk '{ sub(/#.*/, "") } NF == 2 { print $2 }' scripts/ci/cli-pinned-tests.txt > "$work/pins" ||
  stop "the list of pinned tests couldn't be read"
if grep -v -x -F -f "$work/tests" "$work/pins" > "$work/pins-gone"; then
  echo "::error::unit-suite.sh: scripts/ci/cli-pinned-tests.txt pins tests that internal/cli doesn't have; change or remove their lines there:"
  sed 's/^/  /' "$work/pins-gone"
fi
awk '{ sub(/#.*/, "") } NF == 2 { print $2 }' scripts/ci/removal-pinned-tests.txt > "$work/removal-pins" ||
  stop "the list of internal/removal's pinned tests couldn't be read"
if grep -v -x -F -f "$work/removal-tests" "$work/removal-pins" > "$work/removal-pins-gone"; then
  echo "::error::unit-suite.sh: scripts/ci/removal-pinned-tests.txt pins tests that internal/removal doesn't have; change or remove their lines there:"
  sed 's/^/  /' "$work/removal-pins-gone"
fi
whole=true
scripts/ci/check-split.sh "packages" "$work/packages" "$work/packages-other" "$work/packages-cli" || whole=false
scripts/ci/check-split.sh "internal/cli tests" \
  "$work/tests" "$work/tests-docs" "$work/tests-1" "$work/tests-2" "$work/tests-3" || whole=false
scripts/ci/check-split.sh "internal/cli tests, macOS parts" \
  "$work/tests" "${macos_lists[@]}" || whole=false
scripts/ci/check-split.sh "internal/removal tests, macOS halves" \
  "$work/removal-tests" "${removal_lists[@]}" || whole=false
if ! scripts/ci/check-split.sh "packages, macOS jobs" "$work/packages" "$work/macos-cli-jobs" "$work/macos-own" "$work/macos-alone" "$work/macos-other"; then
  echo "scripts/ci/macos-beside-packages.txt names the packages that run beside a part, in a job of their own or alone; correct its lines"
  whole=false
fi
[ "$whole" = true ] || stop "the parts don't hold everything exactly once"
[ ! -s "$work/pins-gone" ] || stop "a pinned test is gone"
[ ! -s "$work/removal-pins-gone" ] || stop "a pinned test of internal/removal is gone"

failed=0
: > "$work/summary"

# finish <run> <fault> <seconds it took> <log>: adds the run's line to the
# summary. The fault is empty for a run that passed. The log holds go test's
# package lines, which give each time.
finish() {
  local result=passed slowest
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
    "$1" "$result" "$3" "$slowest" $((limit_minutes * 60)) >> "$work/summary"
}

if wanted "other packages"; then
  echo
  echo "== every package but internal/cli"
  echo "functional suite not run: covered by the functional job"
  start=$SECONDS
  fault=""
  xargs go test -race -timeout "${limit_minutes}m" -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' \
    < "$work/packages-other" | tee "$work/log" || fault="exit $?"
  finish "every package but internal/cli" "$fault" $((SECONDS - start)) "$work/log"
fi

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

# docs_used <Go test log>: the paths below docs/ that aren't folders, one on
# each line. A walk over the checkout lists the folders without reading a
# file. A path in the log is as the test gave it, from the folder the last
# chdir line names, or internal/cli before one. Fails when the file is no
# such log.
docs_used() {
  [ "$(head -n 1 "$1")" = "# test log" ] || return 1
  awk -v root="$PWD" -v real="$(pwd -P)" '
    function clean(path,   parts, n, i, kept, out) {
      n = split(path, parts, "/")
      kept = 0
      for (i = 1; i <= n; i++) {
        if (parts[i] == "" || parts[i] == ".") continue
        if (parts[i] == "..") { if (kept > 0) kept--; continue }
        out[++kept] = parts[i]
      }
      path = ""
      for (i = 1; i <= kept; i++) path = path "/" out[i]
      return path
    }
    BEGIN { dir = root "/internal/cli" }
    /^(open|stat|chdir) / {
      path = substr($0, index($0, " ") + 1)
      if (path !~ /^\//) path = dir "/" path
      path = clean(path)
      if ($1 == "chdir") { dir = path; next }
      if (index(path, root "/docs/") == 1 || index(path, real "/docs/") == 1) print path
    }
  ' "$1" | LC_ALL=C sort -u | while IFS= read -r path; do
    [ -d "$path" ] || printf '%s\n' "$path"
  done
}

# run_part <part>: runs one part of internal/cli and leaves its -json stream,
# test log, exit status and time in $work.
run_part() {
  local start=$SECONDS status=0
  mkdir "$work/tmp-$1"
  TMPDIR="$work/tmp-$1" go test -race -timeout "${limit_minutes}m" -json ./internal/cli \
    -test.tests-from="$work/tests-$1" -test.testlogfile="$work/testlog-$1" > "$work/json-$1" || status=$?
  echo "$status" > "$work/status-$1"
  echo $((SECONDS - start)) > "$work/seconds-$1"
}

# report_part <part> <its name>: prints what run_part left, and checks which
# tests finished and what they read.
report_part() {
  local part=$1 run=$2 json="$work/json-$1" fault="" status="" report=0
  echo
  echo "== $run"
  read -r status < "$work/status-$part"
  [ "$status" = 0 ] || fault="exit ${status:-unknown}"
  # 1 means the report printed the stream raw; past that it printed nothing.
  scripts/ci/go-test-report.sh "$json" 25 > "$work/log" || report=$?
  cat "$work/log"
  if [ "$report" -gt 1 ]; then
    echo "::warning::go-test-report.sh failed (exit $report); the go test -json stream follows"
    cat "$json"
  fi
  # A run that failed may have stopped early, and is a failure as it is.
  if [ -z "$fault" ]; then
    if ! finished_tests "$json" > "$work/finished"; then
      fault="the tests that finished couldn't be read"
    elif ! scripts/ci/check-split.sh "$run, asked for and finished" "$work/tests-$part" "$work/finished"; then
      fault="it didn't run the tests it was given"
    fi
  fi
  if [ -z "$fault" ] && [ "$part" != docs ]; then
    if ! docs_used "$work/testlog-$part" > "$work/docs-used"; then
      fault="what its tests read couldn't be told"
    elif [ -s "$work/docs-used" ]; then
      echo "::error::unit-suite.sh: $run: a test that isn't in scripts/ci/cli-docs-tests.txt uses these files below docs/; add it there. The log can't say which test it was, so search internal/cli's tests for the file:"
      sed 's/^/  /' "$work/docs-used"
      fault="a test outside cli-docs-tests.txt reads docs/"
    fi
  fi
  finish "$run" "$fault" "$(cat "$work/seconds-$part")" "$work/log"
}

# The tests that read docs/ take seconds, so they go along with the first third.
if wanted "internal/cli 1 of 3"; then
  run_part docs
  report_part docs "internal/cli, the tests that read docs/"
fi

if [ -z "$only" ]; then
  # nproc counts the processors this process may use, not the machine's.
  usable=$(nproc 2>/dev/null) || usable=1
  echo
  if [ "$usable" -ge "$side_by_side_from" ]; then
    echo "internal/cli's three parts run side by side: $usable processors to use"
    for part in 1 2 3; do run_part "$part" & done
    wait
    for part in 1 2 3; do report_part "$part" "internal/cli $part of 3"; done
  else
    echo "internal/cli's three parts run one after the other: $usable processors to use, fewer than $side_by_side_from"
    for part in 1 2 3; do
      run_part "$part"
      report_part "$part" "internal/cli $part of 3"
    done
  fi
else
  for part in 1 2 3; do
    if wanted "internal/cli $part of 3"; then
      run_part "$part"
      report_part "$part" "internal/cli $part of 3"
    fi
  done
fi

[ -s "$work/summary" ] || stop "nothing here runs the part [$only]"

echo
echo "== unit suite${only:+, only $only}"
cat "$work/summary"
exit "$failed"
