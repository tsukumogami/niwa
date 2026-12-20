#!/usr/bin/env bash
# go-test-report.sh -- prints a `go test -json` stream as a person reads it.
#
# Two parts, in this order:
#
#   1. The output plain `go test` would show for a failure: every line of each
#      failed top-level test and its subtests, of each test that started and
#      never finished (a timeout's panic is attributed to the test it hit),
#      the package lines ("ok", "FAIL", TestMain's own output) and the build
#      errors. A passing run prints only its package lines.
#   2. The <count> slowest top-level tests (default 25) with their elapsed
#      seconds, then how many top-level tests finished and their summed time.
#
# A line that isn't JSON is printed as it is. Without jq the file is printed
# whole. The report never decides a result: the caller keeps go test's own
# exit status. The script exits 0 when it printed the report, 1 when it fell
# back to printing the file raw, and 2 on a usage error.
#
# Usage: scripts/ci/go-test-report.sh <go-test-json-file> [<count>]
# Requires jq and awk (both on GitHub's runner images).

# No -e: a failed step below must still reach its fallback or the summary.
set -uo pipefail

if [ $# -lt 1 ] || [ $# -gt 2 ] || [ ! -r "$1" ]; then
  echo "usage: go-test-report.sh <go-test-json-file> [<count>]" >&2
  exit 2
fi
file=$1
count=${2:-25}
case "$count" in
  '' | *[!0-9]*)
    echo "go-test-report.sh: count must be a whole number, got [$count]" >&2
    exit 2
    ;;
esac

if ! command -v jq >/dev/null 2>&1; then
  echo "go-test-report.sh: jq not found; printing the raw go test -json stream" >&2
  cat "$file"
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Pass 1 writes {show, unfinished, elapsed}:
#   show        top-level names whose output pass 2 prints: each top-level
#               test that failed or has a subtest that failed, and each that
#               has itself or a subtest started without finishing. Output is
#               chosen per top-level test so a failing subtest prints with
#               its parent's setup lines, as plain go test shows it.
#   unfinished  top-level tests that started and never ended. A timeout's
#               panic lands on the test that was running when it fired.
#   elapsed     seconds per finished top-level test; subtests are left out,
#               since their time is already inside their parent's.
# run and done are keyed by full test name (a subtest can hang while its
# parent waits on it); failed is keyed by top-level name, as show is.
if ! jq -n -R '
  def top: split("/")[0];
  reduce (inputs | try fromjson catch empty | select(type == "object" and (.Test | type) == "string")) as $e
    ({run: {}, done: {}, failed: {}, elapsed: {}};
     if $e.Action == "run" then .run[$e.Test] = true
     elif ($e.Action == "pass" or $e.Action == "fail" or $e.Action == "skip") then
       .done[$e.Test] = true
       | (if $e.Action == "fail" then .failed[$e.Test | top] = true else . end)
       | (if ($e.Test | contains("/")) then . else .elapsed[$e.Test] = ($e.Elapsed // 0) end)
     else . end)
  # Started, with no pass, fail or skip after it (.done[$t] is null).
  | [ (.run | keys[]) as $t | select(.done[$t] | not) | $t ] as $pending
  | {show: ((.failed | keys) + [$pending[] | top] | unique),
     unfinished: [$pending[] | select(contains("/") | not)],
     elapsed: .elapsed}
' "$file" >"$work/sets.json"; then
  echo "go-test-report.sh: could not read $file as go test -json; printing it raw" >&2
  cat "$file"
  exit 1
fi

# Pass 2: the failure output, in stream order. Each line is read raw, so a
# line that isn't JSON prints as it is; of the JSON ones, build errors and
# package-level output (no Test) always print, and a test's output prints
# when its top-level name is in show.
jq -r -R -j --slurpfile s "$work/sets.json" '
  ($s[0].show | map({key: ., value: true}) | from_entries) as $show
  | . as $line
  | (try fromjson catch null) as $e
  | if ($e | type) != "object" then $line + "\n"
    elif $e.Action == "build-output" then ($e.Output // "")
    elif $e.Action != "output" then empty
    elif ($e.Test | type) != "string" then ($e.Output // "")
    elif $show[$e.Test | split("/")[0]] then ($e.Output // "")
    else empty end
' "$file"

if [ "$(jq '.unfinished | length' "$work/sets.json")" -gt 0 ]; then
  echo
  echo "Tests that started and did not finish:"
  jq -r '.unfinished[] | "  " + .' "$work/sets.json"
fi

echo
echo "Slowest $count top-level tests:"
jq -r '.elapsed | to_entries | sort_by(-.value, .key) | .[] | "\(.value)\t\(.key)"' "$work/sets.json" >"$work/elapsed.tsv"
awk -F'\t' -v n="$count" 'NR <= n { printf "%9.2fs  %s\n", $1, $2 }' "$work/elapsed.tsv"
awk -F'\t' '{ sum += $1 } END { printf "%d top-level tests finished, %.1fs summed\n", NR, sum }' "$work/elapsed.tsv"
exit 0
