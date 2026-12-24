#!/usr/bin/env bash
# unit-suite_test.sh -- checks scripts/ci/unit-suite.sh.
#
# Runs a copy of it in a scratch tree, with a stand-in for go that lists five
# tests and three packages, records each test run and fails the ones a case
# names. Checks that the three runs hold every package and every test once,
# that a failed run doesn't stop the others and still fails the script, that
# each run's time and limit are printed, and that a selection that loses or
# repeats a test, or a half whose names get too long, fails before any test
# runs.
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
# fail-<TestName>, and long-test, the name of a sixth test. Test runs are
# recorded in $FAKE/runs, one line each.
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
    if [ -e "$FAKE/long-test" ]; then cat "$FAKE/long-test"; fi
    printf '%s\n' "ok  	$cli	0.01s"
    ;;
  "test -race -timeout 20m -json -run "*" ./internal/cli")
    echo "$*" >> "$FAKE/runs"
    names=${7#^(}
    names=${names%)\$}
    result=ok
    for name in ${names//|/ }; do
      action=pass
      if [ -e "$FAKE/fail-$name" ]; then
        action=fail
        result=FAIL
      fi
      printf '{"Action":"run","Test":"%s"}\n{"Action":"%s","Test":"%s","Elapsed":1.5}\n' "$name" "$action" "$name"
    done
    if [ "$result" = ok ]; then
      printf '{"Action":"output","Output":"ok  \\t%s\\t901.4s\\n"}\n' "$cli"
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
    printf 'ok  \texample.com/niwa/cmd\t3.2s\nok  \texample.com/niwa/internal/cliextra\t40.0s\n'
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
  '^internal/cli 1 of 2: passed in [0-9]+ s; slowest package example.com/niwa/internal/cli took 901 s, limit 1200 s for each package$' \
  '^internal/cli 2 of 2: passed in [0-9]+ s;' \
  '^Slowest 25 top-level tests:$'

# The pinned TestA goes to the second half, the rest in turn.
cat > "$work/want" <<EOF
test -race -timeout 20m $skip example.com/niwa/cmd example.com/niwa/internal/cliextra
test -race -timeout 20m -json -run ^(TestB|TestD)\$ ./internal/cli
test -race -timeout 20m -json -run ^(TestA|TestC|TestE)\$ ./internal/cli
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

# long_test <length>: adds a sixth test to the list, with a name of this many
# bytes. It sorts last, so the first half gets it: ^(TestB|TestD|<name>)$ is 16
# bytes and the name. Pinned to the second, it makes ^(TestA|TestC|TestE|<name>)$
# there, 22 bytes and the name.
long_test() {
  long=$(printf 'TestZ%*s' $(($1 - 5)) '' | tr ' ' z)
  printf '%s\n' "$long" > "$work/fake/long-test"
}

setup
long_test $((120000 - 16))
suite
expect "a first half whose names reach the limit fails before any test runs" 1 0 \
  '^::error::unit-suite.sh: internal/cli 1 of 2: the test names take 120000 bytes, and this stops at 120000 of the 131072 one argument can hold: split internal/cli into more than two parts. No test ran.$'

setup
long_test $((120000 - 22))
printf '1 %s\n' "$long" >> "$tree/scripts/ci/cli-pinned-tests.txt"
suite
expect "a second half whose names reach the limit fails before any test runs" 1 0 \
  '^::error::unit-suite.sh: internal/cli 2 of 2: the test names take 120000 bytes'

setup
long_test $((120000 - 16 - 1))
suite
expect "names one byte short of the limit run" 0 3 \
  '^== internal/cli 1 of 2: the test names take 119999 of the 131072 bytes one argument can hold$' \
  '^== internal/cli 2 of 2: the test names take 21 of the 131072 bytes one argument can hold$' \
  '^internal/cli 2 of 2: passed'

# The report only prints: its failure must not hide or change a result.
setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/go-test-report.sh"
suite
expect "a report that fails leaves the stream and the result" 0 3 \
  '^::warning::go-test-report.sh failed \(exit 2\)' \
  '"Action":"pass","Test":"TestB"' \
  '^internal/cli 1 of 2: passed in [0-9]+ s; no package time printed'

if [ "$failures" -ne 0 ]; then
  echo "unit-suite_test: $failures case(s) failed"
  exit 1
fi
echo "unit-suite_test: all cases passed"
