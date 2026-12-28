#!/usr/bin/env bash
# macos-removal_test.sh -- checks scripts/ci/macos-removal.sh.
#
# The two halves hold every name of a list once and the other parts none, a
# pinned test goes to the job its line names, and a test or a pin that's added
# or removed moves no other. With a stand-in for go: a half runs its own tests
# with the package's usual limit, a half that failed, left no result, or finished
# other tests than its list has makes the report fail, a test in no half or in
# both stops it before any test runs, and jobs 1 and 2 run nothing. The
# committed list of pinned tests parses cleanly, and bad arguments exit 2.
#
# Usage: scripts/ci/macos-removal_test.sh   (exit 0 when every case passes)
# Requires jq, as the report does.

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
tree="$work/tree"
mkdir -p "$tree/scripts/ci" "$work/bin"

cat > "$work/bin/go" <<'GO'
#!/usr/bin/env bash
# Stand-in for go. FAKE holds what a case sets: tests, the names the package
# lists; list-exit; ran, the tests that finish whatever was asked for; failing,
# one that fails; and killed, which ends the shell that called this one. Each
# test run is recorded in $FAKE/runs.
set -euo pipefail
pkg=example.com/niwa/internal/removal
case "$*" in
  "test -race -list .* ./internal/removal")
    cat "$FAKE/tests"
    printf 'ok  \t%s\t0.01s\n' "$pkg"
    if [ -e "$FAKE/list-exit" ]; then exit "$(cat "$FAKE/list-exit")"; fi
    ;;
  "test -race -count=1 -timeout 20m -json -run ^("*")\$ ./internal/removal")
    names=${8#^(}
    names=${names%)\$}
    echo "$names" >> "$FAKE/runs"
    if [ -e "$FAKE/killed" ]; then
      kill -9 "$PPID"
      exit 1
    fi
    if [ -e "$FAKE/ran" ]; then names=$(paste -s -d '|' "$FAKE/ran"); fi
    failing=$(cat "$FAKE/failing" 2>/dev/null || true)
    result=0
    for name in ${names//|/ }; do
      action=pass
      if [ "$name" = "$failing" ]; then
        action=fail
        result=1
        printf '{"Action":"output","Test":"%s","Output":"it says why\\n"}\n' "$name"
      elif [ "$name" = TestSkips ]; then
        action=skip
      fi
      printf '{"Action":"pass","Test":"%s/sub","Elapsed":1}\n{"Action":"%s","Test":"%s","Elapsed":1.5}\n' "$name" "$action" "$name"
    done
    if [ "$result" = 0 ]; then printf '{"Action":"output","Output":"ok  \\t%s\\t401.4s\\n"}\n' "$pkg"; fi
    exit "$result"
    ;;
  *)
    echo "stand-in go: unexpected arguments: $*" >&2
    exit 64
    ;;
esac
GO
chmod +x "$work/bin/go"

failures=0
fail() {
  echo "FAIL: $1"
  sed 's/^/    /' "$work/out"
  failures=$((failures + 1))
}

# setup: a clean tree and a clean FAKE. Of the tests, TestB is pinned to job 4
# and TestSkips to job 3.
setup() {
  cp "$root"/scripts/ci/{macos-removal,cli-shard,check-split,go-test-report}.sh "$tree/scripts/ci/"
  printf '%s\n' "# a comment" "3 TestB # 12 s" "2 TestSkips" > "$tree/scripts/ci/removal-pinned-tests.txt"
  rm -rf "$work/fake" "$work/dir"
  mkdir "$work/fake"
  : > "$work/fake/runs"
  : > "$work/err"
  printf '%s\n' TestC TestA TestB TestSkips TestD ExampleK FuzzF > "$work/fake/tests"
}

# half <index>: what pick prints for the tests and pins of the case, on one line.
half() {
  LC_ALL=C sort "$work/fake/tests" > "$work/list"
  "$tree/scripts/ci/macos-removal.sh" pick "$1" "$work/list" "$tree/scripts/ci/removal-pinned-tests.txt" 2>> "$work/err" | paste -s -d ' ' -
}

# expect_halves <label> <half beside index 2> <half beside index 3>
expect_halves() {
  local index
  for index in 0 1 2 3; do
    echo "$index: $(half "$index")"
  done > "$work/out"
  if diff <(printf '%s\n' "0: " "1: " "2: $2" "3: $3") "$work/out" > "$work/diff" && [ ! -s "$work/err" ]; then
    echo "PASS: $1"
  else
    cat "$work/diff" "$work/err" >> "$work/out"
    fail "$1"
  fi
}

# job <index>: run, then report, as the macOS job calls them.
job() {
  status=0
  (cd "$work" && FAKE="$work/fake" PATH="$work/bin:$PATH" "$tree/scripts/ci/macos-removal.sh" run "$1" "$work/dir") > "$work/out" 2>&1 || true
  (cd "$work" && FAKE="$work/fake" PATH="$work/bin:$PATH" "$tree/scripts/ci/macos-removal.sh" report "$1" "$work/dir") >> "$work/out" 2>&1 || status=$?
}

# expect <label> <exit status> <the test runs' names, or nothing> <text>...
expect() {
  local label=$1 want=$2 runs=$3 text
  shift 3
  if [ "$status" -ne "$want" ]; then
    fail "$label: exit $status, want $want"
    return
  fi
  if [ "$(cat "$work/fake/runs")" != "$runs" ]; then
    fail "$label: ran [$(cat "$work/fake/runs")], want [$runs]"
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

# These halves are fixed: an awk that computes another number for a name fails.
setup
expect_halves "every test is in one half, and the other jobs have none" \
  "ExampleK TestA TestC TestSkips" "FuzzF TestB TestD"

setup
echo TestNew >> "$work/fake/tests"
expect_halves "a new test goes to one half and moves no other" \
  "ExampleK TestA TestC TestNew TestSkips" "FuzzF TestB TestD"

setup
printf '%s\n' TestC TestB TestSkips TestD ExampleK FuzzF > "$work/fake/tests"
expect_halves "a test that's removed moves no other" "ExampleK TestC TestSkips" "FuzzF TestB TestD"

setup
echo "3 TestB" > "$tree/scripts/ci/removal-pinned-tests.txt"
expect_halves "a pin that's removed moves its own test only" "ExampleK TestA TestC" "FuzzF TestB TestD TestSkips"

half2="ExampleK|TestA|TestC|TestSkips"
half3="FuzzF|TestB|TestD"

setup
job 2
expect "a half runs its own tests, and a skipped one counts as finished" 0 "$half2" \
  '^== internal/removal, the half beside internal/cli 3 of 4$' \
  '^internal/removal tests, macOS halves: [0-9]+ \+ [0-9]+ = 7, each in exactly one part$' \
  '^Slowest 25 top-level tests:$' \
  '^internal/removal, the half beside internal/cli 3 of 4: passed in [0-9]+ s, building included$'

setup
job 3
expect "the other half runs the rest" 0 "$half3" \
  '^internal/removal, the half beside internal/cli 4 of 4: passed in '

for index in 0 1; do
  setup
  job "$index"
  if [ -s "$work/out" ] || [ -e "$work/dir" ]; then
    fail "the job with index $index prints nothing and leaves nothing"
  else
    expect "the job with index $index runs none of them" 0 ""
  fi
done

setup
echo TestSkips > "$work/fake/ran"
job 2
expect "a half that passed but finished fewer tests than its list fails" 1 "$half2" \
  '^ok  	example.com/niwa/internal/removal	401.4s$' \
  '^::error::check-split.sh: .*asked for and finished: no part has these:$' \
  "^::error::internal/removal, the half beside internal/cli 3 of 4: FAILED \\(it didn't run the tests it was given\\)\$"

setup
echo TestB > "$work/fake/failing"
job 3
expect "a half with a failed test fails" 1 "$half3" 'it says why' '^::error::internal/removal, .*: FAILED \(exit 1\)$'

setup
: > "$work/fake/killed"
job 3
expect "a half that was killed fails" 1 "$half3" '^::error::internal/removal, .*: FAILED \(exit 137\)$'

setup
printf '#!/bin/sh\nexit 5\n' > "$work/bin/jq"
chmod +x "$work/bin/jq"
job 2
rm "$work/bin/jq"
expect "a half whose finished tests can't be read fails" 1 "$half2" \
  "FAILED \\(the tests that finished couldn't be read\\)\$"

setup
job 9
expect "an index that isn't there is refused" 2 "" '^usage: '

setup
status=0
"$tree/scripts/ci/macos-removal.sh" report 3 "$work/dir" > "$work/out" 2>&1 || status=$?
expect "a report on a run that left no status fails" 1 "" 'FAILED \(exit unknown: the run left no status\)$'

setup
echo 3 > "$work/fake/list-exit"
job 2
expect "a package that can't be listed fails, with what go said" 1 "" '^TestA$' 'FAILED \(exit 3\)$'

setup
echo TestB > "$work/fake/tests"
job 3
expect "a half with no test fails before any test runs" 1 "" 'the part half-2.txt is empty$' 'FAILED \(exit 1\)$'

# A selection that loses TestC, and one that gives it to both halves.
for how in none both; do
  setup
  mv "$tree/scripts/ci/cli-shard.sh" "$tree/scripts/ci/real-shard.sh"
  {
    echo '#!/usr/bin/env bash'
    echo "\"$tree/scripts/ci/real-shard.sh\" \"\$@\" | { grep -v -x TestC || true; }"
    if [ "$how" = both ]; then echo 'if [ "$1" -ge 2 ]; then echo TestC; fi'; fi
  } > "$tree/scripts/ci/cli-shard.sh"
  chmod +x "$tree/scripts/ci/cli-shard.sh"
  text="no part has these"
  if [ "$how" = both ]; then text="the parts have these more than once"; fi
  job 2
  expect "a test in $how of the halves fails before any test runs" 1 "" \
    "^::error::check-split.sh: internal/removal tests, macOS halves: $text:\$" \
    '^  TestC$' 'FAILED \(exit 1\)$'
done

setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/cli-shard.sh"
job 2
expect "a selection that fails stops it" 1 "" 'FAILED \(exit 2\)$'

# A half comes from two calls; here the first fails and the second works.
setup
mv "$tree/scripts/ci/cli-shard.sh" "$tree/scripts/ci/real-shard.sh"
{
  echo '#!/bin/sh'
  echo '[ "$1" -ge 2 ] || exit 2'
  echo "exec \"$tree/scripts/ci/real-shard.sh\" \"\$@\""
} > "$tree/scripts/ci/cli-shard.sh"
chmod +x "$tree/scripts/ci/cli-shard.sh"
job 2
expect "a selection whose first call fails stops it" 1 "" 'FAILED \(exit 2\)$'

# The committed list: every line has the index of one of the two jobs, and
# with the names in the source the split loses nothing.
setup
pinned="$root/scripts/ci/removal-pinned-tests.txt"
grep -hoE '^func (Test|Example|Fuzz)[A-Za-z0-9_]*' "$root"/internal/removal/*_test.go |
  awk '$2 != "TestMain" { print $2 }' | LC_ALL=C sort -u > "$work/all"
for index in 2 3; do
  "$root/scripts/ci/macos-removal.sh" pick "$index" "$work/all" "$pinned" > "$work/half-$index" 2>> "$work/err"
done
{
  cat "$work/err"
  awk '{ sub(/#.*/, "") } NF && $1 != 2 && $1 != 3' "$pinned"
} > "$work/out"
if [ ! -s "$work/out" ] && "$root/scripts/ci/check-split.sh" halves "$work/all" "$work/half-2" "$work/half-3" > "$work/out"; then
  echo "PASS: the committed pinned list parses cleanly and splits with nothing lost"
else
  fail "the committed pinned list parses cleanly and splits with nothing lost"
fi

if [ "$failures" -ne 0 ]; then
  echo "macos-removal_test: $failures case(s) failed"
  exit 1
fi
echo "macos-removal_test: all cases passed"
