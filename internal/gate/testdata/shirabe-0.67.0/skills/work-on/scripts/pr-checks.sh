#!/usr/bin/env bash
# pr-checks.sh -- `gh pr checks`, read from the Actions runs and the commit's
# statuses when the token can't read checks.
# Part of the work-on skill
#
# Under a fine-grained personal access token, GitHub refuses every check
# read on some repositories (seen on private ones): `gh pr checks`, the REST
# check-runs API and GraphQL `statusCheckRollup` answer 403, "Resource not
# accessible by personal access token". Actions runs and jobs, the commit's
# combined status, pull request views and branch rules still answer. This
# script stands in for `gh pr checks` in every gate that reads a pull
# request's checks (work-on.md's ci_passing, execute.md's owned_ci_passing,
# ci-cancel-after-merge.sh, ci-none-declared.sh, merge-verdict.sh and
# coord-common.sh's draft-node read), so
# those gates read CI on whatever the session's token can reach. It never
# changes or drops the token.
#
# Usage: pr-checks.sh [<number> | <url> | <branch>] [--repo <owner/repo>]
#                     [--json <fields>] [--jq <filter>]
#                     [--relevant <file> | --outside <file>]
#
# --relevant and --outside are this script's own: gh never sees them. Without
# either, everything below holds exactly as written. With one, see "The
# relevant filter" at the end of this header.
#
# Local sign-offs are never listed. A commit status whose context starts
# `local-ci/` is a local run's sign-off (docs/guides/local-ci.md, "How a
# sign-off is published"); every form of the list below leaves it out, gh's
# own included, so none reaches a gate or the agent reading it.
#
# 1. It runs `gh pr checks` with its arguments as given, but for two changes
#    under --json: `name` is added to the fields when it isn't there, and
#    --jq is kept back. Unless gh's stderr says the read was refused
#    (`Resource not accessible`), gh's stderr and exit status are passed
#    through unchanged, and so is its stdout less the sign-off rows: a line
#    whose first tab-separated field starts `local-ci/` without --json, and
#    with it an entry of that name, after which a `name` gh was asked for only
#    here is dropped and the --jq is applied here. Where the token can read
#    checks, nothing else differs from calling gh directly, whatever the
#    arguments.
# 2. On a refusal it reads, with `gh api` on the pull request's own host:
#      gh pr view [<selector>] [--repo R] --json url,headRefOid,headRefName,baseRefName
#      repos/R/actions/runs?head_sha=H           every run at the head
#      repos/R/actions/runs/<id>/jobs?filter=all each run's jobs, every attempt,
#                                                reduced to each job name's
#                                                latest attempt; a 5xx is
#                                                tried again after 2, 5 and
#                                                10 s (GH_RETRY_DELAYS
#                                                overrides the waits), a 4xx
#                                                or any other failure isn't
#      repos/R/commits/H/status                  the combined status
#      repos/R/branches/<base>                   classic required checks
#      repos/R/rules/branches/<base>             required checks from rulesets,
#                                                the organisation's included
#    and prints the list `gh pr checks --json` would: one entry per job (its
#    check run carries the job's name) and one per commit status. It adds one
#    entry per workflow run as well, for the run's own status and
#    conclusion: a run still going may not have listed every job it will run
#    (a later `needs` stage, a dynamic matrix), and a run can end cancelled or
#    failed with every listed job green, so the run reads pending or red
#    whatever its jobs say. A queued run with no job yet reads pending.
#
#    The entries carry gh's fields: name, workflow, link, state, bucket,
#    description, event, startedAt, completedAt. bucket folds the state as gh
#    does: pass (SUCCESS), skipping (SKIPPED, NEUTRAL), fail (FAILURE, ERROR,
#    TIMED_OUT, ACTION_REQUIRED, STARTUP_FAILURE), cancel (CANCELLED) and
#    pending (anything else), and `unreadable` below. A later run of the same
#    workflow (by its id) on the same event supersedes an earlier finished
#    one by coordinate's board-verdict.sh rule: while the later run is still
#    going, or by a job of the same name that ran (not skipped or neutral);
#    an earlier run still going is never superseded, and a run's own entry
#    drops only when every one of its jobs is. A run that listed no jobs
#    drops only behind a later run that finished success. A skipped later
#    run supersedes nothing. A run for another head is never read, a re-run's earlier
#    attempts are listed but only each job name's latest one counts (two
#    jobs of one name in that attempt both count), and a run of another workflow or on another
#    event never hides one. A run without a workflow id, event or creation
#    time can't be keyed, so it fails the read, as it does on the board.
#
#    What the token can't read stays visible. A required check (branch
#    protection or a ruleset) that no job and no status answers is listed
#    pending (state EXPECTED, as gh lists a required check not reported yet)
#    while any run is still going, and once every run has finished with state
#    UNREADABLE and bucket `unreadable`: it may exist only as a check run from
#    another app, which this read can't see, so it is never green. A required
#    check pinned to an app other than GitHub Actions can only be such a check
#    run, and so can a ruleset's `workflows` or `code_scanning` rule; each is
#    listed unreadable at once. Every gate counts any bucket but pass and
#    skipping as not green. A check run that isn't required and comes from
#    another app is not seen at all.
#
#    A refused statuses read fails the whole read, where coordinate's board
#    reads on without them: these gates count every check, required or not,
#    so a failed status nobody requires would otherwise read green here while
#    gh reads it red.
#
#    With nothing to list, it answers as gh does for a head with no checks:
#    `no checks reported on the '<branch>' branch` on stderr and exit 1. A
#    read that fails, or a refusal of one of these reads, is exit 1 with the
#    reason on stderr: never an empty or a green list.
#
# With --json, the entries carry the fields named (one of those above); with
# --jq, the filter is applied as gh applies it (raw strings). Without --json
# the list is printed one check per line: name, bucket, workflow, link,
# tab-separated. A note on stderr names the fallback whenever it is taken.
#
# Exit codes: gh's own on the passthrough; on the fallback 0 a list printed,
# 1 no checks or a failed read, 2 usage.
#
# The relevant filter. `--relevant <file>` keeps only the checks a run waits
# on; `--outside <file>` keeps only the others. The file is what
# `run-verification.sh --relevant` prints (koto key relevant_checks.txt): one
# line per check, `<workflow file>\t<job>\t<workflow display name>`, and a
# check can have several lines, one per display name its workflow file has at
# the commits read. A check is relevant when its name is a line's job and its
# workflow (the display name gh reports, `name:` in the workflow file) is
# that line's display name: the workflow and the job together, never a bare
# check name, so a same-named job in another workflow is not relevant, and a
# sliced or matrix job is relevant only under its exact name
# (`skill-gate (ubuntu-latest)`, not `skill-gate-suites (ubuntu-latest, 2)`).
# A line whose job is `*` stands for every check of its workflow (a workflow
# the change edits): any check whose workflow is that line's display name.
# Under --relevant, a check of the file that is not reported at all is listed
# as pending (state EXPECTED, workflow its first display name), so a check
# that hasn't started yet never reads as absent; for a `*` line with no check
# of its workflow reported, that entry is named `*`. An empty file keeps nothing,
# which no gate reads as green. Blank lines are ignored; a line without three
# non-empty tab-separated fields is a usage error.
#
# With either flag the list is read in full before it is filtered: gh pr
# checks is run with the selector, --repo, and --json carrying name and
# workflow besides the fields asked for (name,bucket,workflow,link without
# --json), never with --jq or any other flag, and its pending exit (8) with
# a JSON list on stdout is a list like any other. Then the filter, the
# fields asked for and --jq are applied here; without --json the lines are
# the fallback's tab-separated ones. A refused read takes the fallback, whose
# list is filtered the same way. Any other gh failure passes through as gh's
# own. A flag the fallback can't serve is a usage error with either flag,
# whether or not the token can read checks.
#
# Bash 3.2: no associative arrays, no mapfile.
set -uo pipefail

PROG=pr-checks
# The GitHub Actions app's id on github.com: every check run a workflow job
# reports comes from it.
ACTIONS_APP=15368
FIELDS_OK=" name workflow link state bucket description event startedAt completedAt "

usage() { echo "$PROG: $*" >&2; echo "usage: pr-checks.sh [<number> | <url> | <branch>] [--repo <owner/repo>] [--json <fields>] [--jq <filter>] [--relevant <file> | --outside <file>]" >&2; exit 2; }

# --relevant and --outside come out first, so gh never sees them. A value
# another flag takes is passed over, whatever it says.
REL_MODE="" REL_FILE=""
KEEP=()
while [ $# -gt 0 ]; do
    case "$1" in
        --relevant|--outside)
            [ $# -ge 2 ] || usage "$1 needs a file"
            [ -z "$REL_MODE" ] || usage "only one of --relevant and --outside, once"
            REL_MODE=${1#--}; REL_FILE=$2; shift 2 ;;
        --repo|-R|--json|--jq|-q)
            KEEP+=("$1"); shift
            [ $# -eq 0 ] || { KEEP+=("$1"); shift; } ;;
        *) KEEP+=("$1"); shift ;;
    esac
done
set -- ${KEEP[@]+"${KEEP[@]}"}

# The arguments are read for the fallback only. Whatever they are, gh gets
# them first, as given: a flag the fallback can't serve (--watch, --required,
# --web) still works wherever the token can read checks, and is refused only
# when the fallback would have to answer it.
SELECTOR="" REPO_ARG="" FIELDS="" JQF="" HAVE_JSON=0 HAVE_JQ=0 BADARG=""
ARGS=("$@")
while [ $# -gt 0 ]; do
    case "$1" in
        --repo|-R) [ $# -ge 2 ] || { BADARG="$1 needs a value"; break; }; REPO_ARG=$2; shift 2 ;;
        --json) [ $# -ge 2 ] || { BADARG="--json needs a value"; break; }; FIELDS=$2; HAVE_JSON=1; shift 2 ;;
        --jq|-q) [ $# -ge 2 ] || { BADARG="$1 needs a value"; break; }; JQF=$2; HAVE_JQ=1; shift 2 ;;
        -*) BADARG="the flag [$1] can't be served from the Actions runs"; break ;;
        *) [ -z "$SELECTOR" ] || { BADARG="a second selector [$1]"; break; }; SELECTOR=$1; shift ;;
    esac
done
[ -n "$BADARG" ] || [ "$HAVE_JQ" = 0 ] || [ "$HAVE_JSON" = 1 ] || BADARG="--jq needs --json"

TMP=$(mktemp -d "${TMPDIR:-/tmp}/pr-checks.XXXXXX") || exit 1
trap 'rm -rf "$TMP"' EXIT

no() { echo "$PROG: $*" >&2; exit 1; }

# The relevant filter's file, read before any check read: a bad file is a
# usage error whatever GitHub would answer.
if [ -n "$REL_MODE" ]; then
    [ -z "$BADARG" ] || usage "with --$REL_MODE, $BADARG"
    [ -f "$REL_FILE" ] && [ -r "$REL_FILE" ] || usage "--$REL_MODE file [$REL_FILE] is not a readable file"
    jq -Rn '[inputs | select(test("\\S")) | split("\t")
             | if length == 3 and all(.[]; length > 0) then {workflow: .[0], job: .[1], display: .[2]}
               else error("the line [\(join("\t"))] is not <workflow file> TAB <job> TAB <display name>") end]' \
        "$REL_FILE" >"$TMP/rel.json" 2>"$TMP/rel.err" \
        || usage "--$REL_MODE file [$REL_FILE]: $(head -n 1 "$TMP/rel.err")"
    if [ "$HAVE_JSON" = 1 ]; then
        for f in $(printf '%s' "$FIELDS" | tr ',' ' '); do
            case "$FIELDS_OK" in *" $f "*) ;; *) usage "field [$f] can't be read with --$REL_MODE" ;; esac
        done
        READ_FIELDS=$(jq -rn --arg f "name,workflow,$FIELDS" '$f | split(",") | map(select(. != "")) | unique | join(",")') \
            || no "internal: the fields could not be read"
    else
        READ_FIELDS="name,bucket,workflow,link"
    fi
fi

# ---- 1. the check read itself ---------------------------------------------
# Only GitHub's refusal of the check read falls back: "Resource not
# accessible" is in both the GraphQL and the REST wording. Any other failure,
# a 403 for a rate limit included, passes through as gh's own.
FALLBACK=1
if [ -z "$REL_MODE" ]; then
    # With --json, gh is asked for the names too and the --jq is kept back, so
    # the local sign-off rows can be left out before the filter sees the list.
    GH_ARGS=() NAME_ADDED=0 next=""
    for a in ${ARGS[@]+"${ARGS[@]}"}; do
        case "$next" in
            jq) next=""; continue ;;
            json)
                next=""
                case ",$a," in *,name,*) ;; *) a="$a,name"; NAME_ADDED=1 ;; esac
                GH_ARGS+=("$a"); continue ;;
            value) next=""; GH_ARGS+=("$a"); continue ;;
        esac
        case "$a" in
            --jq|-q) next=jq; continue ;;
            --json) next=json ;;
            --repo|-R) next=value ;;
        esac
        GH_ARGS+=("$a")
    done
    gh pr checks ${GH_ARGS[@]+"${GH_ARGS[@]}"} </dev/null >"$TMP/out" 2>"$TMP/err"
    RC=$?
    if [ "$RC" -eq 0 ] || ! grep -q 'Resource not accessible' "$TMP/err"; then
        if [ "$HAVE_JSON" = 0 ]; then
            # gh's lines, tab-separated, the check's name first.
            awk -F'\t' 'index($1, "local-ci/") != 1' "$TMP/out"
        elif jq -e 'type == "array"' "$TMP/out" >/dev/null 2>"$TMP/out.jqerr"; then
            jq -c --argjson drop "$NAME_ADDED" '[ .[] | select((.name // "") | startswith("local-ci/") | not)
                                                 | if $drop == 1 then del(.name) else . end ]' \
                "$TMP/out" >"$TMP/kept.json" || no "internal: the local sign-off rows could not be left out"
            if [ "$HAVE_JQ" = 1 ]; then
                jq -r "$JQF" "$TMP/kept.json" || exit 1
            else
                cat "$TMP/kept.json"
            fi
        else
            cat "$TMP/out"
        fi
        cat "$TMP/err" >&2
        exit "$RC"
    fi
    [ -z "$BADARG" ] || usage "the check read was refused, and $BADARG"
else
    # The full list, filtered below: gh's own --jq would run before the
    # filter, so it is never passed.
    gh pr checks ${SELECTOR:+"$SELECTOR"} ${REPO_ARG:+--repo "$REPO_ARG"} --json "$READ_FIELDS" \
        </dev/null >"$TMP/out" 2>"$TMP/err"
    RC=$?
    if { [ "$RC" -eq 0 ] || [ "$RC" -eq 8 ]; } && jq -e 'type == "array"' "$TMP/out" >/dev/null 2>"$TMP/out.jqerr"; then
        mv "$TMP/out" "$TMP/list.json"
        FALLBACK=0
    elif [ "$RC" -eq 0 ] || ! grep -q 'Resource not accessible' "$TMP/err"; then
        [ "$RC" -ne 0 ] || no "gh pr checks printed no JSON list: $(head -n 1 "$TMP/out.jqerr")"
        cat "$TMP/err" >&2
        exit "$RC"
    fi
fi

# ---- 2. the fallback --------------------------------------------------------
read_fallback() {
echo "$PROG: the check read was refused ($(head -n 1 "$TMP/err" | cut -c1-160)); reading the Actions runs and the commit's statuses instead" >&2

if [ "$HAVE_JSON" = 1 ]; then
    for f in $(printf '%s' "$FIELDS" | tr ',' ' '); do
        case "$FIELDS_OK" in *" $f "*) ;; *) no "field [$f] can't be read from the Actions runs" ;; esac
    done
fi

HERE=$(CDPATH='' cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 1
# shellcheck source=pr-url.sh
. "$HERE/pr-url.sh" || no "pr-url.sh not found at $HERE/pr-url.sh"

# read_api <out> <path> [--paginate]: one GET on the pull request's host; a
# failure, a refusal included, ends the read.
read_api() {
    local out=$1 path=$2
    shift 2
    gh api --method GET "$path" --hostname "$HOST" "$@" </dev/null >"$out" 2>"$out.err" \
        || no "could not read $path: $(head -n 1 "$out.err")"
}

gh pr view ${SELECTOR:+"$SELECTOR"} ${REPO_ARG:+--repo "$REPO_ARG"} --json url,headRefOid,headRefName,baseRefName \
    </dev/null >"$TMP/pr" 2>"$TMP/pr.err" || no "could not read the pull request: $(head -n 1 "$TMP/pr.err")"
IFS=$'\t' read -r URL HEAD BRANCH BASE <<<"$(jq -r '[.url, .headRefOid, .headRefName, .baseRefName] | map(. // "" | tostring) | @tsv' "$TMP/pr")"
pr_url_parse "$URL" || no "could not read the pull request's URL: gh answered [$URL]"
HOST=$PR_HOST
REPO="$PR_OWNER/$PR_REPO"
[[ $HEAD =~ ^[0-9a-f]{40}$ ]] || no "the pull request's head [$HEAD] is not a sha"
[[ $BASE =~ ^[A-Za-z0-9._/-]+$ ]] && case "$BASE" in *..*) false ;; *) true ;; esac \
    || no "the pull request's base [$BASE] is not a branch name"

# Runs at the head. Paginated pages are slurped; the count must reach
# total_count, and a run for another head is dropped.
read_api "$TMP/runs.raw" "repos/$REPO/actions/runs?head_sha=$HEAD&per_page=100" --paginate
jq -sc --arg h "$HEAD" '
    (.[0].total_count) as $t | [ .[].workflow_runs[]? ] as $all
    | if ($t | type) != "number" or ($all | length) != $t then error("\($all | length) runs of \($t)")
      elif any($all[]; (.id | type) != "number" or (.status | type) != "string" or (.workflow_id | type) != "number"
                       or (.event | type) != "string" or (.created_at | type) != "string") then error("a run outside its pattern")
      else [ $all[] | select(.head_sha == $h) ] end' "$TMP/runs.raw" >"$TMP/runs.json" 2>"$TMP/runs.jqerr" \
    || no "the runs at $HEAD could not be read: $(head -n 1 "$TMP/runs.jqerr")"

# read_api_retry <out> <path> [--paginate]: read_api, but a 5xx is tried
# again after each of GH_RETRY_DELAYS (2 5 10 by default); GitHub's jobs
# listings fail that way now and then. A 4xx or any other failure, or a 5xx
# after the last wait, ends the read as read_api does.
read_api_retry() {
    local out=$1 path=$2 d delays=${GH_RETRY_DELAYS:-2 5 10} re='^[0-9]+( [0-9]+)*$'
    shift 2
    [[ $delays =~ $re ]] || delays="2 5 10"
    for d in $delays last; do
        gh api --method GET "$path" --hostname "$HOST" "$@" </dev/null >"$out" 2>"$out.err" && return 0
        if [ "$d" = last ] || ! grep -Eq 'HTTP 5[0-9][0-9]' "$out.err"; then
            no "could not read $path: $(head -n 1 "$out.err")"
        fi
        sleep "$d"
    done
}

# Each run's jobs: every attempt (filter=all; GitHub's latest-attempt filter
# answers HTTP 502 often), counted against total_count over every entry, then
# each job name keeps only its entries from its highest run_attempt.
echo '[]' >"$TMP/jobs.json"
for id in $(jq -r '.[].id' "$TMP/runs.json"); do
    read_api_retry "$TMP/jobs-$id.raw" "repos/$REPO/actions/runs/$id/jobs?filter=all&per_page=100" --paginate
    jq -sc --argjson id "$id" --slurpfile runs "$TMP/runs.json" --slurpfile acc "$TMP/jobs.json" '
        (.[0].total_count) as $t | [ .[].jobs[]? ] as $all
        | ($runs[0][] | select(.id == $id)) as $r
        | if ($t | type) != "number" or ($all | length) != $t then error("\($all | length) jobs of \($t)")
          elif any($all[]; (.id | type) != "number" or (.status | type) != "string" or (.name | type) != "string"
                           or ((.run_attempt // 1) | type) != "number") then error("a job outside its pattern")
          else (reduce $all[] as $j ({}; .[$j.name] = ([(.[$j.name] // 0), ($j.run_attempt // 1)] | max))) as $top
            | $acc[0] + [ $all[] | select((.run_attempt // 1) == $top[.name]) | . + {run: $r} ] end' "$TMP/jobs-$id.raw" >"$TMP/jobs.next" 2>"$TMP/jobs.jqerr" \
        || no "the jobs of run $id could not be read: $(head -n 1 "$TMP/jobs.jqerr")"
    mv "$TMP/jobs.next" "$TMP/jobs.json"
done

# The commit's combined status: the latest status per context.
read_api "$TMP/status.raw" "repos/$REPO/commits/$HEAD/status?per_page=100" --paginate
jq -sc '(.[0].total_count) as $t | [ .[].statuses[]? ] as $all
    | if ($t | type) != "number" or ($all | length) != $t then error("\($all | length) statuses of \($t)")
      elif any($all[]; (.context | type) != "string") then error("a status without a context")
      else $all end' "$TMP/status.raw" >"$TMP/status.json" 2>"$TMP/status.jqerr" \
    || no "the statuses of $HEAD could not be read: $(head -n 1 "$TMP/status.jqerr")"

# The required set: classic protection and the branch rules, both required
# to read. A source that can't be read is a failed read, never "requires
# nothing".
read_api "$TMP/branch.raw" "repos/$REPO/branches/$BASE"
jq -c '
    if .protected == true then
      if (.protection | type) != "object" then error("protected with no readable protection")
      elif .protection.enabled == false or (.protection.required_status_checks // null) == null then []
      else .protection.required_status_checks as $r
        | [ ($r.contexts // [])[] | {name: ., app: null} ]
          + [ ($r.checks // [])[] | {name: .context, app: (.app_id // null)} ] end
    elif .protected == false then []
    else error("no protected flag") end' "$TMP/branch.raw" >"$TMP/req.classic" 2>"$TMP/req.jqerr" \
    || no "the protection of $BASE could not be read: $(head -n 1 "$TMP/req.jqerr")"
# A private repository on a plan without rulesets answers the rules read with
# a 403 that says so ("Upgrade to GitHub Pro or make this repository public to
# enable this feature"): no ruleset can apply to it, so its rules are none.
# Any other failure still ends the read. A `workflows` or `code_scanning` rule
# requires checks it doesn't name; each becomes one required entry pinned to
# app -1, an id no check carries, so it always lists unreadable.
# coordinate's board-verdict.sh makes the same fallback; keep the two in step.
if ! gh api --method GET "repos/$REPO/rules/branches/$BASE" --hostname "$HOST" --paginate </dev/null >"$TMP/rules.raw" 2>"$TMP/rules.raw.err"; then
    grep -q 'Upgrade to GitHub Pro or make this repository public to enable this feature' "$TMP/rules.raw.err" \
        || no "could not read repos/$REPO/rules/branches/$BASE: $(head -n 1 "$TMP/rules.raw.err")"
    echo '[]' >"$TMP/rules.raw"
fi
jq -sc '
    if length == 0 then [] elif all(.[]; type == "array") then add else error("not a list") end
    | [ .[] | select(.type == "required_status_checks") | (.parameters.required_status_checks // [])[]
        | {name: .context, app: (.integration_id // null)} ]
      + [ .[] | select(.type == "workflows" or .type == "code_scanning") | {name: "the ruleset rule \(.type)", app: -1} ]' \
    "$TMP/rules.raw" >"$TMP/req.rules" 2>"$TMP/req.jqerr" \
    || no "the branch rules of $BASE could not be read: $(head -n 1 "$TMP/req.jqerr")"
jq -sc 'add | if any(.[]; (.name | type) != "string") then error("a required check without a name") else unique end' \
    "$TMP/req.classic" "$TMP/req.rules" >"$TMP/req.json" 2>"$TMP/req.jqerr" \
    || no "the required checks of $BASE could not be read: $(head -n 1 "$TMP/req.jqerr")"

# The list, as gh builds it from the rollup.
jq -nc --argjson app "$ACTIONS_APP" --slurpfile runs "$TMP/runs.json" --slurpfile jobs "$TMP/jobs.json" \
    --slurpfile st "$TMP/status.json" --slurpfile req "$TMP/req.json" '
    def bucket: if . == "SUCCESS" then "pass"
        elif . == "SKIPPED" or . == "NEUTRAL" then "skipping"
        elif . == "FAILURE" or . == "ERROR" or . == "TIMED_OUT" or . == "ACTION_REQUIRED" or . == "STARTUP_FAILURE" then "fail"
        elif . == "CANCELLED" then "cancel"
        elif . == "UNREADABLE" then "unreadable"
        else "pending" end;
    def state_of: (if .status == "completed" then (.conclusion // "") else .status end) | ascii_upcase;
    # Supersession, as board-verdict.sh in coordinate reads it. Runs are keyed
    # by workflow id and event, and ordered by creation, then id. A job of a
    # finished run is superseded when a later run of its key that was not
    # skipped is still going (its own entry reads pending), or has a job of the
    # same name that ran: finished, not skipped or neutral (both of which this
    # list counts green), and not a job GitHub never started (red with no
    # step). A run still going is never superseded: it may yet run a job the
    # later one does not. The entry for a run itself drops only when every one
    # of its jobs is superseded. (No apostrophes in this program: it is a
    # single-quoted shell string.)
    def ran: .status == "completed" and ((.conclusion // "") | IN("skipped", "neutral") | not)
        and ((((.conclusion // "") | IN("failure", "cancelled", "timed_out")) and ((.steps // []) | length) == 0) | not);
    $runs[0] as $R | $jobs[0] as $J
    | [ $R[] | . as $r | select(.status == "completed")
        | [ $R[] | select(.workflow_id == $r.workflow_id and .event == $r.event
                          and ([.created_at, .id] > [$r.created_at, $r.id])
                          and ((.status == "completed" and .conclusion == "skipped") | not)) ] as $later
        | select(($later | length) > 0)
        | [ $J[] | select(.run.id == $r.id) ] as $mine
        | [ $mine[] | . as $j
            | select(any($later[]; .status != "completed"
                         or (.id as $lid | any($J[]; .run.id == $lid and .name == $j.name and ran))))
            | .id ] as $gone
        # A run with no jobs (a startup failure, say) has nothing a later job
        # could answer for, so only a later run that finished success
        # supersedes it: a neutral or cancelled one would hide its red.
        | {run: $r.id, jobs: $gone,
           whole: (if ($mine | length) == 0
                   then any($later[]; .status == "completed" and .conclusion == "success")
                   else ($gone | length) == ($mine | length) end)} ] as $sup
    | [ $sup[].jobs[] ] as $sjobs | [ $sup[] | select(.whole) | .run ] as $sruns
    | ([ $J[] | select(.id as $i | $sjobs | index($i) | not)
         | {name, workflow: (.run.name // ""), link: (.html_url // ""), state: state_of,
            description: "", event: (.run.event // ""), startedAt: (.started_at // ""),
            completedAt: (.completed_at // ""), kind: "job"} ]
       + [ $R[] | select(.id as $i | $sruns | index($i) | not)
         | {name: (.name // ""), workflow: (.name // ""), link: (.html_url // ""), state: state_of,
            description: "the workflow run", event: (.event // ""), startedAt: (.run_started_at // .created_at // ""),
            completedAt: "", kind: "run"} ])
    as $actions
    | [ $st[0][] | select(.context | startswith("local-ci/") | not) | {name: .context, workflow: "", link: (.target_url // ""), state: ((.state // "pending") | ascii_upcase),
          description: (.description // ""), event: "", startedAt: (.created_at // ""), completedAt: "", kind: "status"} ] as $statuses
    | ($actions + $statuses) as $seen
    | any($actions[]; .state | IN("QUEUED", "IN_PROGRESS", "WAITING", "REQUESTED", "PENDING")) as $running
    # A required check is answered by a job of its name, or, when no app is
    # pinned, by a status of its name. A run with no job yet answers nothing.
    # While a run is still going, a check it may yet report is EXPECTED, as
    # gh lists a required check not reported yet (pending); once every run
    # has finished it is UNREADABLE. A check pinned to another app can never
    # be answered here, so it is UNREADABLE at once.
    | [ $req[0][] | . as $q
        | ($q.app == null or $q.app == $app) as $visible
        | [ $seen[] | select(.name == $q.name and (.kind == "job" or (.kind == "status" and $q.app == null))) ] as $answers
        | select(($visible | not) or ($answers | length) == 0)
        | if $visible and $running then
            {name: $q.name, workflow: "", link: "", state: "EXPECTED",
             description: "required, and not reported yet by the runs still going",
             event: "", startedAt: "", completedAt: "", kind: "required"}
          else
            {name: $q.name, workflow: "", link: "", state: "UNREADABLE",
             description: "required, and no Actions job or commit status reports it; the token cannot read check runs",
             event: "", startedAt: "", completedAt: "", kind: "required"}
          end ] as $unseen
    | [ ($seen + $unseen)[] | . + {bucket: (.state | bucket)} | del(.kind) ]' >"$TMP/list.json" \
    || no "internal: the list could not be built"

if [ "$(jq length "$TMP/list.json")" = 0 ]; then
    echo "no checks reported on the '$BRANCH' branch" >&2
    exit 1
fi
}
[ "$FALLBACK" = 0 ] || read_fallback

# Local sign-offs (local-ci/* statuses) are left out of every list.
jq -c '[ .[] | select((.name // "") | startswith("local-ci/") | not) ]' "$TMP/list.json" >"$TMP/kept.json" \
    || no "internal: the local sign-off rows could not be left out"
mv "$TMP/kept.json" "$TMP/list.json"

# ---- 3. the relevant filter -------------------------------------------------
# Workflow and job together, never a bare name (see the header).
if [ -n "$REL_MODE" ]; then
    jq -c --arg mode "$REL_MODE" --slurpfile rel "$TMP/rel.json" '
        $rel[0] as $R
        | def hit($c): any($R[]; (.job == "*" or .job == $c.name) and .display == ($c.workflow // ""));
          ([ .[] | select(hit(.)) ]) as $kept
        | if $mode == "outside" then [ .[] | select(hit(.) | not) ]
          else $kept
            + [ $R | map({workflow, job}) | unique | .[] | . as $g
                | [ $R[] | select(.workflow == $g.workflow and .job == $g.job) | .display ] as $names
                | select(any($kept[]; ($g.job == "*" or .name == $g.job) and ((.workflow // "") as $w | $names | index([$w]) != null)) | not)
                | {name: $g.job, workflow: $names[0], link: "", state: "EXPECTED", bucket: "pending",
                   description: (if $g.job == "*" then "every check of \($g.workflow), which this change edits, and none reported yet"
                                 else "relevant to this change (\($g.workflow)), and not reported yet" end),
                   event: "", startedAt: "", completedAt: ""} ]
          end' "$TMP/list.json" >"$TMP/filtered.json" \
        || no "internal: the relevant filter could not be applied"
    mv "$TMP/filtered.json" "$TMP/list.json"
fi

if [ "$HAVE_JSON" = 0 ]; then
    jq -r '.[] | [.name, .bucket, .workflow, .link] | @tsv' "$TMP/list.json"
    exit 0
fi
jq -c --arg f "$FIELDS" '[ .[] | with_entries(select(.key as $k | $f | split(",") | index($k))) ]' "$TMP/list.json" >"$TMP/sel.json" \
    || no "internal: the fields could not be selected"
if [ "$HAVE_JQ" = 1 ]; then
    jq -r "$JQF" "$TMP/sel.json" || exit 1
else
    cat "$TMP/sel.json"
fi
exit 0
