#!/usr/bin/env bash
# unit-suite_test.sh -- checks scripts/ci/unit-suite.sh.
#
# Runs a copy of it in a scratch tree, with a stand-in for go that lists seven
# tests and six packages, records each test run and fails the ones a case
# names. Checks that the five runs hold every package and every test once,
# that a failed run doesn't stop the others and still fails the script, that
# each run's time and limit are printed, that a selection that loses or repeats
# a test fails before any test runs, that a part can have more names than one
# argument holds, that a part that runs other tests than it was given fails,
# that one that uses a file below docs/ outside the list of tests that do
# fails, that a package in no macOS job or in two, or a pinned test that's gone,
# fails before any test runs, that the three thirds run side by side with eight processors to
# use and one after the other with seven, and that calls for one part each run
# that part only, make the five runs once between them, and compare all parts
# first.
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
# fail-<TestName>, skip-<TestName>, more-tests with names beside the seven,
# more-packages with packages beside the six, removal-tests, internal/removal's
# tests instead of the four it has,
# ran, the names a part runs whatever it was given, log-<TestName>, test log
# lines a part with that test leaves, no-log, and together, which has a third
# wait until all three have started. Test runs are recorded in $FAKE/runs, one
# line each, a part with the names in its file; $FAKE/order has a line as each
# third starts and ends, and $FAKE/tmpdirs each part's TMPDIR.
set -euo pipefail
cli=example.com/niwa/internal/cli
case "$*" in
  "list ./internal/cli") echo "$cli" ;;
  "list ./internal/removal") echo example.com/niwa/internal/removal ;;
  "list ./...")
    printf '%s\n' example.com/niwa example.com/niwa/cmd "$cli" example.com/niwa/internal/cliextra example.com/niwa/internal/gate example.com/niwa/internal/removal
    if [ -e "$FAKE/more-packages" ]; then cat "$FAKE/more-packages"; fi
    ;;
  "test -race -list .* ./internal/cli")
    if [ -e "$FAKE/fail-list" ]; then
      echo "internal/cli/x.go:1: does not build"
      exit 1
    fi
    printf '%s\n' TestE TestB TestD TestA TestC TestGuide TestF
    if [ -e "$FAKE/more-tests" ]; then cat "$FAKE/more-tests"; fi
    printf '%s\n' "ok  	$cli	0.01s"
    ;;
  "test -race -list .* ./internal/removal")
    if [ -e "$FAKE/fail-removal-list" ]; then
      echo "internal/removal/x.go:1: does not build"
      exit 1
    fi
    if [ -e "$FAKE/removal-tests" ]; then
      cat "$FAKE/removal-tests"
    else
      printf '%s\n' TestR FuzzS ExampleT TestU
    fi
    printf '%s\n' "ok  	example.com/niwa/internal/removal	0.01s"
    ;;
  "test -race -timeout 20m -json ./internal/cli -test.tests-from=/"*)
    names=$(cat "${7#-test.tests-from=}")
    log=${8#-test.testlogfile=}
    echo "${*:1:6}" $names >> "$FAKE/runs"
    [ -d "$TMPDIR" ]
    echo "$TMPDIR" >> "$FAKE/tmpdirs"
    if [ "$names" != TestGuide ]; then
      echo start >> "$FAKE/order"
      if [ -e "$FAKE/together" ]; then
        for _ in $(seq 100); do
          if [ "$(grep -c start "$FAKE/order")" = 3 ]; then break; fi
          sleep 0.1
        done
      fi
      echo end >> "$FAKE/order"
    fi
    if [ ! -e "$FAKE/no-log" ]; then
      echo "# test log" > "$log"
      for name in $names; do
        if [ -e "$FAKE/log-$name" ]; then cat "$FAKE/log-$name" >> "$log"; fi
      done
    fi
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

# Stand-in for nproc: a case's processors, or the four the hosted runner has.
cat > "$work/nproc" <<'EOF'
#!/bin/sh
cat "$FAKE/nproc"
EOF
chmod +x "$work/nproc"
cp "$work/nproc" "$work/bin/nproc"

failures=0
fail() {
  echo "FAIL: $1"
  sed 's/^/    /' "$work/out"
  failures=$((failures + 1))
}

# beside <line>...: the packages that run beside a macOS part. internal/removal's
# own line is always there too, and the root package's, which runs alone, and
# internal/gate's, which has a job of its own.
beside() {
  printf '%s\n' "$@" "2,3 example.com/niwa/internal/removal" "alone example.com/niwa" "own example.com/niwa/internal/gate" > "$tree/scripts/ci/macos-beside-packages.txt"
}

# setup [<file>...]: a clean tree, and a clean FAKE holding the named files.
setup() {
  cp "$root"/scripts/ci/{unit-suite,check-split,cli-shard,macos-packages,macos-removal,go-test-report}.sh "$tree/scripts/ci/"
  chmod +x "$tree"/scripts/ci/*.sh
  echo "2 TestA" > "$tree/scripts/ci/cli-pinned-tests.txt"
  echo "3 TestR" > "$tree/scripts/ci/removal-pinned-tests.txt"
  echo TestGuide > "$tree/scripts/ci/cli-docs-tests.txt"
  beside "2 example.com/niwa/internal/cliextra"
  mkdir -p "$tree/docs/guides" "$tree/internal/cli"
  echo text > "$tree/docs/guides/a.md"
  rm -rf "$work/fake"
  mkdir "$work/fake"
  : > "$work/fake/runs"
  : > "$work/fake/order"
  echo 4 > "$work/fake/nproc"
  local f
  for f in "$@"; do : > "$work/fake/$f"; done
}

# suite [<argument>...]: runs the copy from another folder; sets status and $work/out. It runs
# it by path, as the job does, so a wrong first line shows here: the hash in
# internal/verificationmap leaves that line out with the comments.
suite() {
  status=0
  (cd "$work" && FAKE="$work/fake" PATH="$work/bin:$PATH" "$tree/scripts/ci/unit-suite.sh" "$@") > "$work/out" 2>&1 || status=$?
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
expect "five runs pass, each with its time and its limit" 0 5 \
  '^packages: 5 \+ 1 = 6, each in exactly one part$' \
  '^internal/cli tests: 1 \+ 2 \+ 1 \+ 3 = 7, each in exactly one part$' \
  '^internal/cli tests, macOS parts: 2 \+ 2 \+ 2 \+ 1 = 7, each in exactly one part$' \
  '^packages, macOS jobs: 3 \+ 1 \+ 1 \+ 1 = 6, each in exactly one part$' \
  '^internal/removal tests, macOS halves: 2 \+ 2 = 4, each in exactly one part$' \
  '^functional suite not run: covered by the functional job$' \
  '^every package but internal/cli: passed in [0-9]+ s; slowest package example.com/niwa/internal/cliextra took 40 s, limit 1200 s for each package$' \
  '^internal/cli, the tests that read docs/: passed in [0-9]+ s;' \
  '^internal/cli 1 of 3: passed in [0-9]+ s; slowest package example.com/niwa/internal/cli took 901 s, limit 1200 s for each package$' \
  '^internal/cli 2 of 3: passed in [0-9]+ s;' \
  '^internal/cli 3 of 3: passed in [0-9]+ s;' \
  '^internal/cli 1 of 3, asked for and finished: 2 = 2, each in exactly one part$' \
  '^internal/cli 3 of 3, asked for and finished: 3 = 3, each in exactly one part$' \
  '^Slowest 25 top-level tests:$'

# TestGuide reads docs/, the pinned TestA goes to the last third, the rest by
# their names: TestC and TestF to the first, TestD to the second, TestB and TestE
# to the last.
cat > "$work/want" <<EOF
test -race -timeout 20m $skip example.com/niwa example.com/niwa/cmd example.com/niwa/internal/cliextra example.com/niwa/internal/gate example.com/niwa/internal/removal
test -race -timeout 20m -json ./internal/cli TestGuide
test -race -timeout 20m -json ./internal/cli TestC TestF
test -race -timeout 20m -json ./internal/cli TestD
test -race -timeout 20m -json ./internal/cli TestA TestB TestE
EOF
if diff "$work/want" "$work/fake/runs" > "$work/out"; then
  echo "PASS: the runs hold every package and every test once"
else
  fail "the runs hold every package and every test once"
fi
if [ "$(sort -u "$work/fake/tmpdirs" | wc -l | tr -d ' ')" = 4 ]; then
  echo "PASS: each part has a TMPDIR of its own"
else
  cp "$work/fake/tmpdirs" "$work/out"
  fail "each part has a TMPDIR of its own"
fi

# expect_order <label> <the lines of $FAKE/order, joined>
expect_order() {
  local got
  got=$(paste -s -d ' ' "$work/fake/order")
  if [ "$got" = "$2" ]; then
    echo "PASS: $1"
  else
    fail "$1: the thirds' order was [$got], want [$2]"
  fi
}

# The jobs' four calls make the same five runs, in another order.
: > "$work/runs-by-part"
# one_part <part> <number of test runs> <text>...
one_part() {
  local part=$1 runs=$2
  shift 2
  setup
  suite "$part"
  expect "a call for $part runs only that" 0 "$runs" \
    '^packages: 5 \+ 1 = 6, each in exactly one part$' \
    '^internal/cli tests: 1 \+ 2 \+ 1 \+ 3 = 7, each in exactly one part$' \
    '^internal/cli tests, macOS parts: 2 \+ 2 \+ 2 \+ 1 = 7, each in exactly one part$' \
    '^packages, macOS jobs: 3 \+ 1 \+ 1 \+ 1 = 6, each in exactly one part$' \
    "^== unit suite, only $part\$" "$@"
  cat "$work/fake/runs" >> "$work/runs-by-part"
}
one_part "other packages" 1 '^every package but internal/cli: passed in'
one_part "internal/cli 1 of 3" 2 '^internal/cli, the tests that read docs/: passed in' '^internal/cli 1 of 3: passed in'
one_part "internal/cli 2 of 3" 1 '^internal/cli 2 of 3: passed in'
one_part "internal/cli 3 of 3" 1 '^internal/cli 3 of 3: passed in'
if diff <(sort "$work/want") <(sort "$work/runs-by-part") > "$work/out"; then
  echo "PASS: the calls for one part each hold every package and every test once"
else
  fail "the calls for one part each hold every package and every test once"
fi

setup fail-TestD
suite "internal/cli 2 of 3"
expect "a failure in the one part fails the call" 1 1 '^internal/cli 2 of 3: FAILED \(exit 1\)'

setup fail-TestGuide
suite "internal/cli 1 of 3"
expect "a failure in the docs tests fails the call for the first third" 1 2 \
  '^internal/cli, the tests that read docs/: FAILED \(exit 1\)' '^internal/cli 1 of 3: passed'

setup
suite "internal/cli 4 of 3"
expect "a part that isn't there stops it" 1 0 '^  internal/cli 3 of 3$' 'there is no part \[internal/cli 4 of 3\]. No test ran.$'

setup
suite ""
expect "an empty part isn't a call for everything" 1 0 'there is no part \[\]. No test ran.$'

setup
suite "internal/cli 1 of 3" "internal/cli 2 of 3"
expect "two parts stop it" 1 0 'No test ran.$'

setup
awk '{ print } $0 == "  \"other packages\"" { print "  \"internal/new\"" }' "$root/scripts/ci/unit-suite.sh" > "$tree/scripts/ci/unit-suite.sh"
suite "internal/new"
expect "a part that nothing runs fails" 1 0 'nothing here runs the part \[internal/new\]. No test ran.$'

setup
echo 7 > "$work/fake/nproc"
suite
expect "seven processors to use" 0 5 '^internal/cli.s three parts run one after the other: 7 processors to use, fewer than 8$'
expect_order "with seven processors the thirds run one after the other" "start end start end start end"

setup together
echo 8 > "$work/fake/nproc"
suite
expect "eight processors to use" 0 5 '^internal/cli.s three parts run side by side: 8 processors to use$' \
  '^internal/cli 1 of 3: passed' '^internal/cli 2 of 3: passed' '^internal/cli 3 of 3: passed'
expect_order "with eight processors the thirds run side by side" "start start start end end end"

setup together fail-TestD
echo 8 > "$work/fake/nproc"
suite
expect "a failure beside the others fails the script and names its third" 1 5 \
  '^internal/cli 1 of 3: passed' '^internal/cli 2 of 3: FAILED \(exit 1\)' '^internal/cli 3 of 3: passed'

setup
rm -f "$work/bin/nproc"
printf '#!/bin/sh\nexit 1\n' > "$work/bin/nproc"
chmod +x "$work/bin/nproc"
suite
expect "a count that can't be read runs them one after the other" 0 5 'one after the other: 1 processors to use'

# The real count is the processors a process may use, not the machine's.
rm "$work/bin/nproc"
if cpus=$(taskset -cp $$ 2>/dev/null | sed 's/.*: //') && [ -n "$cpus" ]; then
  setup
  status=0
  (cd "$work" && FAKE="$work/fake" PATH="$work/bin:$PATH" taskset -c "${cpus%%[,-]*}" "$tree/scripts/ci/unit-suite.sh") \
    > "$work/out" 2>&1 || status=$?
  expect "a run held to one processor runs them one after the other" 0 5 'one after the other: 1 processors to use'
else
  echo "SKIP: taskset isn't here: a run held to one processor"
fi
cp "$work/nproc" "$work/bin/nproc"

# log_line <TestName> <line>...: test log lines the part with that test leaves.
log_line() {
  local name=$1
  shift
  printf '%s\n' "$@" > "$work/fake/log-$name"
}

# docs_fault <label> <path>: the run just made failed for that file in 1 of 3.
docs_fault() {
  expect "$1" 1 5 \
    "^::error::unit-suite.sh: internal/cli 1 of 3: a test that isn't in scripts/ci/cli-docs-tests.txt uses these files below docs/" \
    "^  .*/tree/docs/$2\$" \
    '^internal/cli 1 of 3: FAILED \(a test outside cli-docs-tests.txt reads docs/\)' \
    '^internal/cli 2 of 3: passed'
}

setup
log_line TestC "open ../../docs/guides/a.md"
suite
docs_fault "an unlisted test that opens a file below docs/ fails its part" guides/a.md

setup
log_line TestC "open $tree/docs/guides/a.md"
suite
docs_fault "so does one that opens it by its full path" guides/a.md

setup
log_line TestC "chdir ../../docs" "open guides/a.md"
suite
docs_fault "so does one that changes folder first" guides/a.md

setup
log_line TestC "stat ../../docs/gone.md"
suite
docs_fault "so does one that looks for a file that isn't there" gone.md

setup
log_line TestGuide "open ../../docs/guides/a.md"
log_line TestC "getenv HOME" "open ../../docs" "open ../../docs/guides" "open testdata/docs/x" "open /elsewhere/docs/a.md"
suite
expect "a listed test may read docs/, and any test may list its folders" 0 5 '^internal/cli 1 of 3: passed'

setup no-log
suite
expect "a part that leaves no test log fails" 1 5 \
  "^internal/cli 1 of 3: FAILED \\(what its tests read couldn't be told\\)"

setup
echo TestGone >> "$tree/scripts/ci/cli-docs-tests.txt"
suite
expect "a listed docs test that's gone fails before any test runs" 1 0 \
  "^::error::unit-suite.sh: scripts/ci/cli-docs-tests.txt names tests that internal/cli doesn't have; rename or remove them there:\$" \
  '^::error::check-split.sh: internal/cli tests: the full list lacks these:$' '^  TestGone$' 'No test ran.$'

setup
: > "$tree/scripts/ci/cli-docs-tests.txt"
suite
expect "an empty list of docs tests fails before any test runs" 1 0 'the part tests-docs is empty$' 'No test ran.$'

setup fail-other
suite
expect "a failure in the first run doesn't stop the parts" 1 5 \
  '^::error::unit-suite.sh: every package but internal/cli failed$' \
  '^every package but internal/cli: FAILED' \
  '^internal/cli 1 of 3: passed' \
  '^internal/cli 3 of 3: passed'

setup fail-TestGuide
suite
expect "a failure in the docs tests doesn't stop the thirds" 1 5 \
  '^internal/cli, the tests that read docs/: FAILED \(exit 1\)' \
  '^internal/cli 3 of 3: passed'

setup fail-TestC
suite
expect "a failure in the first third doesn't stop the next" 1 5 \
  '^every package but internal/cli: passed' \
  '^internal/cli 1 of 3: FAILED \(exit 1\) in [0-9]+ s; slowest package example.com/niwa/internal/cli took 77 s' \
  '^internal/cli 2 of 3: passed'

setup fail-TestB
suite
expect "a failure in the last run fails the script" 1 5 \
  '^internal/cli 1 of 3: passed' \
  '^internal/cli 3 of 3: FAILED'

setup fail-list
suite
expect "internal/cli that doesn't build stops it" 1 0 \
  'does not build' \
  "^::error::unit-suite.sh: internal/cli's tests couldn't be listed. No test ran.$"

# select_first <TestName>...: replaces cli-shard.sh with a selection that picks
# these for the first third, always TestA and TestC for the second and TestE
# and TestF for the last, and four whole parts for macOS, whose list is the one
# that still has TestGuide. internal/removal's four tests get one each.
select_first() {
  printf '%s\n' "$@" > "$work/fake/linux-0"
  printf '%s\n' TestA TestC > "$work/fake/linux-1"
  printf '%s\n' TestE TestF > "$work/fake/linux-2"
  printf '%s\n' TestA TestB > "$work/fake/macos-0"
  printf '%s\n' TestC TestD > "$work/fake/macos-1"
  echo TestE > "$work/fake/macos-2"
  printf '%s\n' TestF TestGuide > "$work/fake/macos-3"
  cat > "$tree/scripts/ci/cli-shard.sh" <<'EOF'
#!/bin/sh
if grep -qx TestR "$3"; then awk -v k="$1" 'NR % 4 == k' "$3"
elif grep -qx TestGuide "$3"; then cat "$FAKE/macos-$1"; else cat "$FAKE/linux-$1"; fi
EOF
}

setup
select_first TestB
suite
expect "a test in no part fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: no part has these:$' \
  '^  TestD$' \
  'No test ran.$'

# Each job compares every part, not only the one it runs.
for part in "other packages" "internal/cli 1 of 3" "internal/cli 2 of 3" "internal/cli 3 of 3"; do
  setup
  select_first TestB
  suite "$part"
  expect "a test in no part fails the call for $part too" 1 0 \
    '^::error::check-split.sh: internal/cli tests: no part has these:$' \
    '^  TestD$' \
    'No test ran.$'
done

setup
beside "0 example.com/niwa/internal/gone"
suite "internal/cli 2 of 3"
expect "a fault in macOS's packages fails a call for one part" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the full list lacks these:$' 'No test ran.$'

setup
select_first TestB TestC TestD
suite
expect "a test in two parts fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: the parts have these more than once:$' \
  '^  TestC$'

setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/cli-shard.sh"
suite
expect "a selection that fails stops it" 1 0 'cli-shard.sh failed for part 1. No test ran.$'

setup
select_first TestB TestD
echo TestF > "$work/fake/macos-3"
suite
expect "a test in no macOS part fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests, macOS parts: no part has these:$' \
  '^  TestGuide$' \
  'No test ran.$'

setup
select_first TestB TestD
printf '%s\n' TestB TestC TestD > "$work/fake/macos-1"
suite
expect "a test in two macOS parts fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests, macOS parts: the parts have these more than once:$' \
  '^  TestB$' \
  'No test ran.$'

setup
printf '%s\n' "# a note" "2 TestA # 12 s" "3 TestGone # 14 s" > "$tree/scripts/ci/cli-pinned-tests.txt"
suite
expect "a pinned test that's gone fails before any test runs" 1 0 \
  '^::error::unit-suite.sh: scripts/ci/cli-pinned-tests.txt pins tests .* change or remove their lines there:$' \
  '^  TestGone$' \
  '^::error::unit-suite.sh: a pinned test is gone. No test ran.$'

setup
rm "$tree/scripts/ci/cli-pinned-tests.txt"
suite
expect "a list of pinned tests that can't be read stops it" 1 0 \
  "the list of pinned tests couldn't be read. No test ran.$"

setup
echo example.com/niwa/internal/new > "$work/fake/more-packages"
suite
expect "a new package lands in one macOS job, with nothing else changed" 0 5 \
  '^packages, macOS jobs: 3 \+ 1 \+ 1 \+ 2 = 7, each in exactly one part$'

setup
beside "4 example.com/niwa/internal/cliextra"
suite
expect "a package in no macOS job fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: no part has these:$' \
  '^  example.com/niwa/internal/cliextra$' \
  'No test ran.$'

setup
beside "0 example.com/niwa/internal/cliextra" "2 example.com/niwa/internal/cliextra"
suite
expect "a package in two macOS jobs fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
  '^  example.com/niwa/internal/cliextra$' \
  'No test ran.$'

setup
beside "0 example.com/niwa/internal/cliextra" "0 example.com/niwa/internal/cliextra"
suite
expect "a package named twice for one macOS job fails too" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$'

setup
beside "0 example.com/niwa"
suite "other packages"
expect "a package beside a part and alone fails before any test runs, a call for one part too" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
  '^  example.com/niwa$' \
  'No test ran.$'

# With no line for a part of internal/cli, the four parts run with nothing beside
# them but internal/removal's halves.
setup
beside
suite
expect "no package beside any part leaves each in one macOS job" 0 5 \
  '^packages, macOS jobs: 2 \+ 1 \+ 1 \+ 2 = 6, each in exactly one part$'

setup
printf '%s\n' "2,3 example.com/niwa/internal/removal" "alone example.com/niwa" "own example.com/niwa/cmd" "onw example.com/niwa/internal/gate" > "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "a package a misspelled own leaves in no macOS job fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: no part has these:$' \
  '^  example.com/niwa/internal/gate$' \
  '^scripts/ci/macos-beside-packages.txt names the packages .* in a job of their own' \
  'No test ran.$'

for line in "0 example.com/niwa/internal/gate" "alone example.com/niwa/internal/gate" \
  "first example.com/niwa/internal/gate" "own example.com/niwa/internal/gate"; do
  setup
  beside "$line"
  suite "internal/cli 2 of 3"
  expect "the package with its own macOS job in a second run fails before any test runs [$line]" 1 0 \
    '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
    '^  example.com/niwa/internal/gate$' \
    'No test ran.$'
done

setup
printf '%s\n' "2,3 example.com/niwa/internal/removal" "alone example.com/niwa" > "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "no package for the macOS job that runs one fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the part macos-own is empty$' \
  'No test ran.$'

setup
beside "own example.com/niwa/internal/gone"
suite
expect "a package with its own macOS job that's gone fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the full list lacks these:$' \
  '^  example.com/niwa/internal/gone$' \
  'No test ran.$'

setup
printf '%s\n' "2,3 example.com/niwa/internal/removal" "own example.com/niwa/internal/gate" "alone example.com/niwa/cmd" "alnoe example.com/niwa" > "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "a package in neither run of the last macOS job fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: no part has these:$' \
  '^  example.com/niwa$' \
  'No test ran.$'

setup
beside "first example.com/niwa/internal/cliextra"
suite
expect "a package the last macOS job starts with counts once" 0 5 \
  '^packages, macOS jobs: 2 \+ 1 \+ 1 \+ 2 = 6, each in exactly one part$'

setup
beside "first example.com/niwa/internal/cliextra" "2 example.com/niwa/internal/cliextra"
suite
expect "a package beside a part and on a first line fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
  '^  example.com/niwa/internal/cliextra$' \
  'No test ran.$'

setup
beside "first example.com/niwa/internal/cliextra" "alone example.com/niwa/internal/cliextra"
suite
expect "a package alone and on a first line fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
  '^  example.com/niwa/internal/cliextra$' \
  'No test ran.$'

setup
beside "first example.com/niwa/internal/gone"
suite
expect "a package on a first line that's gone fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the full list lacks these:$' \
  '^  example.com/niwa/internal/gone$' \
  'No test ran.$'

setup
printf '%s\n' "2,3 example.com/niwa/internal/removal" "own example.com/niwa/internal/gate" > "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "no package to run alone fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the part macos-alone is empty$' \
  'No test ran.$'

setup
beside "0 example.com/niwa/internal/cli"
suite
expect "internal/cli beside its own part fails" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
  '^  example.com/niwa/internal/cli$'

setup
beside "0 example.com/niwa/internal/gone"
suite
expect "a listed package that's gone fails before any test runs" 1 0 \
  '^::error::check-split.sh: packages, macOS jobs: the full list lacks these:$' \
  '^  example.com/niwa/internal/gone$' \
  '^scripts/ci/macos-beside-packages.txt names the packages' \
  'No test ran.$'

setup
beside "example.com/niwa/internal/cliextra"
suite
expect "a line of the list without an index stops it" 1 0 'macos-packages.sh failed for macOS part 1, over scripts/ci/macos-beside-packages.txt. No test ran.$'

setup
printf '%s\n' "# none" > "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "a list that names no package stops it" 1 0 'names no package$' 'No test ran.$'

setup
rm "$tree/scripts/ci/macos-beside-packages.txt"
suite
expect "a list that can't be read stops it" 1 0 'cannot read scripts/ci/macos-beside-packages.txt$' 'No test ran.$'

setup
cat > "$tree/scripts/ci/macos-packages.sh" <<'EOF'
#!/bin/sh
[ "$1" = beside ] || exit 2
EOF
suite
expect "a pick of the packages that run alone that fails stops it" 1 0 \
  "macos-packages.sh failed for the packages macOS runs alone. No test ran.$"

setup
cat > "$tree/scripts/ci/macos-packages.sh" <<'EOF'
#!/bin/sh
[ "$1" != other ] || exit 2
EOF
suite
expect "a pick of the other packages that fails stops it" 1 0 \
  "macos-packages.sh failed for macOS's other packages. No test ran.$"

setup
cat > "$tree/scripts/ci/macos-packages.sh" <<'EOF'
#!/bin/sh
[ "$1" != own ] || exit 2
EOF
suite
expect "a pick of the package with its own macOS job that fails stops it" 1 0 \
  "macos-packages.sh failed for the package with a macOS job of its own. No test ran.$"

setup
select_first TestB
: > "$work/fake/linux-0"
suite
expect "an empty part fails before any test runs" 1 0 \
  '^::error::check-split.sh: internal/cli tests: the part tests-1 is empty$' \
  'No test ran.$'

# 6,000 more names of 79 bytes: each third's come to about 160,000, and Linux
# lets one argument hold 131,071.
setup
awk 'BEGIN { for (i = 0; i < 6000; i++) printf "TestZ%04d%070d\n", i, 0 }' > "$work/fake/more-tests"
suite
expect "names past what one argument holds run" 0 5 \
  '^internal/cli 1 of 3, asked for and finished: 2003 = 2003, each in exactly one part$' \
  '^internal/cli 3 of 3, asked for and finished: 2003 = 2003, each in exactly one part$'

setup skip-TestC
suite
expect "a skipped test counts as run" 0 5 '^internal/cli 1 of 3: passed'

# As when the flag stops doing anything: go test runs everything and passes.
setup
printf '%s\n' TestA TestB TestC TestD TestE TestF TestGuide > "$work/fake/ran"
suite
expect "a part that runs more than its tests fails" 1 5 \
  '^::error::check-split.sh: internal/cli 1 of 3, asked for and finished: the full list lacks these:$' \
  '^  TestA$' \
  "^internal/cli 1 of 3: FAILED \\(it didn't run the tests it was given\\)" \
  "^internal/cli 2 of 3: FAILED \\(it didn't run the tests it was given\\)"

setup
echo TestC > "$work/fake/ran"
suite
expect "a part that leaves a test out fails" 1 5 \
  '^::error::check-split.sh: internal/cli 1 of 3, asked for and finished: no part has these:$' \
  '^  TestF$' \
  '^internal/cli 1 of 3: FAILED'

setup ran
suite
expect "a part that runs nothing fails" 1 5 \
  '^::error::check-split.sh: internal/cli 1 of 3, asked for and finished: the part finished is empty$' \
  '^internal/cli 1 of 3: FAILED'

setup
printf '#!/bin/sh\nexit 5\n' > "$work/bin/jq"
chmod +x "$work/bin/jq"
suite
rm "$work/bin/jq"
expect "a part whose finished tests can't be read fails" 1 5 \
  "^internal/cli 1 of 3: FAILED \\(the tests that finished couldn't be read\\)" \
  "^internal/cli 2 of 3: FAILED \\(the tests that finished couldn't be read\\)"

# The report only prints: its failure must not hide or change a result.
setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/go-test-report.sh"
suite
expect "a report that fails leaves the stream and the result" 0 5 \
  '^::warning::go-test-report.sh failed \(exit 2\)' \
  '"Action":"pass","Test":"TestB"' \
  '^internal/cli 1 of 3: passed in [0-9]+ s; no package time printed'

# halves <name>... -- <name>...: replaces macos-removal.sh with one that gives
# the parts 2 and 3 these.
halves() {
  : > "$work/fake/half-2"
  : > "$work/fake/half-3"
  local index=2 name
  for name in "$@"; do
    if [ "$name" = -- ]; then index=3; else echo "$name" >> "$work/fake/half-$index"; fi
  done
  cat > "$tree/scripts/ci/macos-removal.sh" <<'EOS'
#!/bin/sh
case "$2" in 2 | 3) cat "$FAKE/half-$2" ;; esac
EOS
}

for part in "" "internal/cli 2 of 3"; do
  setup
  halves TestR -- ExampleT FuzzS
  if [ -n "$part" ]; then suite "$part"; else suite; fi
  expect "a test of internal/removal in no half fails before any test runs${part:+, in a call for $part too}" 1 0 \
    '^::error::check-split.sh: internal/removal tests, macOS halves: no part has these:$' \
    '^  TestU$' \
    'No test ran.$'
done

for name in TestR ExampleT FuzzS; do
  setup
  # Once in each half: a name twice in one half would be found too.
  case "$name" in
    TestR) halves TestR TestU -- ExampleT FuzzS TestR ;;
    *) halves TestR TestU "$name" -- ExampleT FuzzS ;;
  esac
  suite
  expect "$name of internal/removal in both halves fails before any test runs" 1 0 \
    '^::error::check-split.sh: internal/removal tests, macOS halves: the parts have these more than once:$' \
    "^  $name\$" \
    'No test ran.$'
done

setup
printf '#!/bin/sh\nexit 2\n' > "$tree/scripts/ci/macos-removal.sh"
suite
expect "a pick of a half that fails stops it" 1 0 'macos-removal.sh failed for macOS part 1. No test ran.$'

setup
halves TestR TestU ExampleT FuzzS --
suite
expect "a half with no test fails before any test runs" 1 0 'has 1 macOS halves with tests, not two. No test ran.$'

setup
printf '%s\n' TestR FuzzS ExampleT TestU TestNew > "$work/fake/removal-tests"
suite
expect "a new test of internal/removal lands in one half, with nothing else changed" 0 5 \
  '^internal/removal tests, macOS halves: [23] \+ [23] = 5, each in exactly one part$'

setup
echo "2 TestGone # 9 s" >> "$tree/scripts/ci/removal-pinned-tests.txt"
suite
expect "a pinned test of internal/removal that's gone fails before any test runs" 1 0 \
  '^::error::unit-suite.sh: scripts/ci/removal-pinned-tests.txt pins tests .* change or remove their lines there:$' \
  '^  TestGone$' \
  '^::error::unit-suite.sh: a pinned test of internal/removal is gone. No test ran.$'

setup fail-removal-list
suite
expect "internal/removal that doesn't build stops it" 1 0 'does not build' \
  "^::error::unit-suite.sh: internal/removal's tests couldn't be listed. No test ran.$"

for line in "2 example.com/niwa/internal/removal" "# nothing"; do
  setup
  printf '%s\n' "2 example.com/niwa/internal/cliextra" "own example.com/niwa/internal/gate" "$line" > "$tree/scripts/ci/macos-beside-packages.txt"
  suite
  expect "internal/removal whole in a macOS job beside its halves fails [$line]" 1 0 \
    '^::error::check-split.sh: packages, macOS jobs: the parts have these more than once:$' \
    '^  example.com/niwa/internal/removal$' \
    'No test ran.$'
done

if [ "$failures" -ne 0 ]; then
  echo "unit-suite_test: $failures case(s) failed"
  exit 1
fi
echo "unit-suite_test: all cases passed"
