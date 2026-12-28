#!/usr/bin/env bash
# check-release-required-checks_test.sh - tests for check-release-required-checks.sh
# Runs the check on the repository's own workflows first, then on fixture
# workflow directories built in a scratch directory: a renamed job, a
# path-filtered workflow, a pull-request-only workflow, a tag-only push, a
# shared name, an empty list, matrix names (appended and substituted), a
# matrix built from an expression, a missing caller, an unreadable workflow,
# and the "<file>: <name>" lines the release dispatches: a path-filtered
# workflow with workflow_dispatch, one without it, a missing file, a job of
# another file, and jobs whose if: could skip them on a dispatch (an event
# test without workflow_dispatch, a gate on another job's output, a !=
# comparison) beside a gated job that lets a dispatch through.
# Then the way back, from the jobs to the list: a line taken out of the
# repository's own list, a matrix listed in part (bare lines and "<file>:"
# lines) or by all but one combination of two axes, one listed in both forms,
# a name with a backslash or that reads as a number, a workflow that can't be
# read a second time, matrices nobody listed, a job of the same name in
# another workflow, a combination whose name can't be worked out,
# a line for a part the matrix no longer has, and the jobs that a job needs
# together with a listed one.
#
# Usage: bash scripts/check-release-required-checks_test.sh (from the repository root)
# Needs yq (mikefarah v4) and jq.
# Fixture workflows hold literal ${{ }} on purpose.
# shellcheck disable=SC2016
set -u

here=$(cd "$(dirname "$0")" && pwd)
check="$here/check-release-required-checks.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0
pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1"; failures=$((failures + 1)); }

# expect <label> <want exit> <want output pattern or -> <dir>
expect() {
  local label=$1 want=$2 pattern=$3 d=$4 got out
  out=$(bash "$check" "$d/prepare-release.yml" "$d" 2>&1)
  got=$?
  if [ "$got" -ne "$want" ]; then
    fail "$label: exit $got, want $want; output: $out"
  elif [ "$pattern" != "-" ] && ! printf '%s\n' "$out" | grep -qE -- "$pattern"; then
    fail "$label: output does not match /$pattern/: $out"
  else
    pass "$label"
  fi
}

# fixture <name> <required-checks lines, \n-separated> : a directory holding a
# caller with that list; workflows are added by the case.
fixture() {
  local d="$work/$1"
  mkdir -p "$d"
  {
    echo 'on: workflow_dispatch'
    echo 'jobs:'
    echo '  release:'
    echo '    uses: tsukumogami/shirabe/.github/workflows/release.yml@v0.65.0'
    echo '    with:'
    echo '      version: "1.0.0"'
    echo '      required-checks: |'
    printf '%b\n' "$2" | sed 's/^/        /'
  } >"$d/prepare-release.yml"
  printf '%s\n' "$d"
}

always_push='on:
  push:
    branches: [main]
  pull_request:
    branches: [main]
jobs:
  tests:
    name: Tests
    runs-on: ubuntu-latest
    steps: [{run: "true"}]
  lint:
    runs-on: ubuntu-latest
    steps: [{run: "true"}]'

# --- the repository's own list --------------------------------------------
root=$(cd "$here/.." && pwd)
if out=$(cd "$root" && bash "$check" 2>&1); then pass "the repository's own list matches its jobs"
else fail "the repository's own list: $out"; fi

# --- fixtures ----------------------------------------------------------------
d=$(fixture ok 'Tests\nlint')
printf '%s\n' "$always_push" >"$d/ci.yml"
expect "a named job and an unnamed job (by id) pass" 0 - "$d"

d=$(fixture renamed 'Tests\nUnit Tests')
printf '%s\n' "$always_push" >"$d/ci.yml"
expect "a renamed job is unknown" 1 "^unknown: 'Unit Tests'" "$d"

d=$(fixture filtered 'Tests\nDocs')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: {push: {branches: [main], paths: ["docs/**"]}}' 'jobs: {docs: {name: Docs, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/docs.yml"
expect "a path-filtered push workflow does not count" 1 "^unknown: 'Docs'" "$d"

d=$(fixture ignored 'Tests\nDocs')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: {push: {branches: [main], paths-ignore: ["src/**"]}}' 'jobs: {docs: {name: Docs, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/docs.yml"
expect "a paths-ignore push workflow does not count" 1 "^unknown: 'Docs'" "$d"

d=$(fixture pronly 'Tests\nPR Body')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: pull_request' 'jobs: {body: {name: PR Body, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/pr.yml"
expect "a pull-request-only workflow does not count" 1 "^unknown: 'PR Body'" "$d"

d=$(fixture tags 'Tests\nBuild')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: {push: {tags: ["v*"]}}' 'jobs: {build: {name: Build, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/release.yml"
expect "a tag-only push workflow does not count" 1 "^unknown: 'Build'" "$d"

d=$(fixture otherbranch 'Tests\nNightly')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: {push: {branches: [develop]}}' 'jobs: {n: {name: Nightly, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/dev.yml"
expect "a push workflow on another branch does not count" 1 "^unknown: 'Nightly'" "$d"

d=$(fixture bare 'Tests\nAny')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: [push, pull_request]' 'jobs: {any: {name: Any, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/any.yml"
expect "an unfiltered push (on: [push]) counts" 0 - "$d"

d=$(fixture shared 'Tests')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {other: {name: Tests, runs-on: ubuntu-latest, steps: [{run: "true"}]}}' >"$d/other.yml"
expect "a name two always-run jobs share is ambiguous" 1 "^ambiguous: 'Tests' is the name of 2" "$d"

d=$(fixture empty '')
printf '%s\n' "$always_push" >"$d/ci.yml"
expect "an empty list fails" 1 "^empty: " "$d"

d=$(fixture appended 'Test (ubuntu-latest)\nTest (macos-latest)')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {test: {name: Test, strategy: {matrix: {os: [ubuntu-latest, macos-latest]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "matrix values are appended to a name with no expression" 0 - "$d"

d=$(fixture appendedbare 'Test')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {test: {name: Test, strategy: {matrix: {os: [ubuntu-latest]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a matrix job's bare name is not a check name" 1 "^unknown: 'Test'" "$d"

d=$(fixture substituted 'Shard 1 of 2\nShard 2 of 2\nPart a\nPart b')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs:' \
  '  s: {name: "Shard ${{ matrix.shard }} of 2", strategy: {matrix: {shard: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}' \
  '  p: {name: "Part ${{matrix.part}}", strategy: {matrix: {include: [{part: a, idx: "0"}, {part: b, idx: "1"}]}}, runs-on: x, steps: [{run: "true"}]}' >"$d/ci.yml"
expect "matrix values are substituted into a name with an expression" 0 - "$d"

d=$(fixture dynamic 'Build (amd64)')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {b: {name: "Build (${{ matrix.arch }})", strategy: {matrix: "${{ fromJSON(needs.p.outputs.m) }}"}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a name from an expression-built matrix can't be known" 1 "^unknown: 'Build \\(amd64\\)'" "$d"

d="$work/nocaller"; mkdir -p "$d"
expect "a missing caller is a usage error" 2 - "$d"

d=$(fixture broken 'Tests')
printf '%s\n' "$always_push" >"$d/ci.yml"
printf 'jobs: [unclosed\n' >"$d/bad.yml"
expect "an unreadable workflow is exit 2, never a pass" 2 "cannot read" "$d"

# --- "<file>: <name>" lines: the release dispatches <file> -------------------
filtered_dispatch='on:
  push:
    branches: [main]
    paths: ["**/*.go"]
  workflow_dispatch:
jobs:
  test:
    name: Test
    strategy: {matrix: {os: [ubuntu-latest]}}
    runs-on: x
    steps: [{run: "true"}]
  mac:
    name: "Mac ${{ matrix.shard }}"
    if: github.event_name == '"'"'push'"'"' || github.event_name == '"'"'workflow_dispatch'"'"' || github.event.pull_request.draft == false
    strategy: {matrix: {shard: [1, 2]}}
    runs-on: x
    steps: [{run: "true"}]
  pr-only:
    name: PR Only
    if: github.event_name == '"'"'pull_request'"'"'
    runs-on: x
    steps: [{run: "true"}]
  gated:
    name: Gated
    needs: filter
    if: ${{ needs.filter.outputs.code == '"'"'true'"'"' }}
    runs-on: x
    steps: [{run: "true"}]
  gated-dispatch:
    name: Gated Dispatch
    needs: filter
    if: ${{ github.event_name == '"'"'workflow_dispatch'"'"' || needs.filter.outputs.code == '"'"'true'"'"' }}
    runs-on: x
    steps: [{run: "true"}]
  negated:
    name: Negated
    if: github.event_name != '"'"'workflow_dispatch'"'"'
    runs-on: x
    steps: [{run: "true"}]'

d=$(fixture dispatch 'test.yml: Test (ubuntu-latest)\ntest.yml: Mac 1\ntest.yml: Mac 2')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a path-filtered workflow with workflow_dispatch counts on a test.yml: line" 0 - "$d"

d=$(fixture dispatchbare 'Test (ubuntu-latest)')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "the same job as a bare name is still held to always-run push" 1 "^unknown: 'Test \\(ubuntu-latest\\)'" "$d"

d=$(fixture nodispatch 'ci.yml: Tests')
printf '%s\n' "$always_push" >"$d/ci.yml"
expect "a workflow with no workflow_dispatch can't be dispatched" 1 "^undispatchable: 'ci.yml: Tests'" "$d"

d=$(fixture nofile 'gone.yml: Test')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a line naming a workflow file that doesn't exist is unknown" 1 "^unknown: 'gone.yml: Test' names gone.yml" "$d"

d=$(fixture wrongfile 'test.yml: Tests')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
printf '%s\n' "$always_push" >"$d/ci.yml"
expect "a job of another workflow is unknown on a test.yml: line" 1 "^unknown: 'test.yml: Tests' is not a job of test.yml" "$d"

d=$(fixture skipdispatch 'test.yml: PR Only')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a job whose if: tests the event without workflow_dispatch is skipped on a dispatch" 1 "^skipped-on-dispatch: 'test.yml: PR Only'" "$d"

d=$(fixture skipgated 'test.yml: Gated')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a job gated only on another job's output can be skipped on a dispatch" 1 "^skipped-on-dispatch: 'test.yml: Gated'" "$d"

d=$(fixture gateddispatch 'test.yml: Gated Dispatch')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a gated job whose if: lets a dispatch through counts" 0 - "$d"

d=$(fixture skipnegated 'test.yml: Negated')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a job whose if: excludes workflow_dispatch is skipped on a dispatch" 1 "^skipped-on-dispatch: 'test.yml: Negated'" "$d"

# --- from the jobs back to the list ------------------------------------------
# without <directory> <the line's text>: the repository's own workflows, with
# that line taken out of the list and nothing else changed, have that one line
# missing.
own="$root/.github/workflows/prepare-release.yml"
without() {
  local d="$work/$1" gone=$2 out got
  mkdir -p "$d"
  cp "$root"/.github/workflows/*.yml "$d/"
  awk -v n="$gone" '{ l = $0; sub(/^ */, "", l) } l != n' "$own" >"$d/prepare-release.yml"
  if [ -z "$gone" ] || [ "$(diff "$own" "$d/prepare-release.yml" | grep -c '^[<>]')" -ne 1 ]; then
    fail "the repository's own list has no line '$gone' to take out"
    return
  fi
  out=$(bash "$check" "$d/prepare-release.yml" "$d" 2>&1)
  got=$?
  if [ "$got" -eq 1 ] && [ "$(grep -c . <<<"$out")" -eq 1 ] && grep -qF -- "missing: '$gone'" <<<"$out"; then
    pass "'$gone' taken out of the repository's own list is missing"
  else
    fail "'$gone' taken out of the repository's own list: exit $got, want 1 and only that line missing; output: $out"
  fi
}
without ownmacos "$(grep -E '^ *test\.yml: Test \(macOS unit, internal/cli ' "$own" | tail -n 1 | sed 's/^ *//')"
without ownunit "test.yml: Test (Linux unit, internal/cli 2 of 3)"
without ownfunctional "test.yml: Test (Linux functional)"
without ownchecks "test.yml: Test (Linux checks)"

d=$(fixture partbare 'Test (b)')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {test: {name: Test, strategy: {matrix: {os: [a, b, c]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a matrix listed in part by a bare name misses its first job" 1 "^missing: 'Test \\(a\\)'" "$d"
expect "and its last job in the same run" 1 "^missing: 'Test \\(c\\)'" "$d"

d=$(fixture partfile 'test.yml: Mac 1')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a matrix listed in part by a test.yml: line misses the other job" 1 "^missing: 'test.yml: Mac 2'" "$d"

d=$(fixture twoaxes 'Test (a, 1)\nTest (a, 2)\nTest (b, 1)')
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {test: {name: Test, strategy: {matrix: {os: [a, b], n: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a matrix of two axes misses the one combination without a line" 1 "^missing: 'Test \\(b, 2\\)'" "$d"

d=$(fixture backslash 'ci.yml: Back\\slash 1')
printf '%s\n' 'on: {push: {branches: [main]}, workflow_dispatch: }' 'jobs: {b: {name: "Back\\slash ${{ matrix.n }}", strategy: {matrix: {n: [1]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a name with a backslash matches its ci.yml: line" 0 - "$d"
d=$(fixture barebackslash 'Back\\slash 1')
cp "$work/backslash/ci.yml" "$d/"
expect "and its bare line" 0 - "$d"

d=$(fixture number 'ci.yml: 1')
printf '%s\n' 'on: workflow_dispatch' 'jobs: {n: {name: "1.0", runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a line 1 doesn't stand for a job named 1.0" 1 "^unknown: 'ci.yml: 1' is not a job" "$d"

# A yq that fails the third time it is given test.yml, which is when the check
# goes back from the jobs to the list, or the fourth, when it reads what each
# job needs.
d=$(fixture unread 'test.yml: Mac 1')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
mkdir "$d/bin"
printf '%s\n' '#!/usr/bin/env bash' \
  'case "$*" in *test.yml) echo read >>"$READS"; [ "$(wc -l <"$READS")" -lt "$FAIL_AT" ] || exit 1 ;; esac' \
  'exec "$REAL_YQ" "$@"' >"$d/bin/yq"
chmod +x "$d/bin/yq"
for n in 3 4; do
  : >"$d/reads"
  FAIL_AT=$n READS="$d/reads" REAL_YQ=$(command -v yq) PATH="$d/bin:$PATH" \
    expect "a workflow that can't be read a time $n is an error, not a whole list" 2 "cannot read .*/test.yml" "$d"
done

d=$(fixture unlisted 'test.yml: Mac 1\ntest.yml: Mac 2\nTests')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
printf '%s\n' "$always_push" '  shard: {name: "Shard ${{ matrix.n }}", strategy: {matrix: {n: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}' >"$d/ci.yml"
printf '%s\n' 'on: {push: {branches: [main]}}' 'jobs: {o: {name: Other, strategy: {matrix: {n: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/other.yml"
expect "a matrix and a workflow the list doesn't name are accepted" 0 - "$d"

both='on: {push: {branches: [main]}, workflow_dispatch: }
jobs: {s: {name: "Shard ${{ matrix.n }}", strategy: {matrix: {n: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}}'
d=$(fixture bothforms 'Shard 1\nboth.yml: Shard 2')
printf '%s\n' "$both" >"$d/both.yml"
expect "a matrix listed partly by a bare name and partly by a both.yml: line is whole" 0 - "$d"

d=$(fixture othersname 'both.yml: Shard 1\ntwin.yml: Shard 2')
printf '%s\n' "$both" >"$d/both.yml"
printf '%s\n' 'on: workflow_dispatch' 'jobs: {s: {name: Shard 2, runs-on: x, steps: [{run: "true"}]}}' >"$d/twin.yml"
expect "a job of the same name in another workflow doesn't stand in" 1 "^missing: 'both.yml: Shard 2'" "$d"

d=$(fixture unknowable 'Part a 1')
printf '%s\n' 'on: {push: {branches: [main]}}' \
  'jobs: {p: {name: "Part ${{ matrix.part }} ${{ matrix.n }}", strategy: {matrix: {include: [{part: a, n: 1}, {part: b}]}}, runs-on: x, steps: [{run: "true"}]}}' >"$d/ci.yml"
expect "a job of a listed matrix whose name can't be worked out fails" 1 "^unknowable: 'Part b [$][{][{] matrix.n [}][}]' of ci.yml" "$d"

d=$(fixture stalepart 'test.yml: Mac 1\ntest.yml: Mac 3')
printf '%s\n' "$filtered_dispatch" >"$d/test.yml"
expect "a line for a part the matrix no longer has is unknown" 1 "^unknown: 'test.yml: Mac 3' is not a job of test.yml" "$d"
expect "and the part it stood for is missing" 1 "^missing: 'test.yml: Mac 2'" "$d"

# --- the jobs a job needs together with a listed one --------------------------
collected='on: {push: {branches: [main]}, workflow_dispatch: }
jobs:
  a: {name: A, runs-on: x, steps: [{run: "true"}]}
  b: {name: "B ${{ matrix.n }}", strategy: {matrix: {n: [1, 2]}}, runs-on: x, steps: [{run: "true"}]}
  c: {name: C, runs-on: x, steps: [{run: "true"}]}
  all: {name: All, needs: [a, b, c], runs-on: x, steps: [{run: "true"}]}
  alone: {name: Alone, runs-on: x, steps: [{run: "true"}]}
  after: {name: After, needs: alone, runs-on: x, steps: [{run: "true"}]}'
# collect <directory> <list>: that workflow, with this list.
collect() {
  d=$(fixture "$1" "$2")
  printf '%s\n' "$collected" >"$d/ci.yml"
}
collect needswhole 'ci.yml: A\nci.yml: B 1\nci.yml: B 2\nci.yml: C'
expect "every job a job needs has a line, and that job needs none" 0 - "$d"
collect needsone 'ci.yml: A\nci.yml: B 1\nci.yml: B 2'
expect "a job needed together with a listed one is missing" 1 "^missing: 'ci.yml: C' of ci.yml is needed by the job all " "$d"
collect needsmatrix 'ci.yml: A\nci.yml: C'
expect "so is each job of a matrix that isn't listed at all" 1 "^missing: 'ci.yml: B 1'" "$d"
expect "and its last one in the same run" 1 "^missing: 'ci.yml: B 2'" "$d"
collect needsbare 'A\nB 1\nB 2'
expect "a bare line's neighbour is missing as a bare line" 1 "^missing: 'C' of ci.yml" "$d"
collect needscollector 'ci.yml: All'
expect "a list that names only the waiting job is accepted" 0 - "$d"
collect needsnone 'ci.yml: Alone'
expect "a job that waits for the listed one alone asks for nothing" 0 - "$d"

d=$(fixture needscall 'ci.yml: A')
printf '%s\n' "$collected" | sed 's/^  c: .*/  c: {name: C, uses: .\/.github\/workflows\/other.yml}/; s/\[a, b, c\]/[a, c]/' >"$d/ci.yml"
expect "a needed call of a reusable workflow can't be compared" 1 "^unknowable: the job c of ci.yml is needed by the job all " "$d"

if [ "$failures" -eq 0 ]; then
  echo "check-release-required-checks_test: all cases passed"
else
  echo "check-release-required-checks_test: $failures case(s) failed"
  exit 1
fi
