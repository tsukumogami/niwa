#!/usr/bin/env bash
# board-verdict.sh -- read the CI board at a pull request's head (or at a sha)
# and judge whether it really ran. Read-only: it writes nothing to GitHub or
# koto, reads nothing from stdin or koto context, and takes no value from the
# coordinator but the repository and the number.
#
# Usage:
#   board-verdict.sh --repo <owner/repo> --pr <n> [--head-only]
#   board-verdict.sh --repo <owner/repo> --sha <40-hex> --base <branch>
#
# The reads, in order, every one `gh api --method GET` or a GraphQL query,
# each at most two attempts 1 s apart (the jobs listings excepted, below), all
# inside a 24-second deadline:
#   1. snapshot: one paginated GraphQL query for the pull request's state,
#      head, head branch and repository, base, merge state and every check
#      context at the head commit with isRequired. The commit's oid and every
#      page must agree on the head H; the contexts collected must equal their
#      totalCount. A merge state of UNKNOWN is re-read once after 2 s.
#   2. runs:  repos/R/actions/runs?head_sha=H (every event and branch); the
#      count must equal total_count; runs for another sha are ignored.
#      Each run needs its workflow_id, event and created_at, the key and the
#      order supersession reads (below).
#   3. jobs:  repos/R/actions/runs/<id>/jobs?filter=all, paginated, for every
#      completed run that isn't skipped or startup_failure. The count must
#      equal total_count over every entry, every attempt's; then each job
#      name keeps only its entries from that name's highest run_attempt
#      (default 1), in GitHub's order, which is what the latest-attempt
#      filter lists (GitHub answers that filter with HTTP 502 often, and any
#      listing now and then, shirabe#2524). A listing that fails with a 5xx
#      is tried again after each wait of GH_RETRY_DELAYS (2, 5 and 10 s by
#      default) that fits in what the run has left; a 4xx or any other
#      failure isn't. At the default 10 s bound the 10 s wait never fits, so
#      a listing gets at most three tries, with waits of 2 and 5 s. Six
#      workers read the runs, run i going to worker i % 6, each its share in
#      turn, so a slow listing holds back only its own worker; with that
#      fixed split, a listing that runs to its bound delays the later runs
#      on its worker, which the phase's reserve still bounds. Each run's
#      listing has its own bound of 10 s (BOARD_RUN_SECS may lower it,
#      1..10, for tests), and the jobs phase stops 8 s before the deadline,
#      leaving that for the reads after it: each try runs for the smaller of
#      what the run and the phase have left, and a retry wait that doesn't
#      fit what is left ends the run's read. A listing that ran out of time,
#      failed after its retries or failed at once leaves the run unread
#      (shirabe#2526): the read goes on, the run's jobs are absent, and it
#      is a jobs-unread reason. Nobody read its jobs, so no later run can
#      answer for them. A run a later run replaced (below) is still named
#      jobs-unread when its listing went unread, since without the listing
#      its check runs can't be told apart from the head's. A listing that
#      answered but doesn't parse is still read-failed. For each job that
#      never ran (below), at
#      most ten, its check run's annotations (repos/R/check-runs/<job>/
#      annotations), for the reason GitHub gives; that read only words the
#      reason, so one that fails leaves the job not run with no message.
#   4. the required set: the union of classic branch protection
#      (repos/R/branches/<base>), the branch rules (repos/R/rules/branches/
#      <base>) and every rollup entry with isRequired. An unreadable source is
#      an error, never "requires nothing". A name that protection or a ruleset
#      pins to an app matches only check runs from that app.
#   5. files:  repos/R/pulls/N/files, for the workflows-changed note.
#   6. the remote ref last: repos/<head repo>/git/ref/heads/<head branch> must
#      still be H, so a push during the read shows as a moved head.
# When the token can't read checks (GitHub refuses the snapshot's rollup, or
# the commit's check runs, with a 403 or "Resource not accessible"), the
# snapshot is read again without the rollup and the check contexts are the
# Actions jobs from reads 2 and 3, each a check run named for its job from
# the GitHub Actions app, and the commit's statuses (repos/R/commits/H/
# status). `source` says which was read (`checks` or `actions`), and a
# `checks-refused` note says what was refused. Only a refusal falls back; any
# other failed read is still an error. The board is judged the same way from
# either source, verified included. The required set is then protection and
# the branch rules alone, both still read and still an error when unreadable;
# the branch rules carry every ruleset that applies, the organisation's too.
# What the token can't see is never a pass: a required check no job and no
# status answers, once every run has finished, is required-unreadable (it may
# exist only as a check run from another app), and so is a ruleset's
# `workflows` or `code_scanning` rule, whose checks the rules don't name.
# While a run is unread, a required check nothing answers may be one of that
# run's jobs: it reads UNREAD, with no reason of its own (jobs-unread already
# makes the board an error).
# Either is an error, so the board reads error:board-read, never verified. A
# required check with no app pin is matched by name, as GitHub matches it, so
# an Actions job or a status of the same name answers for it. A private
# repository on a plan without rulesets answers the rules read with a 403
# saying so ("Upgrade to GitHub Pro ..."); read from the Actions jobs, no
# ruleset applies to it, so its rules are none. With the checks readable that
# 403 is still required-set-unreadable, as it always was.
# With --sha, there is no pull request: the head is the sha, the required set
# comes from <base>'s protection and rules, and the rollup is the commit's
# check runs and statuses (repos/R/commits/S/check-runs and .../status); no
# merge state, files or ref are read. --head-only reads the snapshot without
# the rollup and the ref, and prints {"verdict":"head","head":H} when both
# agree, else {"verdict":"error:head-moved","head":H,"ref":<ref sha>} or
# another error form.
#
# Output (exit 0): one compact JSON object on stdout, diagnostics on stderr:
#   {"verdict", "head", "source", "pr_state", "merge_state", "reasons":
#    [{code, run?, job?, name?, detail?}], "skipped", "superseded",
#    "required": [{name, source, result}], "counts": {runs, jobs, jobs_ran,
#    required}, "notes": [{code: "workflows-changed", paths} | {code:
#    "checks-refused" | "statuses-refused", detail} | {code:
#    "steps-unlisted", run, job, name, detail}]}
# pr_state is the pull request's state (OPEN, MERGED, CLOSED) when the
# snapshot was read, else null.
# verdict: verified | pending | not-run | unverified | error:board-read |
# error:pr-state | error:deadline (and head | error:head-moved with
# --head-only). Precedence: any read failure or the deadline is an error;
# else any definite failure is unverified; else anything still running is
# pending; else a required check the token can't see (required-unreadable) is
# an error too; else a job that never ran is not-run, so a person is asked
# only once nothing else is running; else verified, which is printed only
# with no reasons and a 40-hex head.
# A job never ran when it completed failure, cancelled or timed_out with no
# step at all: GitHub refused to start it (an account billing block, no
# runner), so it is no verdict on the code and isn't the worker's to fix
# (shirabe#564). It is reported as job-not-run with GitHub's annotation, or
# "no step ran", as its detail; it is not counted as a job that ran, a run
# whose only failures are such jobs isn't a run-conclusion, and a required
# check that is only such a job is required-not-run. A job with steps that
# failed is still job-conclusion, cancelled included.
# A job that ran needs a step that succeeded (job-no-succeeded-step), with one
# exception: a job that concluded success and for which GitHub lists no steps
# at all (shirabe#2528). GitHub says it passed and shows nothing against it,
# so it is a steps-unlisted note, never a failure; its log isn't read, since
# the deadline can't afford it. A job whose listed steps were all skipped is
# still job-no-succeeded-step.
# A later run supersedes an earlier one (shirabe#784). GitHub's own re-run
# is a later attempt of the same run, and only its latest attempt is judged; but
# a pull request event after the first (a body edit, say) starts a new run of
# the same workflow at the same head, and re-running the old run replays its
# old event payload, so its failure would stay red for good. Runs are keyed by
# workflow_id and event, and ordered by created_at, then id; a re-run keeps its
# run's place, since it replays that run's payload. A run without the three
# fields can't be keyed, so it fails the runs read rather than being judged
# alone. Within a key, a job of an earlier run that finished is superseded
# when a later run that wasn't skipped is still going (its jobs aren't read
# yet, so the board reads pending, never verified, until it finishes) or has a
# job of the same name that ran (not skipped, not a job that never ran). An
# earlier run still going is never superseded: it may run a job the later run
# doesn't, so the board waits for it. A finished run whose every job is
# superseded (a run never listed, a startup failure say, has none left) drops
# out whole. A run that completed cancelled is replaced, not partly answered,
# by a later run of its key that completed (not skipped): it drops out whole,
# every job of it, whatever names the later run's jobs have, `by` the latest
# such run (shirabe#2526). A run whose listing was left unread is not one
# with no job read: its jobs are unknown, so it is superseded only by that
# cancelled-run rule, and otherwise stays. Replaced or not, it keeps its
# jobs-unread reason: without the listing, its check runs can't be told
# apart from the head's.
# A superseded job's check run (its id is the job's) drops from the required
# set's contexts too, and a run whose only red jobs are superseded or never
# ran isn't a run-conclusion. Different workflows, or the same workflow on
# another event, never supersede each other, and an earlier green never hides
# a later red. `superseded` holds three shapes: {run, name, latest_attempt,
# earlier} for a run with later attempts, {run, name, by} for a run superseded
# whole and {run, job, name, by} for a job of a run superseded in part, `by`
# being the latest run that superseded it.
# Reason codes (class): board-empty, run-startup-failure,
# run-conclusion, job-conclusion, job-no-runner, job-no-succeeded-step,
# merge-state-dirty (unverified); job-not-run, required-not-run (not-run);
# run-pending, job-pending, required-pending,
# merge-state-unknown, head-moved (pending); required-missing (pending while
# a run is pending, else unverified); required-conclusion (unverified,
# skipped included); read-failed, required-set-unreadable, deadline,
# jobs-unread (error); required-unreadable (error, after unverified and
# pending). board-empty's "every job at the head was skipped" is said only
# when no run is unread.
# `notes` never changes the verdict: a change under .github/workflows/ or
# .github/actions/ is named there, because holding such a pull request would
# be a permission rule of the skill's own; so is a steps-unlisted job.
#
# Exit codes: 0 JSON printed; 2 usage (nothing read); 1 internal failure
# (nothing printed).
set -uo pipefail

PROG=board-verdict
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/board-lib.sh"

usage() { echo "$PROG: $*" >&2; sed -n '/^# Usage:/,/^#   board-verdict.sh --repo <owner\/repo> --sha/p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

REPO= PR= SHA= BASE= HEAD_ONLY=0
while [ $# -gt 0 ]; do
    case "$1" in
        --repo) [ $# -ge 2 ] && [ -z "$REPO" ] || usage "bad --repo"; REPO=$2; shift 2 ;;
        --pr) [ $# -ge 2 ] && [ -z "$PR" ] || usage "bad --pr"; PR=$2; shift 2 ;;
        --sha) [ $# -ge 2 ] && [ -z "$SHA" ] || usage "bad --sha"; SHA=$2; shift 2 ;;
        --base) [ $# -ge 2 ] && [ -z "$BASE" ] || usage "bad --base"; BASE=$2; shift 2 ;;
        --head-only) [ "$HEAD_ONLY" = 0 ] || usage "--head-only twice"; HEAD_ONLY=1; shift ;;
        *) usage "unknown argument [$1]" ;;
    esac
done
bl_repo_ok "$REPO" || usage "--repo [$REPO] is not owner/repo"
if [ -n "$PR" ]; then
    [ -z "$SHA$BASE" ] || usage "--pr excludes --sha and --base"
    bl_pr_ok "$PR" || usage "--pr [$PR] is not a number"
    MODE=pr
else
    [ -n "$SHA" ] && [ -n "$BASE" ] || usage "give --pr, or --sha with --base"
    [ "$HEAD_ONLY" = 0 ] || usage "--head-only needs --pr"
    bl_sha_ok "$SHA" || usage "--sha [$SHA] is not a 40-character lowercase sha"
    bl_branch_ok "$BASE" || usage "--base [$BASE] is not a branch name"
    MODE=sha
fi
OWNER=${REPO%%/*}
NAME=${REPO#*/}

TMPD=$(mktemp -d "${TMPDIR:-/tmp}/board-verdict.XXXXXX") || exit 1
trap 'rm -rf "$TMPD"' EXIT
: > "$TMPD/reasons.jsonl"
# The runs whose jobs listing was left unread: {code: "jobs-unread", run,
# name, detail}, one per line, each an error, replaced run or not, judged
# below.
: > "$TMPD/unread.jsonl"
STOPPED=

# reason <code> [detail]: a finding from the reads themselves.
reason() { jq -nc --arg c "$1" --arg d "${2-}" '{code: $c} + (if $d == "" then {} else {detail: $d} end)' >> "$TMPD/reasons.jsonl"; }
# checks_refused <what>: the token can't read that check source, so the check
# contexts come from the Actions jobs instead (SOURCE=actions); a note names it.
SOURCE=checks
: > "$TMPD/notes.jsonl"
checks_refused() {
    SOURCE=actions
    jq -nc --arg d "$1" --arg r "$REPO" '{code: "checks-refused", detail: "\($d) in \($r) was refused; the checks are the Actions jobs and the commit statuses at the head"}' >> "$TMPD/notes.jsonl"
}
# actions_contexts [status contexts]: the check contexts as the Actions jobs
# read at the head (a job's check run carries the job's name and is GitHub
# Actions'), plus the status contexts in the given file, into
# $TMPD/snap.json. A run still going had no jobs read, so a required check it
# would report reads missing: pending while it runs, unreadable once every run
# is done. A pin to another app (a GitHub Enterprise Server's Actions app has
# its own id) reads the same way: never a pass.
# The GitHub Actions app's id on github.com: every check run a workflow job
# reports comes from it.
ACTIONS_APP=15368
actions_contexts() {
    local st=${1:-/dev/null} base=$TMPD/snap.json
    [ -f "$base" ] || { echo '{"head": null, "merge_state": null}' > "$TMPD/snap.base"; base=$TMPD/snap.base; }
    [ -f "$TMPD/sup.json" ] || echo '{"jobs": []}' > "$TMPD/sup.json"
    jq -c --slurpfile j "$TMPD/jobs.json" --slurpfile st "$st" --slurpfile sup "$TMPD/sup.json" --argjson app "$ACTIONS_APP" '
        .contexts = ([ ($j[0] // {}) | to_entries[] | .value[]
            | select(.id as $i | $sup[0].jobs | index($i) | not)
            | {kind: "check", name, done: (.status == "completed"),
               result: ((if .status == "completed" then (.conclusion // "none") else .status end) | ascii_upcase),
               required: false, app: $app} ]
          + ($st[0] // []))' "$base" > "$TMPD/snap.ctx" || return 1
    mv "$TMPD/snap.ctx" "$TMPD/snap.json"
}
# read_failed <out> <what>: record why a bl_gh read failed.
read_failed() {
    if [ "$(cat "$1.fail" 2>/dev/null)" = deadline ]; then reason deadline "$2"
    else reason read-failed "$2"; fi
}

# ---- the judgement --------------------------------------------------------
# Inputs are files in $TMPD; an absent file means the read didn't happen.
# A job that never ran: it completed red with no step at all. One definition,
# prepended to the judgement and used by the annotations read below, so the
# jobs whose reason is read are the jobs judged not run.
NOT_RUN_DEF='def not_run: .status == "completed" and ((.conclusion // "") | IN("failure", "cancelled", "timed_out"))
  and ((.steps // []) | length) == 0;'
read -r -d '' JUDGE <<'JQ'
def slurp1($f): if ($f | length) > 0 then $f[0] else null end;
def cls: {"board-empty":"u", "run-startup-failure":"u", "run-conclusion":"u",
  "job-conclusion":"u", "job-no-runner":"u", "job-no-succeeded-step":"u",
  "merge-state-dirty":"u", "required-conclusion":"u",
  "job-not-run":"n", "required-not-run":"n",
  "run-pending":"p", "job-pending":"p", "required-pending":"p",
  "merge-state-unknown":"p", "head-moved":"p",
  "read-failed":"e", "required-set-unreadable":"e", "deadline":"e", "jobs-unread":"e",
  "required-unreadable":"r"};
def red: ((.conclusion // "") | IN("success", "skipped")) | not;
slurp1($snap) as $s | slurp1($runs) as $runs0 | slurp1($jobs) as $jobs0
| slurp1($req) as $req | slurp1($ref) as $ref | slurp1($files) as $files
| (slurp1($ann) // {}) as $ann
| (slurp1($sup) // {}) as $sup | ($sup.runs // []) as $sruns | ($sup.jobs // []) as $sjobs
| $reads as $early
| (if $mode == "sha" then $sha else ($s.head // null) end) as $H
# what is judged: the runs and jobs no later run superseded
| (if $runs0 == null then null else [ $runs0[] | select(.id as $i | $sruns | index($i) | not) ] end) as $runs
| (if $jobs0 == null then null else ($jobs0 | with_entries(select((.key | tonumber) as $k | $sruns | index($k) | not)
     | .value |= map(select(.id as $i | $sjobs | index($i) | not)))) end) as $jobs
# every run left unread is an error, a replaced cancelled run too: without its
# listing its check runs can't be told from the head's
| [ $unread[] ] as $UR
# jobs that never ran, and the runs whose every red job is one of them or was
# superseded: no run-conclusion for those
| [ ($jobs // {}) | to_entries[] | .key as $rid | .value[] | . + {run: ($rid | tonumber)} | select(not_run) ] as $NR
| [ ($jobs0 // {}) | to_entries[]
    | select(any(.value[]; red) and all(.value[]; (red | not) or not_run or (.id as $i | $sjobs | index($i) != null)))
    | .key | tonumber ] as $nr_runs
# runs
| ($runs // []) as $R
| [ $R[] | select(.status != "completed")
    | {code: "run-pending", run: .id, name: .name, detail: .status} ] as $rp
| [ $R[] | select(.status == "completed" and .conclusion == "startup_failure")
    | {code: "run-startup-failure", run: .id, name: .name} ] as $rsf
| [ $R[] | select(.status == "completed" and ((.conclusion // "null") | IN("success", "skipped", "startup_failure") | not))
    | select(.id as $i | $nr_runs | index($i) | not)
    | {code: "run-conclusion", run: .id, name: .name, detail: (.conclusion // "null")} ] as $rc
| [ $R[] | select(.status == "completed" and .conclusion == "skipped") | {run: .id, name: .name} ] as $rskip
# jobs, for the runs whose jobs were read
| [ ($jobs // {}) | to_entries[] | .key as $rid | .value[] | . + {run: ($rid | tonumber)} ] as $J
| [ $J[] | select(.status != "completed") | {code: "job-pending", run, job: .id, name, detail: .status} ] as $jp
| [ $J[] | select(.status == "completed" and .conclusion == "skipped") | {run, job: .id, name} ] as $jskip
| [ $J[] | select(.status == "completed" and .conclusion != "skipped" and (not_run | not)) ] as $ran
| [ $NR[] | {code: "job-not-run", run, job: .id, name,
      detail: ((.id | tostring) as $k
               | if ($ann | has($k)) | not then "no step ran (\(.conclusion)); GitHub's reason was not read"
                 elif $ann[$k] != "" then $ann[$k] else "no step ran (\(.conclusion))" end)} ] as $jnot
# A required check answered only by jobs that never ran is not run either.
| ([$NR[].name] - [$ran[].name]) as $nr_names
| [ $ran[] | select(.conclusion != "success") | {code: "job-conclusion", run, job: .id, name, detail: (.conclusion // "null")} ] as $jc
| [ $ran[] | select((.runner_name // "") == "") | {code: "job-no-runner", run, job: .id, name} ] as $jnr
# A job that passed with no steps listed is a note, not a failure (the header).
| [ $ran[] | select(.conclusion == "success" and ((.steps // []) | length) == 0)
    | {code: "steps-unlisted", run, job: .id, name,
       detail: "GitHub lists no steps for a job that concluded success; its log was not read"} ] as $su
| [ $ran[] | ((.steps // []) | length) as $n
    | select($n > 0 or .conclusion != "success")
    | select(([(.steps // [])[] | select(.conclusion == "success")] | length) == 0)
    | {code: "job-no-succeeded-step", run, job: .id, name, detail: "0 of \($n) steps succeeded"} ] as $jns
| (($rp + $jp) | length > 0) as $running
| (if $runs == null then []
   elif ($R | length) == 0 then [{code: "board-empty", detail: "no workflow run at the head"}]
   elif ($ran | length) == 0 and ($running | not) and ($NR | length) == 0 and ($UR | length) == 0 then [{code: "board-empty", detail: "every job at the head was skipped"}]
   else [] end) as $empty
# the required set, without the check runs of superseded jobs
| [ ($s.contexts // [])[] | select(.kind != "check" or ((.id // null) as $i | $i == null or ($sjobs | index($i)) == null)) ] as $ctx
| (if $req == null then [] else
    ($req + [ $ctx[] | select(.required) | {name, source: "rollup", app: null} ])
    | group_by(.name)
    | map({name: .[0].name, source: ([.[].source] | unique), apps: ([.[].app | select(. != null)] | unique)})
   end) as $reqset
| [ $reqset[] | . as $q
    | [ $ctx[] | select(.name == $q.name)
        | select(($q.apps | length) == 0 or (.kind == "check" and (.app as $a | $q.apps | index($a)) != null)) ] as $c
    | [ $c[] | select(.done | not) ] as $pend
    | [ $c[] | select(.done and .result != "SUCCESS") ] as $red
    | [ $red[] | select(.kind == "check" and (.app == null or .app == $actions_app)
                        and (.result | IN("FAILURE", "CANCELLED", "TIMED_OUT"))
                        and (.name as $n | $nr_names | index($n)) != null) ] as $nrc
    | ($red - $nrc) as $bad
    | if ($c | length) == 0 and $source == "actions" and ($UR | length) > 0 then
        # Read from the Actions jobs, a check nothing answers may be a job of
        # a run left unread: jobs-unread already makes the board an error.
        {name: $q.name, source: $q.source, result: "UNREAD", reason: null}
      elif ($c | length) == 0 and ($running | not) and $source == "actions" and ($empty | length) == 0 then
        # Read from the Actions jobs and the statuses, a check nothing
        # answers may still be a check run this token can't see. A board
        # with nothing at the head is already unverified (board-empty).
        {name: $q.name, source: $q.source, result: "UNREADABLE",
         reason: {code: "required-unreadable", name: $q.name, detail: "no Actions job and no commit status reports it, and the token can't read check runs"}}
      elif ($c | length) == 0 then
        {name: $q.name, source: $q.source, result: "MISSING",
         reason: {code: "required-missing", name: $q.name, detail: (if $running then "not reported yet" else "not reported and every run finished" end), cls: (if $running then "p" else "u" end)}}
      elif ($bad | length) > 0 then
        {name: $q.name, source: $q.source, result: $bad[0].result,
         reason: {code: "required-conclusion", name: $q.name, detail: ([$bad[].result] | unique | join(","))}}
      elif ($nrc | length) > 0 then
        {name: $q.name, source: $q.source, result: "NOT_RUN",
         reason: {code: "required-not-run", name: $q.name, detail: "answered only by a job that never ran"}}
      elif ($pend | length) > 0 then
        {name: $q.name, source: $q.source, result: "PENDING",
         reason: {code: "required-pending", name: $q.name, detail: ([$pend[].result] | unique | join(","))}}
      else {name: $q.name, source: $q.source, result: "SUCCESS", reason: null} end ] as $reqj
| [ $reqj[] | .reason | select(. != null) ] as $rr
# a ruleset rule whose checks only the rollup names, unseen from the Actions jobs
| (if $source == "actions" and $req != null then
     [ (slurp1($unseen) // [])[] | {code: "required-unreadable", name: "ruleset rule \(.)",
        detail: "the branch rules require checks through a \(.) rule, which only the check rollup names, and the token can't read checks"} ]
   else [] end) as $ru
# merge state and the ref
| ($s.merge_state // null) as $ms
| (if $ms == "DIRTY" then [{code: "merge-state-dirty", detail: "DIRTY"}]
   elif $ms == "UNKNOWN" then [{code: "merge-state-unknown", detail: "UNKNOWN after a re-read"}]
   else [] end) as $msr
| (if $ref != null and $H != null and $ref != $H then [{code: "head-moved", detail: "the remote ref is \($ref)"}] else [] end) as $hm
| ($early + $UR + $rp + $rsf + $rc + $jp + $jc + $jnr + $jns + $jnot + $empty + $rr + $ru + $msr + $hm) as $all
| [ $all[] | . + {cls: (.cls // cls[.code] // "e")} ] as $allc
| (if $stopped == "pr-state" then "error:pr-state"
   elif any($allc[]; .code == "deadline") then "error:deadline"
   elif any($allc[]; .cls == "e") then "error:board-read"
   elif any($allc[]; .cls == "u") then "unverified"
   elif any($allc[]; .cls == "p") then "pending"
   # A check the token can't see is a read the board couldn't make, but it
   # comes after the worker's red and a board still running: those are
   # verdicts on the code, and a person is asked only once nothing else is.
   elif any($allc[]; .cls == "r") then "error:board-read"
   elif any($allc[]; .cls == "n") then "not-run"
   elif ($H | type) == "string" and ($H | test("^[0-9a-f]{40}$")) then "verified"
   else "error:board-read" end) as $verdict
| [ ($files // [])[] | select(test("^\\.github/(workflows|actions)/")) ] as $wf
| {verdict: $verdict,
   head: $H,
   source: $source,
   pr_state: ($s.state // null),
   merge_state: $ms,
   reasons: [ $allc[] | del(.cls) ],
   skipped: ($rskip + $jskip),
   superseded: ([ ($runs0 // [])[] | select((.run_attempt // 1) > 1) | {run: .id, name, latest_attempt: .run_attempt, earlier: [range(1; .run_attempt)]} ]
                + ($sup.list // [])),
   required: [ $reqj[] | {name, source, result} ],
   counts: {runs: ($R | length), jobs: ($J | length), jobs_ran: ($ran | length), required: ($reqj | length)},
   notes: ((if ($wf | length) > 0 then [{code: "workflows-changed", paths: ($wf | unique)}] else [] end) + $cnotes + $su)}
JQ
JUDGE="$NOT_RUN_DEF
$JUDGE"

PLAN_NO_RULES=0
emit() {
    local f
    [ "$PLAN_NO_RULES" = 1 ] && [ "$SOURCE" = checks ] && reason required-set-unreadable "branch rules of $BASEB"
    for f in snap runs jobs req ref files ann sup unseen; do [ -f "$TMPD/$f.json" ] || : > "$TMPD/$f.json"; done
    jq -nc --arg mode "$MODE" --arg sha "$SHA" --arg stopped "$STOPPED" --arg source "$SOURCE" \
        --argjson actions_app "$ACTIONS_APP" --slurpfile ann "$TMPD/ann.json" \
        --slurpfile cnotes "$TMPD/notes.jsonl" \
        --slurpfile snap "$TMPD/snap.json" --slurpfile runs "$TMPD/runs.json" \
        --slurpfile jobs "$TMPD/jobs.json" --slurpfile req "$TMPD/req.json" \
        --slurpfile ref "$TMPD/ref.json" --slurpfile files "$TMPD/files.json" --slurpfile sup "$TMPD/sup.json" \
        --slurpfile unseen "$TMPD/unseen.json" --slurpfile unread "$TMPD/unread.jsonl" \
        --slurpfile reads "$TMPD/reasons.jsonl" "$JUDGE" || { echo "$PROG: internal: the judgement failed" >&2; exit 1; }
    exit 0
}

# ---- 1. the snapshot ------------------------------------------------------
read -r -d '' Q_FULL <<'GQL'
query($owner: String!, $name: String!, $number: Int!, $endCursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      state isDraft headRefOid headRefName headRepository { nameWithOwner } baseRefName mergeStateStatus
      commits(last: 1) { nodes { commit { oid statusCheckRollup { contexts(first: 100, after: $endCursor) {
        totalCount pageInfo { hasNextPage endCursor }
        nodes { __typename
          ... on CheckRun { databaseId name status conclusion isRequired(pullRequestNumber: $number) checkSuite { app { databaseId } } }
          ... on StatusContext { context state isRequired(pullRequestNumber: $number) } } } } } } }
    }
  }
}
GQL
read -r -d '' Q_HEAD <<'GQL'
query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      state headRefOid headRefName headRepository { nameWithOwner } baseRefName mergeStateStatus
      commits(last: 1) { nodes { commit { oid } } }
    }
  }
}
GQL

# The normalised snapshot, or {"problem": ...}. Every value that later
# builds a path or a JSON field is held to its pattern here.
read -r -d '' NORM_SNAP <<'JQ'
def pr: .data.repository.pullRequest;
def norm:
  if .__typename == "CheckRun" then
    {kind: "check", id: (.databaseId // null), name, done: (.status == "COMPLETED"),
     result: (if .status == "COMPLETED" then (.conclusion // "NONE") else (.status // "NONE") end),
     required: (.isRequired == true), app: (.checkSuite.app.databaseId // null)}
  elif .__typename == "StatusContext" then
    {kind: "status", name: .context, done: ((.state // "PENDING") | IN("PENDING", "EXPECTED") | not),
     result: (.state // "PENDING"), required: (.isRequired == true), app: null}
  else {kind: "other", name: null} end;
. as $pages
| if length == 0 or any(.[]; (.errors // null) != null or ((pr // null) == null)) then {problem: "no pull request in the response"}
  else ($pages[0] | pr) as $p
  | ($p.commits.nodes[0].commit.statusCheckRollup.contexts.totalCount // 0) as $total
  | [ $pages[] | pr.commits.nodes[0].commit.statusCheckRollup.contexts.nodes // [] | .[] | norm ] as $ctx
  | {state: $p.state, head: $p.headRefOid, head_ref: $p.headRefName,
     head_repo: ($p.headRepository.nameWithOwner // null), base: $p.baseRefName,
     merge_state: $p.mergeStateStatus, contexts: $ctx}
  | if ([ $pages[] | pr.headRefOid ] | unique | length) != 1 then {problem: "pages disagree on the head"}
    elif any($pages[]; (pr.commits.nodes[0].commit.oid // "") != $p.headRefOid) then {problem: "the commit node is not the head"}
    elif (.head | type) != "string" or (.head | test("^[0-9a-f]{40}$") | not) then {problem: "the head is not a sha"}
    elif (.merge_state | type) != "string" or (.merge_state | test("^[A-Z_]+$") | not) then {problem: "the merge state is outside its pattern"}
    elif (.state | type) != "string" then {problem: "no state"}
    elif $full and ($ctx | length) != $total then {problem: "\($ctx | length) contexts of \($total)"}
    elif any($ctx[]; (.name | type) != "string" or (.result | type) != "string") then {problem: "a context without a name"}
    else . end
  end
JQ

snapshot() { # snapshot <full 0|1> [fallback]: read and normalise into $TMPD/snap.json
    # Returns 0 read; 1 failed (a reason recorded); 3, only when asked for
    # with `fallback`, the full read was refused and no reason is recorded, so
    # the caller can read the pull request without the rollup.
    local q=$Q_HEAD pag=
    if [ "$1" = 1 ]; then q=$Q_FULL; pag=--paginate; fi
    if ! bl_gh "$TMPD/snap.raw" api graphql $pag -F "owner=$OWNER" -F "name=$NAME" -F "number=$PR" -f "query=$q"; then
        if [ "${2-}" = fallback ] && [ "$(cat "$TMPD/snap.raw.fail" 2>/dev/null)" = refused ]; then return 3; fi
        read_failed "$TMPD/snap.raw" "snapshot"; return 1
    fi
    if ! jq -sc --argjson full "$([ "$1" = 1 ] && echo true || echo false)" "$NORM_SNAP" "$TMPD/snap.raw" > "$TMPD/snap.n"; then
        reason read-failed "snapshot: not JSON"; return 1
    fi
    if jq -e 'has("problem")' "$TMPD/snap.n" >/dev/null; then
        reason read-failed "snapshot: $(jq -r .problem "$TMPD/snap.n")"; return 1
    fi
    mv "$TMPD/snap.n" "$TMPD/snap.json"
}

# ---- 6. the ref (read last) -----------------------------------------------
read_ref() {
    local hr hb
    hr=$(jq -r '.head_repo // ""' "$TMPD/snap.json")
    hb=$(jq -r '.head_ref // ""' "$TMPD/snap.json")
    bl_repo_ok "$hr" && bl_branch_ok "$hb" || { reason read-failed "head repository or branch outside its pattern"; return 1; }
    if ! bl_gh "$TMPD/ref.raw" api --method GET "repos/$hr/git/ref/heads/$hb"; then
        read_failed "$TMPD/ref.raw" "ref"; return 1
    fi
    jq -c '.object.sha // "" | select(test("^[0-9a-f]{40}$"))' "$TMPD/ref.raw" > "$TMPD/ref.json"
    [ -s "$TMPD/ref.json" ] || { rm -f "$TMPD/ref.json"; reason read-failed "ref: no sha"; return 1; }
}

if [ "$MODE" = pr ]; then
    if [ "$HEAD_ONLY" = 1 ]; then
        snapshot 0 || { jq -nc '{verdict: "error:board-read", head: null}'; exit 0; }
        H=$(jq -r .head "$TMPD/snap.json")
        if [ "$(jq -r .state "$TMPD/snap.json")" != OPEN ]; then
            jq -nc --arg h "$H" '{verdict: "error:pr-state", head: $h}'; exit 0
        fi
        read_ref || { V=error:board-read; grep -q '"deadline"' "$TMPD/reasons.jsonl" && V=error:deadline
                      jq -nc --arg v "$V" --arg h "$H" '{verdict: $v, head: $h}'; exit 0; }
        R=$(jq -r . "$TMPD/ref.json")
        if [ "$R" = "$H" ]; then jq -nc --arg h "$H" '{verdict: "head", head: $h}'
        else jq -nc --arg h "$H" --arg r "$R" '{verdict: "error:head-moved", head: $h, ref: $r}'; fi
        exit 0
    fi
    FULL=1
    snapshot 1 fallback; rc=$?
    if [ $rc -eq 3 ]; then
        # The token can't read the check rollup: read the pull request
        # without it, and judge the checks from the Actions jobs instead.
        echo "$PROG: the check rollup of $REPO#$PR was refused; reading the checks from the Actions runs" >&2
        checks_refused "the pull request's check rollup"
        FULL=0
        snapshot 0 || emit
    elif [ $rc -ne 0 ]; then
        emit
    fi
    if [ "$(jq -r .state "$TMPD/snap.json")" != OPEN ]; then
        echo "$PROG: pull request #$PR is $(jq -r .state "$TMPD/snap.json")" >&2
        STOPPED=pr-state; emit
    fi
    if [ "$(jq -r .merge_state "$TMPD/snap.json")" = UNKNOWN ]; then
        # GitHub computes the merge state lazily; give it one more look.
        [ "$(bl_left)" -gt 2 ] && sleep 2
        snapshot $FULL || emit
        [ "$(jq -r .state "$TMPD/snap.json")" = OPEN ] || { STOPPED=pr-state; emit; }
    fi
    H=$(jq -r .head "$TMPD/snap.json")
    BASEB=$(jq -r '.base // ""' "$TMPD/snap.json")
    bl_branch_ok "$BASEB" || { reason read-failed "base branch outside its pattern"; emit; }
else
    H=$SHA
    BASEB=$BASE
fi

# ---- 2. runs at H -----------------------------------------------------------
if ! bl_gh "$TMPD/runs.raw" api --method GET "repos/$REPO/actions/runs?head_sha=$H&per_page=100" --paginate; then
    read_failed "$TMPD/runs.raw" "runs"; emit
fi
if ! jq -sc --arg h "$H" '
    if length == 0 then error("empty") else . end
    | (.[0].total_count) as $t | [ .[].workflow_runs[]? ] as $all
    | if ($t | type) != "number" or ($all | length) != $t then error("\($all | length) runs of \($t)")
      elif any($all[]; (.id | type) != "number" or (.status | type) != "string" or ((.run_attempt // 1) | type) != "number"
                       or (.workflow_id | type) != "number" or (.event | type) != "string" or (.created_at | type) != "string") then error("a run outside its pattern")
      else [ $all[] | select(.head_sha == $h) | {id, name: (.name // "" | tostring), status, conclusion, run_attempt: (.run_attempt // 1),
                                                 workflow_id, event, created_at} ] end' \
    "$TMPD/runs.raw" > "$TMPD/runs.json" 2>"$TMPD/runs.jqerr"; then
    rm -f "$TMPD/runs.json"
    reason read-failed "runs: $(sed 's/^jq: error.*): //' "$TMPD/runs.jqerr" | head -1)"; emit
fi

# ---- 3. jobs per run, every attempt, six workers -----------------------------
# The header has the rules: filter=all reduced to each name's latest attempt,
# a 5xx tried again after GH_RETRY_DELAYS, each run's own bound, the phase's
# reserve, and a run left unread rather than the read ended.
JOB_DELAYS=${GH_RETRY_DELAYS:-2 5 10}
RE_DELAYS='^[0-9]+( [0-9]+)*$'
[[ $JOB_DELAYS =~ $RE_DELAYS ]] || JOB_DELAYS="2 5 10"
RUN_SECS=10
case "${BOARD_RUN_SECS-}" in
    [1-9]|10) RUN_SECS=$BOARD_RUN_SECS ;;
esac
# Seconds of the deadline kept for the reads after the jobs phase
# (annotations, statuses, branch, rules, files, ref).
JOBS_RESERVE=8
# jobs_unread <id> <why>: the run's listing is given up; the read goes on.
jobs_unread() {
    local why=${2%%$'\n'*}
    bl_scrub <<<"$why" | cut -c1-200 > "$TMPD/jobs-$1.unread"
    echo "$PROG: the jobs of run $1 were left unread: $2" | bl_scrub >&2
}
# read_jobs <id>: one run's listing into $TMPD/jobs-<id>.raw, or
# $TMPD/jobs-<id>.unread saying why not. Each try runs for the smaller of
# what the run's bound and the phase have left.
read_jobs() {
    local id=$1 start=$SECONDS tries=0 out left phase rc d
    out=$TMPD/jobs-$id.raw
    # shellcheck disable=SC2086 # the waits are words
    set -- $JOB_DELAYS
    while :; do
        left=$((RUN_SECS - (SECONDS - start)))
        phase=$(( $(bl_left) - JOBS_RESERVE ))
        [ "$phase" -lt "$left" ] && left=$phase
        if [ "$left" -le 0 ]; then
            if [ "$tries" -eq 0 ]; then jobs_unread "$id" "no time was left in the jobs phase to list them"
            else jobs_unread "$id" "no time was left to try again after $tries tries: $(head -n 1 "$out.err" 2>/dev/null)"; fi
            return 1
        fi
        tries=$((tries + 1))
        dc_with_deadline "$left" gh api --method GET "repos/$REPO/actions/runs/$id/jobs?filter=all&per_page=100" --paginate \
            </dev/null >"$out" 2>"$out.err"; rc=$?
        [ "$rc" -eq 0 ] && return 0
        if [ "$rc" -eq 124 ]; then
            jobs_unread "$id" "the listing ran past its $left s (try $tries)"; return 1
        fi
        if ! grep -Eq 'HTTP 5[0-9][0-9]' "$out.err" 2>/dev/null; then
            jobs_unread "$id" "the listing failed: $(head -n 1 "$out.err" 2>/dev/null)"; return 1
        fi
        if [ $# -eq 0 ]; then
            jobs_unread "$id" "the listing failed $tries times: $(head -n 1 "$out.err" 2>/dev/null)"; return 1
        fi
        d=$1; shift
        left=$((RUN_SECS - (SECONDS - start)))
        phase=$(( $(bl_left) - JOBS_RESERVE ))
        [ "$phase" -lt "$left" ] && left=$phase
        if [ "$d" -ge "$left" ]; then
            jobs_unread "$id" "no time was left to wait $d s and try again after $tries tries: $(head -n 1 "$out.err" 2>/dev/null)"
            return 1
        fi
        [ "$d" -gt 0 ] && sleep "$d"
    done
}
IDS=$(jq -r '.[] | select(.status == "completed" and ((.conclusion // "") | IN("startup_failure", "skipped") | not)) | .id' "$TMPD/runs.json")
# Six workers, run i to worker i % 6, each reading its share in turn.
w=0
while [ "$w" -lt 6 ]; do
    mine='' i=0
    for id in $IDS; do
        [ $((i % 6)) -eq "$w" ] && mine="$mine $id"
        i=$((i + 1))
    done
    if [ -n "$mine" ]; then
        ( for id in $mine; do read_jobs "$id"; done ) &
    fi
    w=$((w + 1))
done
wait
echo '{}' > "$TMPD/jobs.acc"
for id in $IDS; do
    if [ -f "$TMPD/jobs-$id.unread" ]; then
        jq -nc --argjson id "$id" --arg d "$(cat "$TMPD/jobs-$id.unread")" --slurpfile r "$TMPD/runs.json" \
            '{code: "jobs-unread", run: $id, name: ([$r[0][] | select(.id == $id) | .name][0] // ""), detail: $d}' \
            >> "$TMPD/unread.jsonl" || { reason read-failed "jobs of run $id"; emit; }
        continue
    fi
    [ -f "$TMPD/jobs-$id.raw" ] || { reason read-failed "jobs of run $id: no listing"; emit; }
    if ! jq -sc '
        if length == 0 then error("empty") else . end
        | (.[0].total_count) as $t | [ .[].jobs[]? ] as $all
        | if ($t | type) != "number" or ($all | length) != $t then error("\($all | length) jobs of \($t)")
          elif any($all[]; (.id | type) != "number" or (.status | type) != "string" or ((.run_attempt // 1) | type) != "number") then error("a job outside its pattern")
          else
            # each name keeps its entries from its highest attempt, in order
            (reduce $all[] as $j ({}; ($j.name // "" | tostring) as $n | .[$n] = ([(.[$n] // 0), ($j.run_attempt // 1)] | max))) as $top
            | [ $all[] | select((.run_attempt // 1) == $top[.name // "" | tostring])
                | {id, name: (.name // "" | tostring), status, conclusion, runner_name, steps: [ (.steps // [])[] | {conclusion} ]} ] end' \
        "$TMPD/jobs-$id.raw" > "$TMPD/jobs-$id.json" 2>"$TMPD/jobs.jqerr"; then
        reason read-failed "jobs of run $id: $(sed 's/^jq: error.*): //' "$TMPD/jobs.jqerr" | head -1)"; emit
    fi
    jq -c --arg id "$id" --slurpfile j "$TMPD/jobs-$id.json" '. + {($id): $j[0]}' "$TMPD/jobs.acc" > "$TMPD/jobs.tmp" && mv "$TMPD/jobs.tmp" "$TMPD/jobs.acc"
done
mv "$TMPD/jobs.acc" "$TMPD/jobs.json"
# Supersession, worked out once from the runs and the jobs read (the header
# has the rule): {runs: [whole runs], jobs: [every superseded job, those of
# whole runs included], list: [the superseded entries]}, read by the
# judgement and by the Actions jobs as checks. Its third input is the ids of
# the runs left unread.
read -r -d '' SUPERSEDE <<'JQ'
def ran: .status == "completed" and .conclusion != "skipped" and (not_run | not);
.[0] as $R | .[1] as $J | .[2] as $U
| [ $R[] | select((.status == "completed" and .conclusion == "skipped") | not) ] as $live
| [ $live[] | select(.status == "completed") | . as $r
    | [ $live[] | select(.workflow_id == $r.workflow_id and .event == $r.event
                         and ([.created_at, .id] > [$r.created_at, $r.id])) ] as $later
    | select(($later | length) > 0)
    | ($J[$r.id | tostring] // []) as $mine
    | [ $later[] | select(.status == "completed") ] as $done
    # A cancelled run with a later completed run of its key was replaced:
    # every job of it goes, by the latest such run.
    | if $r.conclusion == "cancelled" and ($done | length) > 0 then
        ($done | max_by([.created_at, .id]) | .id) as $b
        | {run: $r.id, name: $r.name, by: $b, jobs: [ $mine[] | {job: .id, name, by: $b} ], whole: true}
      # An unread run has jobs nobody read: no later job answers for them.
      elif ($U | index($r.id)) != null then empty
      else
        [ $mine[] | . as $j
          | [ $later[] | select(.status != "completed" or any(($J[.id | tostring] // [])[]; .name == $j.name and ran)) ]
          | select(length > 0)
          | {job: $j.id, name: $j.name, by: (max_by([.created_at, .id]) | .id)} ] as $sj
        | {run: $r.id, name: $r.name, by: ($later | max_by([.created_at, .id]) | .id), jobs: $sj,
           whole: (($sj | length) == ($mine | length))}
      end ] as $s
| {runs: [ $s[] | select(.whole) | .run ],
   jobs: [ $s[] | .jobs[].job ],
   list: [ $s[] | if .whole then {run, name, by} else (.run as $r | .jobs[] | {run: $r, job, name, by}) end ]}
JQ
jq -sc '[ .[].run ]' "$TMPD/unread.jsonl" > "$TMPD/unread.ids" || { reason read-failed "the runs left unread"; emit; }
if ! jq -sc "$NOT_RUN_DEF
$SUPERSEDE" "$TMPD/runs.json" "$TMPD/jobs.json" "$TMPD/unread.ids" > "$TMPD/sup.json" 2>"$TMPD/sup.jqerr"; then
    rm -f "$TMPD/sup.json"
    reason read-failed "supersession: $(sed 's/^jq: error.*): //' "$TMPD/sup.jqerr" | head -1)"; emit
fi
# The reason GitHub gives for each job that never ran, from its check run's
# annotations: one read each, at most ten, inside the board's deadline. It
# only words the reason: a job whose annotations weren't read (past the ten,
# or a read that failed) is still not run, and its reason says GitHub's
# wasn't read.
NOTRUN=$(jq -r "$NOT_RUN_DEF"' [.[][] | select(not_run) | .id] | .[0:10] | .[]' "$TMPD/jobs.json")
echo '{}' > "$TMPD/ann.json"
for id in $NOTRUN; do
    bl_gh "$TMPD/ann-$id.raw" api --method GET "repos/$REPO/check-runs/$id/annotations?per_page=50" || continue
    msg=$(jq -r 'if type == "array" then ([.[] | select(type == "object") | .message // empty | tostring | select(. != "")] | first // "") else "" end' \
        "$TMPD/ann-$id.raw" 2>/dev/null | head -n 1 | bl_scrub | cut -c1-200)
    jq -c --arg id "$id" --arg m "$msg" '. + {($id): $m}' "$TMPD/ann.json" > "$TMPD/ann.tmp" && mv "$TMPD/ann.tmp" "$TMPD/ann.json"
done
if [ "$MODE" = pr ] && [ "$SOURCE" = actions ]; then
    # The commit's statuses stand beside the jobs: a status-API check is no
    # job, and a token that can't read check runs can still read these. A
    # refusal adds none, so a required status reads unreadable, never a pass.
    # work-on's pr-checks.sh makes the same fallback for the CI gates, which
    # count every check rather than the required set, so there a refused
    # statuses read fails the whole read instead; keep the two in step.
    echo '[]' > "$TMPD/st.ctx"
    if bl_gh "$TMPD/st.raw" api --method GET "repos/$REPO/commits/$H/status?per_page=100" --paginate; then
        jq -sc '(.[0].total_count) as $t | [ .[].statuses[]? ] as $s
            | if ($t | type) != "number" or ($s | length) != $t then error("statuses short")
              elif any($s[]; (.context | type) != "string") then error("a status without a context")
              else [ $s[] | {kind: "status", name: .context, done: ((.state // "pending") != "pending"),
                             result: ((.state // "pending") | ascii_upcase), required: false, app: null} ] end' \
            "$TMPD/st.raw" > "$TMPD/st.ctx" 2>/dev/null || { reason read-failed "the commit's statuses"; emit; }
    elif [ "$(cat "$TMPD/st.raw.fail")" = refused ]; then
        jq -nc --arg r "$REPO" '{code: "statuses-refused", detail: "the commit statuses in \($r) were refused; a required status reads unreadable"}' >> "$TMPD/notes.jsonl"
    else
        read_failed "$TMPD/st.raw" "statuses"; emit
    fi
    actions_contexts "$TMPD/st.ctx" || { reason read-failed "the Actions jobs as checks"; emit; }
fi

# ---- 4. the required set -----------------------------------------------------
if ! bl_gh "$TMPD/branch.raw" api --method GET "repos/$REPO/branches/$BASEB"; then
    if [ "$(cat "$TMPD/branch.raw.fail")" = deadline ]; then reason deadline "branch"
    else reason required-set-unreadable "branch protection of $BASEB"; fi
    emit
fi
if ! jq -ce '
    if .protected == true then
      if (.protection | type) != "object" then error("protected with no readable protection")
      elif .protection.enabled == false or (.protection.required_status_checks // null) == null then []
      else .protection.required_status_checks as $r
        | [ ($r.contexts // [])[] | {name: ., source: "classic", app: null} ]
          + [ ($r.checks // [])[] | {name: .context, source: "classic", app: (.app_id // null)} ] end
    elif .protected == false then []
    else error("no protected flag") end
    | if any(.[]; (.name | type) != "string") then error("a required context without a name") else . end' \
    "$TMPD/branch.raw" > "$TMPD/req.classic" 2>/dev/null; then
    reason required-set-unreadable "branch protection of $BASEB"; emit
fi
if ! bl_gh "$TMPD/rules.raw" api --method GET "repos/$REPO/rules/branches/$BASEB" --paginate; then
    if [ "$(cat "$TMPD/rules.raw.fail")" = deadline ]; then reason deadline "rules"; emit
    elif grep -q 'Upgrade to GitHub Pro or make this repository public to enable this feature' "$TMPD/rules.raw.err" 2>/dev/null; then
        # No ruleset can apply to this repository: its rules are none. Only
        # the Actions-jobs reading takes that answer (emit checks the source
        # once it is final); with the checks readable it stays the unreadable
        # required set it always was.
        PLAN_NO_RULES=1
        echo '[]' > "$TMPD/rules.raw"
    else reason required-set-unreadable "branch rules of $BASEB"; emit; fi
fi
if ! jq -sce '
    if length == 0 then [] else . end
    | if all(.[]; type == "array") then add // [] else error("not a list") end
    | [ .[] | select(.type == "required_status_checks") | (.parameters.required_status_checks // [])[]
        | {name: .context, source: "ruleset", app: (.integration_id // null)} ]
    | if any(.[]; (.name | type) != "string") then error("a rule without a context") else . end' \
    "$TMPD/rules.raw" > "$TMPD/req.rules" 2>/dev/null; then
    reason required-set-unreadable "branch rules of $BASEB"; emit
fi
# The rules that require checks without naming them: the checks of a
# `workflows` or `code_scanning` rule show only in the rollup, so a board read
# from the Actions jobs can't tell whether they passed.
jq -sc 'if length == 0 then [] else add // [] end
    | [ .[] | select(type == "object") | .type | select(. == "workflows" or . == "code_scanning") ] | unique' \
    "$TMPD/rules.raw" > "$TMPD/unseen.json" 2>/dev/null || { reason required-set-unreadable "branch rules of $BASEB"; emit; }
jq -sc 'add' "$TMPD/req.classic" "$TMPD/req.rules" > "$TMPD/req.json"

if [ "$MODE" = sha ]; then
    # The commit's own rollup: its check runs and its statuses. A refused
    # read of either is no source rather than a failed board: refused check
    # runs are read as the Actions jobs, refused statuses add no context (so a
    # required status reads missing, never a pass).
    if ! bl_gh "$TMPD/cr.raw" api --method GET "repos/$REPO/commits/$SHA/check-runs?per_page=100" --paginate; then
        if [ "$(cat "$TMPD/cr.raw.fail")" = refused ]; then
            checks_refused "the commit's check runs"
            echo '{"total_count": 0, "check_runs": []}' > "$TMPD/cr.raw"
        else
            read_failed "$TMPD/cr.raw" "check runs"; emit
        fi
    fi
    if ! bl_gh "$TMPD/st.raw" api --method GET "repos/$REPO/commits/$SHA/status?per_page=100" --paginate; then
        if [ "$(cat "$TMPD/st.raw.fail")" = refused ]; then
            jq -nc --arg r "$REPO" '{code: "statuses-refused", detail: "the commit statuses in \($r) were refused; a required status reads missing"}' >> "$TMPD/notes.jsonl"
            echo '{"total_count": 0, "statuses": []}' > "$TMPD/st.raw"
        else
            read_failed "$TMPD/st.raw" "statuses"; emit
        fi
    fi
    if ! jq -nc --slurpfile cr "$TMPD/cr.raw" --slurpfile st "$TMPD/st.raw" '
        ($cr[0].total_count) as $ct | [ $cr[].check_runs[]? ] as $c
        | ($st[0].total_count) as $stt | [ $st[].statuses[]? ] as $s
        | if ($ct | type) != "number" or ($c | length) != $ct then error("check runs short")
          elif ($stt | type) != "number" or ($s | length) != $stt then error("statuses short")
          else {head: null, merge_state: null, contexts: (
            [ $c[] | {kind: "check", id: (.id // null), name, done: (.status == "completed"),
                      result: ((if .status == "completed" then (.conclusion // "none") else (.status // "none") end) | ascii_upcase),
                      required: false, app: (.app.id // null)} ]
            + [ $s[] | {kind: "status", name: .context, done: ((.state // "pending") != "pending"),
                        result: ((.state // "pending") | ascii_upcase), required: false, app: null} ])} end
        | if any(.contexts[]; (.name | type) != "string") then error("a context without a name") else . end' \
        > "$TMPD/snap.json" 2>/dev/null; then
        rm -f "$TMPD/snap.json"
        reason read-failed "the commit's check runs or statuses"; emit
    fi
    if [ "$SOURCE" = actions ]; then
        jq -c '[.contexts[] | select(.kind == "status")]' "$TMPD/snap.json" > "$TMPD/st.ctx"
        rm -f "$TMPD/snap.json"
        actions_contexts "$TMPD/st.ctx" || { reason read-failed "the Actions jobs as checks"; emit; }
    fi
    emit
fi

# ---- 5. files, for the workflows-changed note ---------------------------------
if ! bl_gh "$TMPD/files.raw" api --method GET "repos/$REPO/pulls/$PR/files?per_page=100" --paginate; then
    read_failed "$TMPD/files.raw" "files"; emit
fi
if ! jq -sc 'if all(.[]; type == "array") then [ (add // [])[] | .filename, (.previous_filename // empty) | strings ] else error("not a list") end' \
    "$TMPD/files.raw" > "$TMPD/files.json" 2>/dev/null; then
    rm -f "$TMPD/files.json"; reason read-failed "files"; emit
fi

# ---- 6. the remote ref, last -----------------------------------------------
read_ref || emit
emit
