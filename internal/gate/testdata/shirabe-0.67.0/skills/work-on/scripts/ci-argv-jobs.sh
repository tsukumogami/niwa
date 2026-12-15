#!/usr/bin/env bash
# ci-argv-jobs.sh -- which pull-request jobs run a given command: the
# argv-to-job lookup run-verification.sh --plan and --twins place commands by.
# Part of the work-on skill
#
# run-verification.sh sources it; run as a command, it answers the same
# questions as subcommands (Usage, below). It reads a ref's workflows through the coverage reader
# (scripts/ci-coverage-lib.sh: ccov_map_load, ccov_workflows_load,
# ccov_model) and answers two questions: for each command, given as the argv
# a step must run, which jobs of a pull request against the default branch run
# that argv, as a step's own or through a suite list the step runs (`jobs`);
# and whether each declared twin's workflow and job are in the ref (`twins`).
# It is kept apart from run-verification.sh, and small, so it can move into
# the coverage library as is.
#
# A job runs a command for a pull request when all of these hold:
#   - its workflow is started by the pull request itself (`pull_request`, or
#     `pull_request_target` without it; the reader's `pr_started`), and that
#     trigger's filters admit this change: `types`, when present, lists both
#     `opened` and `synchronize`, so every head of the pull request runs it;
#     `branches` admits the default branch and `branches-ignore` does not;
#     `paths` admits at least one changed path and `paths-ignore` leaves at
#     least one out. Patterns are GitHub's: `**` crosses `/`, `*` does not,
#     a leading `!` excludes, the last match deciding;
#   - the job has no `if`, or one that is exactly
#     `github.event_name == 'pull_request'` (any other `if`, even one a pull
#     request passes, such as `always()`, is read as no twin: a later reading
#     can admit more), and every job it `needs`, followed through their own
#     `needs`, has such an `if` too (GitHub skips a job whose needed job was
#     skipped, so a need gated on a label, an actor or a draft keeps the job
#     off the pull request; a need the workflow doesn't define is read the
#     same way), has no `continue-on-error` other than `false` (a
#     job whose failure doesn't fail the check covers nothing), calls no
#     reusable workflow, sets no working
#     directory, and a pull request runs it on Linux or macOS: the reader's
#     platforms name one, and when its `runs-on` or matrix is an expression
#     that names `pull_request`, the pull-request side of it (the text after
#     `'pull_request'`, up to `||`) is what is read, so a job whose pull-request
#     runner names neither is no twin, whatever it runs on the default branch.
#     A macOS job counts as a Linux one does: hosted CI is what the merge
#     rests on, so a job covers a command on whichever OS the pull request
#     runs it;
#   - one of its `run:` steps has no `if`, or an `if` that is exactly
#     `runner.os == 'Linux'` or `runner.os == 'macOS'` naming an OS the job
#     runs on for a pull request, has no `continue-on-error` other than
#     `false`, sets no working directory, and either is exactly the argv: the
#     reader's argv for a single command whose first word is a script in the
#     tree, or, for a step the reader keeps as text because its first word is
#     not one, the text split on blanks when it holds only the characters a
#     path or flag is written with. A leading `./` is set aside on both sides,
#     as the reader does.
#   - or one such step runs a suite list (`scripts/run-suites.sh --list
#     <file>`, the reader's list step) and the argv is the `run` of a coverage
#     unit the reader joins to an entry of that list, and a pull request
#     starts that entry: its events name `pr`, its flags don't say
#     `ready-only`, no `SUITE_SLICE` is set in the step's env, its job's or
#     its workflow's (one a step writes to $GITHUB_ENV can't be seen), and
#     its paths are
#     `*` or a changed path matches one of them as the runner's `case` does
#     (`*` crossing `/`; a pattern with `[` is read as matching nothing).
#     SUITE_SLICE is the only env guard here: a step that pins SUITE_EVENT
#     to anything but `pr` isn't read, and the map's drift check is what
#     holds the SUITE_EVENT a list step of a unit sets to `pr` (references/verification-map.md, the coverage drift check).
#     SUITE_SIGNOFF is no guard either: the runner skips only an entry a
#     local run signed off at this head, which ran it. For the same reason
#     a list step may also carry the sign-off `if`, exactly
#     `steps.<id>.outputs.all_signed_off != 'true'` where the job's step
#     `<id>` runs `scripts/signoff-decide.sh` on the same list, setting no
#     working directory, and neither step sets SUITE_EVENT or SUITE_READY
#     of its own, so both read the job's: it skips the step only when every
#     entry the runner would start is signed off. A step that isn't a list
#     step gets no such leave.
# Anything else is no twin. The lookup only ever finds fewer jobs than run:
# a command it finds no job for runs locally, so a doubt costs a local run,
# never a skipped check.
#
# Usage, sourced (the functions) or run (the subcommands, the same arguments):
#   ci-argv-jobs.sh model <repo root> <ref> <map file> <out dir>
#   ci-argv-jobs.sh jobs <out dir> <targets json> <changed json> <default branch>
#   ci-argv-jobs.sh twins <out dir> <twins json>
#
#   ciaj_model <repo root> <ref> <map file> <out dir>
#       Writes <out dir>/wfs.jsonl (the ref's workflows, as
#       ccov_workflows_load writes them) and <out dir>/model.json
#       (ccov_model's join, with the map's coverage units). The reader reads
#       the whole tree at <ref>, written into <out dir>/root: the workflows
#       (every .yml or .yaml directly under .github/workflows/), the suite
#       lists their steps run and the scripts their steps name, so a unit run
#       through a list is joined to the job that runs the list. Returns 2,
#       the reason on stderr, when the reader's tools are missing or it can't
#       read the tree, the map or a workflow.
#   ciaj_jobs <out dir> <targets json> <changed json> <default branch>
#       Prints one JSON array, an entry per target: {key, jobs:
#       [{workflow, job}...], missing: [<argv no job runs>...]}.
#       A target is {key, argvs: [[<word>...]...]}: the argvs one placement
#       needs run, every one of them (a command's own, or each of its
#       coverage units' `run`). `jobs` lists only the jobs that run every
#       one of the argvs: a placement records one job, the one its checks
#       are waited on and re-read by, so argvs spread over several jobs
#       place nothing. Returns 2 when jq fails.
#   ciaj_twins <out dir> <twins json>
#       Prints one JSON array, an entry per declared twin {key, workflow,
#       job}: the twin with `present` true or false. A twin is present when
#       its workflow (a path from the root, `./` set aside) is one of the
#       ref's workflows and one of its jobs is the job: its id or its `name`
#       equal to it, or, for a job with a matrix, to the part before a
#       trailing ` (<values>)`, or, for a job that calls a reusable workflow,
#       to the part before ` / `, with its ` (<values>)` set aside when the
#       calling job has a matrix. This is looser than the check names GitHub
#       reports (a bare id or matrix job passes too): it only has to tell a
#       twin that is gone from one that is there. A job whose `name` is an expression can't be
#       read and counts as present. Returns 2 when jq fails.
#
# Bash 3.2: no associative arrays, no mapfile. Each function runs in a
# subshell, so sourcing the coverage reader leaves the caller's shell as it
# was.

CIAJ_DIR=${BASH_SOURCE[0]%/*}
[ "$CIAJ_DIR" != "${BASH_SOURCE[0]}" ] || CIAJ_DIR=.
CIAJ_LIB="$CIAJ_DIR/../../../scripts/ci-coverage-lib.sh"

# shellcheck disable=SC2016 # a jq program: its $names are jq's, not the shell's
CIAJ_JOBS_JQ='
def norm: if length > 0 then [(.[0] | ltrimstr("./"))] + .[1:] else . end;
def list: if type == "array" then map(tostring) elif type == "string" then [.] else [] end;
def gh_re: "^" + (split("**")
                  | map(gsub("(?<c>[.(){}|^$\\\\])"; "\\\(.c)") | gsub("\\*"; "[^/]*"))
                  | join(".*")) + "$";
def admits($s): reduce .[] as $p (false;
    if ($p | startswith("!")) then (if ($s | test($p[1:] | gh_re)) then false else . end)
    else (if ($s | test($p | gh_re)) then true else . end) end);
# The trigger a pull request starts the workflow by: pull_request, else
# pull_request_target, as the reader reads it. {} when it carries no filter.
def pr_on:
  (.on // .["true"] // null) as $on
  | if ($on | type) != "object" then {}
    elif $on | has("pull_request") then ($on.pull_request // {} | if type == "object" then . else {} end)
    else ($on.pull_request_target // {} | if type == "object" then . else {} end) end;
def reaches($changed; $base):
  pr_on as $f
  | (($f | has("types") | not) or (($f.types | list) as $t | ($t | index(["opened"])) != null and ($t | index(["synchronize"])) != null))
    and (($f | has("branches") | not) or ($f.branches | list | admits($base)))
    and (($f | has("branches-ignore") | not) or ($f["branches-ignore"] | list | admits($base) | not))
    and (($f | has("paths") | not) or any($changed[]; . as $c | $f.paths | list | admits($c)))
    and (($f | has("paths-ignore") | not) or any($changed[]; . as $c | $f["paths-ignore"] | list | admits($c) | not));
# The operating systems a pull request runs the job on, linux and/or macos:
# an expression naming pull_request is read for its pull-request side;
# anything else by the platforms the reader gives.
def oses: [if test("ubuntu|linux"; "i") then "linux" else empty end,
           if test("macos"; "i") then "macos" else empty end];
def pr_oses($j; $doc):
  ([$doc.jobs[$j.job]["runs-on"], ($doc.jobs[$j.job].strategy.matrix? // null)] | tojson) as $text
  | if ($text | test("pull_request")) then
      $text | split("pull_request")[1:] | join("pull_request") | split("||")[0] | oses
    else ($j.platforms // []) | map(select(. == "linux" or . == "macos")) end;
# A step a pull request runs on one of the operating systems of the job: no if,
# or a plain runner.os comparison naming one of them.
def step_on($os):
  if . == null then true
  else (capture("^\\s*(\\$\\{\\{\\s*)?runner\\.os\\s*==\\s*\u0027(?<os>Linux|macOS)\u0027\\s*(\\}\\}\\s*)?$")? // null) as $m
    | $m != null and ($os | index([$m.os | ascii_downcase])) != null end;
# A list step`s if that skips it only when a local run signed off, at this
# head, every entry of its list the runner would start: exactly
# steps.<id>.outputs.all_signed_off != true (quoted), where the job`s step
# <id> runs scripts/signoff-decide.sh on that same list, with no working
# directory, and neither that step nor the list step ($lenv is its env)
# sets SUITE_EVENT or SUITE_READY of its own: both read the job`s, so the
# decide step selects the entries the list step does. A signed-off entry
# ran and passed locally at the head, so the skip leaves no check unrun.
def own_event_env:
  (. // {}) | type != "object" or has("SUITE_EVENT") or has("SUITE_READY");
def signoff_if($dsteps; $file; $lenv):
  type == "string"
  and ($lenv | own_event_env | not)
  and ((capture("^\\s*(\\$\\{\\{\\s*)?steps\\.(?<id>[A-Za-z0-9_-]+)\\.outputs\\.all_signed_off\\s*!=\\s*\u0027true\u0027\\s*(\\}\\}\\s*)?$")? // null) as $m
       | $m != null
         and any(($dsteps | if type == "array" then .[] else empty end);
                 type == "object" and .id == $m.id and (.run | type) == "string"
                 and (has("working-directory") | not)
                 and (.env | own_event_env | not)
                 and ([.run | splits("\\s+") | select(length > 0) | ltrimstr("./")] as $w
                      | $w == ["bash", "scripts/signoff-decide.sh", $file]
                        or $w == ["scripts/signoff-decide.sh", $file])));
# A job a pull request runs, by its if: none, or exactly
# the comparison of github.event_name with the pull_request string (either
# order, inside an expression or not).
def job_pr_if: . == null or (type == "string" and test("^\\s*(\\$\\{\\{\\s*)?(github\\.event_name\\s*==\\s*\u0027pull_request\u0027|\u0027pull_request\u0027\\s*==\\s*github\\.event_name)\\s*(\\}\\}\\s*)?$"));
# Every job the named one needs, followed through their own needs, is one a
# pull request runs by its if: GitHub skips a job whose needed job was
# skipped, so a need behind any other if keeps the job off the pull request.
# A need the workflow does not define, or a cycle, is read the same way.
def needs_run($doc; $name; $seen):
  ($doc.jobs[$name].needs | list) | all(.[]; . as $n
    | ($seen | index([$n])) == null and ($doc.jobs[$n] | type) == "object"
      and ($doc.jobs[$n].if | job_pr_if) and needs_run($doc; $n; $seen + [$n]));
# A failure that fails the check: no continue-on-error, or one that is false.
def fails_check: . == null or . == false;
def step_argv:
  if .kind == "command" then .argv
  elif ((.why // "") | startswith("its first word, "))
       and (.text | test("^[A-Za-z0-9_./=:,+@%-]+([ \\t]+[A-Za-z0-9_./=:,+@%-]+)*$"))
    then [.text | splits("[ \\t]+") | select(length > 0)] | norm
  else null end;
# A changed path a pattern of a list entry matches, as the runner`s `case`
# does: `*` crosses `/`, `?` is one character; a pattern with `[` matches
# nothing here, so it never reads as reached when the runner might skip it.
def case_re: "^" + (gsub("(?<c>[.(){}|^$+\\\\])"; "\\\(.c)") | gsub("\\*"; ".*") | gsub("\\?"; ".")) + "$";
def case_hits($changed):
  split(",") | map(sub("^\\s+"; "") | sub("\\s+$"; "")) | map(select(length > 0))
  | any(.[]; . as $g | ($g | test("\\[") | not) and any($changed[]; test($g | case_re)));
# A list entry a pull request starts, as the runner reads it.
def entry_runs($changed):
  (.events | index(["pr"])) != null
  and ((.flags | split(",") | map(sub("^\\s+"; "") | sub("\\s+$"; ""))) | index(["ready-only"])) == null
  and ((.paths | sub("^\\s+"; "") | sub("\\s+$"; "")) == "*" or (.paths | case_hits($changed)));
# The units argvs a list step runs: each unit the reader joined to an entry
# of the list, when a pull request starts that entry and the step sets no
# slice.
def list_argvs($j; $runs; $changed):
  if .kind == "list" and (.list.report | not) and all(.env[]?; .name != "SUITE_SLICE") then
    . as $s
    | $j.list_units[]? | select(.n == $s.n and (.entry | entry_runs($changed)))
    | $runs[.unit] // empty
  else empty end;

($wfs | map({key: .workflow, value: .doc}) | from_entries) as $docs
| ($model[0].map.units // [] | map({key: .id, value: (.run | norm)}) | from_entries) as $runs
| [$model[0].jobs[]
   | . as $j
   | $docs[$j.workflow] as $doc
   | select($j.pr_started == true and $j.uses == null and ($j.if | job_pr_if) and ($j.workdir | not))
   | select($doc | reaches($changed; $base))
   | select($doc.jobs[$j.job]["continue-on-error"] | fails_check)
   | select(needs_run($doc; $j.job; [$j.job]))
   | pr_oses($j; $doc) as $os
   | select($os | length > 0)
   | {workflow: $j.workflow, job: $j.job,
      argvs: [$j.steps[] | select((.workdir | not)
                             and ($doc.jobs[$j.job].steps[.n - 1]["continue-on-error"] | fails_check))
                      | . as $s
                      | if ($s.if | step_on($os)) then
                          ((step_argv | select(. != null)), list_argvs($j; $runs; $changed))
                        elif $s.kind == "list"
                             and ($s.if | signoff_if($doc.jobs[$j.job].steps; $s.list.file;
                                                    $doc.jobs[$j.job].steps[$s.n - 1].env)) then
                          list_argvs($j; $runs; $changed)
                        else empty end]}] as $jobs
| [$targets[]
   | . as $t
   | [$t.argvs[] | norm] as $want
   | {key: $t.key,
      jobs: [$jobs[] | . as $jb | select(all($want[]; . as $a | $jb.argvs | index([$a]) != null)) | {workflow, job}],
      missing: [$want[] | . as $a | select(all($jobs[]; .argvs | index([$a]) == null))]}]
'

# shellcheck disable=SC2016 # a jq program: its $names are jq's, not the shell's
CIAJ_TWINS_JQ='
def bare: ltrimstr("./");
# The job a check of this workflow is named by: its id or its name, a
# matrix job`s name with its values in parentheses, a reusable call`s with
# the called job after ` / ` (and the caller`s values, when it has a matrix).
# Looser than GitHub`s check names on purpose: a bare id or matrix job
# passes, since a twin is only held when it is plainly gone.
def is_job($b; $id; $name; $def):
  $b == $id or $b == $name
  or ((($def.strategy.matrix? // null) != null)
      and (($b | capture("^(?<c>.*) \\(.*\\)$")? // null) as $m
           | $m != null and ($m.c == $id or $m.c == $name)));
def names_job($job):
  .key as $id | .value as $def
  | (($def.name // null) | if type == "string" then . else null end) as $name
  | ($name != null and ($name | test("\\$\\{\\{")))
    or is_job($job; $id; $name; $def)
    or ((($def.uses? // null) | type) == "string"
        and (($job | capture("^(?<b>.*?) / ")? // null) as $m
             | $m != null and is_job($m.b; $id; $name; $def)));
($wfs | map({key: (.workflow | bare), value: .doc}) | from_entries) as $docs
| [$twins[]
   | . as $t
   | ($docs[$t.workflow | bare] // null) as $doc
   | $t + {present: ($doc != null and (($doc.jobs // {}) | type) == "object"
                     and any($doc.jobs | to_entries[]; names_job($t.job)))}]
'

ciaj_model() (
    root=$1 ref=$2 map=$3 out=$4
    # shellcheck source=../../../scripts/ci-coverage-lib.sh
    . "$CIAJ_LIB" || { echo "ci-argv-jobs: could not load the coverage reader" >&2; exit 2; }
    ccov_tools_ok || exit 2
    mkdir -p "$out/root" || { echo "ci-argv-jobs: could not create $out/root" >&2; exit 2; }
    # The whole tree at the ref, as the reader reads a checkout: it finds a
    # step's script in it and joins a step that runs a suite list to the
    # list's units through the list file. git archive honours the tree's
    # .gitattributes: a path marked export-ignore is left out, so a workflow
    # under it reads as not a file below.
    git -C "$root" archive --format=tar -o "$out/tree.tar" "$ref" \
        || { echo "ci-argv-jobs: could not read the tree at $ref" >&2; exit 2; }
    tar -xf "$out/tree.tar" -C "$out/root" \
        || { echo "ci-argv-jobs: could not write the tree at $ref" >&2; exit 2; }
    rm -f "$out/tree.tar"
    names=$(git -C "$root" ls-tree --name-only "$ref" -- .github/workflows/) \
        || { echo "ci-argv-jobs: could not list the workflows at $ref" >&2; exit 2; }
    files=""
    while IFS= read -r wf; do
        case "$wf" in
            .github/workflows/*.yml|.github/workflows/*.yaml) ;;
            *) continue ;;
        esac
        case "${wf#.github/workflows/}" in */*) continue ;; esac
        [ -f "$out/root/$wf" ] || { echo "ci-argv-jobs: $wf at $ref is not a file in git archive's tree (export-ignore in .gitattributes?)" >&2; exit 2; }
        files="$files$out/root/$wf"$'\n'
    done <<EOF
$names
EOF
    ccov_map_load "$map" > "$out/map.json" || exit 2
    # One path per line, none with a blank: the workflow names come from the
    # ls-tree above, under a directory this function made.
    # shellcheck disable=SC2086
    (IFS=$'\n'; ccov_workflows_load "$out/root" "$out/wfs.jsonl" $files) || exit 2
    ccov_model "$out/root" "$out/map.json" "$out/wfs.jsonl" > "$out/model.json" || exit 2
    jq -e '.jobs | type == "array"' "$out/model.json" >/dev/null \
        || { echo "ci-argv-jobs: the coverage reader gave no jobs: $(jq -r '.error // "unreadable"' "$out/model.json")" >&2; exit 2; }
)

ciaj_jobs() (
    jq -cn --slurpfile model "$1/model.json" --slurpfile wfs "$1/wfs.jsonl" \
        --argjson targets "$2" --argjson changed "$3" --arg base "$4" "$CIAJ_JOBS_JQ" \
        || { echo "ci-argv-jobs: the job lookup failed" >&2; exit 2; }
)

ciaj_twins() (
    jq -cn --slurpfile wfs "$1/wfs.jsonl" --argjson twins "$2" "$CIAJ_TWINS_JQ" \
        || { echo "ci-argv-jobs: the twin check failed" >&2; exit 2; }
)

# Run as a command rather than sourced, the same functions are its
# subcommands, so an agent or a script can ask the question in one command.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    set -u
    case "${1-}" in
        model) [ $# -eq 5 ] || { echo "usage: ci-argv-jobs.sh model <repo root> <ref> <map file> <out dir>" >&2; exit 2; }
               ciaj_model "$2" "$3" "$4" "$5"; exit $? ;;
        jobs) [ $# -eq 5 ] || { echo "usage: ci-argv-jobs.sh jobs <out dir> <targets json> <changed json> <default branch>" >&2; exit 2; }
              ciaj_jobs "$2" "$3" "$4" "$5"; exit $? ;;
        twins) [ $# -eq 3 ] || { echo "usage: ci-argv-jobs.sh twins <out dir> <twins json>" >&2; exit 2; }
               ciaj_twins "$2" "$3"; exit $? ;;
        *) echo "usage: ci-argv-jobs.sh model|jobs|twins ..." >&2; exit 2 ;;
    esac
fi
