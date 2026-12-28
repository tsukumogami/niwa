#!/usr/bin/env bash
# check-release-required-checks.sh - hold the release gate's list to real jobs
#
# prepare-release.yml passes a required-checks list to shirabe's reusable
# release workflow, which refuses a release unless the newest result of each
# named check on the release commit is a success. A name that no job produces
# would refuse every release; a name two jobs share collapses to whichever
# finished last. A job left out of the list isn't waited for, so a release goes
# through even when it failed. This check looks for all three before the list
# reaches a release, so it checks both directions: from each line to its job,
# and from the jobs back to the list.
#
# From a line to its job: a line is either a bare check name or
# "<workflow file>: <check name>".
#
# A bare name must be the check-run name of exactly one job in a workflow that
# runs on every push to main: a push trigger that covers main, with no paths or
# paths-ignore filter. A pull request's own checks never run on the merge
# commit, and a path-filtered workflow skips some commits, so neither counts.
#
# A "<file>: <name>" line lets the release dispatch <file> on the release
# commit when the check is missing there, so the workflow may be
# path-filtered. <file> must exist in the workflows directory and have a
# workflow_dispatch trigger, <name> must be the check-run name of exactly one
# of its jobs, and that job's `if:`, when it has one, must hold
# `github.event_name == 'workflow_dispatch'`, so the dispatched run can't
# skip it on some other condition (a paths filter that finds no change).
#
# From the jobs back to the list: when a line names one job of a matrix, every
# job of that matrix needs a line, in either form. A matrix split over several
# jobs grows by one more, and that one's line is easily forgotten. A job of a
# listed matrix whose name can't be worked out (below) fails too.
#
# And when a job `needs` one that a line names, everything else it needs has to
# be listed as well. Such a job stands for all the jobs it waits for, as "Test
# (ubuntu-latest)" does for the Linux jobs of test.yml, and a list with some of
# them would let a release through when one of the others failed. The waiting
# job itself needs no line: it isn't there while they run, and the release
# would take that for a missing check and start the workflow again. A list that
# names only the waiting job is accepted, since it passes only when they all
# did. A needed job that calls a reusable workflow, or whose matrix isn't
# worked out (below), can't be compared and fails.
#
# What this can't see: a new job outside every listed matrix that no job needs
# together with a listed one. Not every job is meant to hold up a release, so a
# job or a matrix no line names is accepted then, and nothing here says when
# one of them should have been listed.
#
# Check-run names are worked out as GitHub does: the job's name (its id when it
# has none), and for a matrix job one name per combination, either with the
# matrix values substituted into the name or appended in parentheses. A name
# that still holds an expression after that (a matrix built from another job's
# output, say) can't be known here and matches nothing. Nor is a matrix worked
# out that has an include or exclude beside its axes: a line for a job of one
# fails, though the job may be real.
#
# The list must not be empty: an empty list turns the gate off.
#
# Usage: scripts/check-release-required-checks.sh [caller] [workflows-dir]
#   caller defaults to .github/workflows/prepare-release.yml,
#   workflows-dir to the caller's directory.
# Exit: 0 every line matches exactly one job and no job that belongs with a
# listed one is without a line; 1 a line fails or a job is missing (each printed); 2 usage,
# or a file yq can't read. Needs yq (mikefarah v4) and jq.
# The jq program and the workflow text hold literal ${{ }} on purpose.
# shellcheck disable=SC2016
set -euo pipefail

caller=${1:-.github/workflows/prepare-release.yml}
dir=${2:-$(dirname "$caller")}

for t in yq jq; do
  if ! command -v "$t" >/dev/null; then
    echo "check-release-required-checks: $t is required" >&2
    exit 2
  fi
done
if [ ! -f "$caller" ] || [ ! -d "$dir" ]; then
  echo "check-release-required-checks: no caller at $caller or no directory $dir" >&2
  exit 2
fi

# The list from the job that calls shirabe's release.yml.
if ! list=$(yq -o=json '.' "$caller" | jq -r '
    [.jobs[] | select((.uses // "") | test("/\\.github/workflows/release\\.yml@"))]
    | if length == 1 then .[0].with["required-checks"] // "" else error("expected one job calling release.yml, found \(length)") end'); then
  echo "check-release-required-checks: cannot read the required-checks list from $caller" >&2
  exit 2
fi

lines=()
while IFS= read -r line; do
  line=$(printf '%s' "$line" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')
  [ -n "$line" ] && lines+=("$line")
done <<<"$list"

if [ "${#lines[@]}" -eq 0 ]; then
  echo "empty: $caller passes no required-checks, so the release gate is off"
  exit 1
fi

# One line per job of a workflow, a matrix job once per combination, and none
# for a call of a reusable workflow or for a matrix that isn't worked out:
# "<always-run push 0|1>\t<dispatchable 0|1>\t<if>\t<check-run name>\t<job id>\t<name as worked out>".
# The check-run name is empty when it's unknowable (still holds an expression),
# so no list line matches it; the last field then shows what is left of it.
JQ_JOBS='
def on_obj:
  if type == "string" then {(.): null}
  elif type == "array" then (map({(.): null}) | add)
  else . end;
def covers_main:
  if . == null then true
  else ((.branches // null) as $b | (."branches-ignore" // null) as $i
        | (($b == null) or ($b | index("main") != null))
          and (($i == null) or ($i | index("main") == null))
          and (has("paths") | not) and (has("paths-ignore") | not)
          and (((has("tags") or has("tags-ignore")) and (has("branches") | not)) | not))
  end;
def combos($m):
  if $m == null then [null]
  elif ($m | type) != "object" then []
  else
    ($m | del(.include, .exclude)) as $axes
    | if ($axes | length) == 0 then
        (($m.include // []) | if type == "array" and all(type == "object") then . else [] end)
      elif (($m.include // []) | length) > 0 or (($m.exclude // []) | length) > 0 then []
      elif ([$axes[] | type] | all(. == "array")) | not then []
      else reduce ($axes | to_entries[]) as $e ([{}];
             [.[] as $c | $e.value[] | $c + {($e.key): .}])
      end
  end;
def subst($c):
  reduce ($c | to_entries[]) as $e (.;
    gsub("\\$\\{\\{\\s*matrix\\." + $e.key + "\\s*\\}\\}"; ($e.value | tostring)));
(.on | on_obj) as $on
| (if ($on | has("push")) and ($on.push | covers_main) then 1 else 0 end) as $always
| (if ($on | has("workflow_dispatch")) then 1 else 0 end) as $disp
| .jobs | to_entries[] | select(.value.uses == null)
| .key as $id
| (.value.name // .key) as $n
| ((.value.if // "") | tostring | gsub("[\t\n]"; " ")) as $if
| combos(.value.strategy.matrix) as $cs
| $cs[] as $c
| (if $c == null then $n
   elif ($n | test("\\$\\{\\{")) then ($n | subst($c))
   else "\($n) (\([$c[] | tostring] | join(", ")))"
   end) as $name
| (if ($name | test("\\$\\{\\{")) then "" else $name end) as $known
| "\($always)\t\($disp)\t\($if)\t\($known)\t\($id)\t\($name)"'

# jobs_of <file>: the job lines of one workflow file.
jobs_of() {
  yq -o=json '.' "$1" | jq -r "$JQ_JOBS"
}

# needs_of <file>: what each job of one workflow file waits for:
# "<job id>\t<id of a job it needs>".
needs_of() {
  yq -o=json '.' "$1" | jq -r '
    .jobs | to_entries[] | .key as $id
    | .value.needs // [] | (if type == "array" then .[] else . end)
    | "\($id)\t\(.)"'
}

# The jobs a bare name can mean: "<workflow file>\t<job id>\t<check-run name>".
always=""
for wf in "$dir"/*.yml "$dir"/*.yaml; do
  [ -f "$wf" ] || continue
  if ! out=$(jobs_of "$wf"); then
    echo "check-release-required-checks: cannot read $wf" >&2
    exit 2
  fi
  [ -n "$out" ] || continue
  always+=$(printf '%s\n' "$out" | awk -F '\t' -v wf="$(basename "$wf")" '$1 == 1 { print wf FS $5 FS $4 }')$'\n'
done

# The jobs the list's lines name:
# "<workflow file>\t<job id>\t<check-run name>\t<what the line puts before the name>".
# An ambiguous line counts for every job it fits: left out, its name would be
# called missing from a matrix that is listed whole.
listed=""
fail=0
# A name reaches awk through the environment and is compared as text (the ""):
# awk -v would read a backslash in it as an escape, and 1 would equal 1.0.
for l in "${lines[@]}"; do
  # The same split the release's runner makes: a workflow file, a colon,
  # at least one space, then the check name.
  wf=$(printf '%s\n' "$l" | sed -n 's/^\([A-Za-z0-9._-]*\.ya*ml\):[[:space:]][[:space:]]*.*$/\1/p')
  if [ -z "$wf" ]; then
    matches=$(printf '%s' "$always" | n="$l" awk -F '\t' '$3 "" == ENVIRON["n"] ""')
    count=$(printf '%s' "$matches" | grep -c . || true)
    [ "$count" -eq 0 ] || listed+=$(printf '%s\n' "$matches" | awk '{ print $0 "\t" }')$'\n'
    if [ "$count" -eq 0 ]; then
      echo "unknown: '$l' is not a job of any workflow that runs on every push to main"
      fail=1
    elif [ "$count" -gt 1 ]; then
      echo "ambiguous: '$l' is the name of $count always-run push jobs; the gate would read only the newest"
      fail=1
    fi
    continue
  fi
  name=$(printf '%s\n' "$l" | sed 's/^[A-Za-z0-9._-]*\.ya*ml:[[:space:]]*//')
  if [ ! -f "$dir/$wf" ]; then
    echo "unknown: '$l' names $wf, which is not a workflow in $dir"
    fail=1
    continue
  fi
  if ! out=$(jobs_of "$dir/$wf"); then
    echo "check-release-required-checks: cannot read $dir/$wf" >&2
    exit 2
  fi
  if [ "$(printf '%s\n' "$out" | awk -F '\t' 'NR == 1 { print $2 }')" != 1 ]; then
    echo "undispatchable: '$l' names $wf, which has no workflow_dispatch trigger, so the release can't run it"
    fail=1
    continue
  fi
  matches=$(printf '%s\n' "$out" | n="$name" awk -F '\t' '$4 "" == ENVIRON["n"] ""')
  count=$(printf '%s' "$matches" | grep -c . || true)
  [ "$count" -eq 0 ] || listed+=$(printf '%s\n' "$matches" | awk -F '\t' -v wf="$wf" '{ print wf FS $5 FS $4 FS wf ": " }')$'\n'
  if [ "$count" -eq 0 ]; then
    echo "unknown: '$l' is not a job of $wf"
    fail=1
  elif [ "$count" -gt 1 ]; then
    echo "ambiguous: '$l' is the name of $count jobs of $wf; the gate would read only the newest"
    fail=1
  else
    # A job with an if: must let a dispatch through on its own, with an
    # == comparison of github.event_name to workflow_dispatch. A condition on
    # anything else, another job's paths-filter output say, can be false on
    # the dispatched run, and a != comparison reads the other way. This reads
    # the text and doesn't evaluate it: `... == 'workflow_dispatch' && false`
    # would pass.
    cond=$(printf '%s\n' "$matches" | awk -F '\t' '{ print $3 }')
    if [ -n "$cond" ] && ! grep -qE "github\.event_name[[:space:]]*==[[:space:]]*['\"]workflow_dispatch['\"]" <<<"$cond"; then
      echo "skipped-on-dispatch: '$l' is a job whose if: doesn't compare github.event_name == 'workflow_dispatch', so a dispatched $wf could skip it"
      fail=1
    fi
  fi
done

# Back from the jobs to the list: each job a line named, once, with every
# combination of its matrix. A job with no matrix has one, the one listed. A
# missing name is printed in the form of the first line that names its matrix.
# Then the jobs that a job needs together with a listed one.
named=$(printf '%s' "$listed" | awk -F '\t' '!seen[$1 FS $2]++ { print $1 FS $2 FS $4 }')

# unlisted <workflow file> <its job lines> <job id> <what a line puts before the
# name> <why the job belongs in the list>: prints the checks of the job that
# have no line.
unlisted() {
  awk -F '\t' -v wf="$1" -v id="$3" -v prefix="$4" -v why="$5" '
    NR == FNR { if ($1 == wf && $2 "" == id "") have[$3] = 1; next }
    $5 "" != id "" { next }
    { found = 1 }
    $4 == "" {
      printf "unknowable: \047%s\047 of %s is %s, but its check name can\047t be worked out here; give its matrix entry a literal value for everything the name uses\n", $6, wf, why
      next
    }
    !($4 in have) {
      printf "missing: \047%s%s\047 of %s is %s, but has no line of its own; add it to required-checks\n", prefix, $4, wf, why
    }
    END {
      if (!found) printf "unknowable: the job %s of %s is %s, but its check names can\047t be worked out here: it calls a reusable workflow, isn\047t there, or has a matrix with an include or exclude beside its axes\n", id, wf, why
    }' <(printf '%s' "$listed") <(printf '%s\n' "$2")
}

while IFS= read -r wf; do
  [ -n "$wf" ] || continue
  if ! out=$(jobs_of "$dir/$wf") || ! needs=$(needs_of "$dir/$wf"); then
    echo "check-release-required-checks: cannot read $dir/$wf" >&2
    exit 2
  fi
  missing=$(
    while IFS=$'\t' read -r id prefix; do
      unlisted "$wf" "$out" "$id" "$prefix" "a job of a matrix the list names"
    done < <(awk -F '\t' -v wf="$wf" '$1 == wf { print $2 FS $3 }' <<<"$named")
    # "<id of a job without a line>\t<the job that needs it>\t<prefix>", each
    # job without a line once.
    while IFS=$'\t' read -r id by prefix; do
      unlisted "$wf" "$out" "$id" "$prefix" "needed by the job $by together with jobs the list names"
    done < <(awk -F '\t' -v wf="$wf" '
      NR == FNR { if ($1 == wf) prefix[$2] = $3; next }
      { by[++n] = $1; needed[n] = $2 }
      $2 in prefix && !($1 in form) { form[$1] = prefix[$2] }
      END {
        for (i = 1; i <= n; i++)
          if (by[i] in form && !(needed[i] in prefix) && !seen[needed[i]]++)
            print needed[i] FS by[i] FS form[by[i]]
      }' <(printf '%s\n' "$named") <(printf '%s\n' "$needs"))
  )
  if [ -n "$missing" ]; then
    printf '%s\n' "$missing"
    fail=1
  fi
done < <(awk -F '\t' '!seen[$1]++ { print $1 }' <<<"$named")
exit "$fail"
