#!/usr/bin/env bash
# required-checks-run.sh -- give the release commit the required checks it
# lacks, then read them with the gate.
#
# The release reuses every required check already green on the exact commit
# it releases, and runs only what is missing. It reads the commit with
# skills/release/scripts/required-checks.sh first. When every check passes
# there it starts nothing and waits on nothing. Otherwise each refused check
# is supplied according to its result, and only when every refused check can
# be supplied; when one can't, nothing is started and the release is refused
# at once:
#
#   pending (queued, in progress)   waited for; it is already running on the
#                                   commit
#   failed (failure, cancelled,     the failed jobs of the workflow run that
#   timed_out)                      recorded it are re-run, once
#   missing, or failed (skipped)    its workflow is dispatched on <ref>, once
#                                   per workflow; the list line names the
#                                   workflow, "<file>.yml: <check name>"
#   anything else: a commit status, can't be supplied: the release is
#   neutral, action_required,       refused
#   stale, or a missing check whose
#   line names no workflow
#
# A dispatch runs <ref>'s tip, not a sha, so it is started only while <ref>
# is at the release commit, and the run it started must record on that
# commit: when <ref> has moved, before the dispatch or during it, the release
# is refused, naming both commits. Results always count only on the exact
# commit, since the gate reads that commit and no other.
#
# It then polls the commit, through scripts/signoff-read.sh, until every
# required check is green. A required check whose result changes from the
# one read before anything started, to anything but success, refuses at
# once; one supply is all a release gets. A check whose dispatched run has
# finished without giving it a new result refuses too, since none will come.
# The wait is capped at REQUIRED_CHECKS_MAX_WAIT_SECONDS. The last word is the
# gate's own read of the commit.
#
# Usage: required-checks-run.sh <owner/repo> <full sha> <ref>
#   The list arrives on stdin, one entry per line, as a YAML block scalar
#   gives it: "<check name>" or "<workflow file>: <check name>", surrounding
#   spaces trimmed and blank lines skipped. The workflow file is a name in
#   .github/workflows, such as test.yml, and at least one space follows its
#   colon; "test.yml:Name" is a usage error (exit 2), never a check name.
#
# Environment:
#   REQUIRED_CHECKS_GATE              the gate; default required-checks.sh
#                                     beside this script
#   SIGNOFF_READ                      the reader, passed to the gate; default
#                                     as the gate finds it
#   REQUIRED_CHECKS_POLL_SECONDS      seconds between two reads; default 30
#   REQUIRED_CHECKS_MAX_WAIT_SECONDS  the longest the wait lasts; default
#                                     10800 (three hours)
#   REQUIRED_CHECKS_FIND_SECONDS      how long to look for a dispatched run;
#                                     default 120
#   REQUIRED_CHECKS_READ_ONLY         1 for a dry run: it reads, names what
#                                     it would wait for, re-run or dispatch,
#                                     and refuses without starting anything;
#                                     default 0
#
# The pending states (queued, in_progress, waiting, requested, pending) are
# listed here twice and in required-checks.sh; a new one goes in all three.
#
# The token (GH_TOKEN) needs actions: write to re-run or dispatch, and
# checks: read and statuses: read to read. A refused call names the
# permission and refuses the release.
#
# Exit codes:
#   0  every required check is green on the commit
#   1  a required check is refused and could not be supplied, failed after
#      it was supplied, got no new result from the run dispatched for it,
#      or did not finish in time; or <ref> moved
#   2  usage
#   3  a read failed; never read it as green
#
# Bash 3.2: no associative arrays, no mapfile.

set -uo pipefail

usage() {
    echo "usage: required-checks-run.sh <owner/repo> <full sha> <ref>  (the list on stdin)" >&2
    exit 2
}
say() { echo "required-checks-run: $*"; }
refuse() { say "$*"; exit 1; }

[ "$#" -eq 3 ] || usage
REPO=$1
SHA=$2
REF=$3
case "$REPO" in
    */*/*|/*|*/) usage ;;
    *[!A-Za-z0-9_./-]*) usage ;;
    */*) ;;
    *) usage ;;
esac
case "$SHA" in *[!0-9a-f]*|"") usage ;; esac
[ "${#SHA}" -eq 40 ] || usage
case "$REF" in ""|-*) usage ;; esac

HERE=$(CDPATH='' cd "$(dirname "$0")" && pwd)
GATE=${REQUIRED_CHECKS_GATE:-$HERE/required-checks.sh}
POLL=${REQUIRED_CHECKS_POLL_SECONDS:-30}
MAX_WAIT=${REQUIRED_CHECKS_MAX_WAIT_SECONDS:-10800}
FIND=${REQUIRED_CHECKS_FIND_SECONDS:-120}
READ_ONLY=${REQUIRED_CHECKS_READ_ONLY:-0}
case "$READ_ONLY" in 0|1) ;; *) usage ;; esac
for v in "$POLL" "$MAX_WAIT" "$FIND"; do
    case "$v" in ''|*[!0-9]*) usage ;; esac
done
[ -f "$GATE" ] || { echo "required-checks-run: the gate $GATE does not exist" >&2; exit 2; }

# The list: NAMES[i] is the check name, WFS[i] its workflow file or empty.
NAMES=()
WFS=()
while IFS= read -r line || [ -n "$line" ]; do
    line=$(printf '%s' "$line" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')
    [ -n "$line" ] || continue
    # "<file>.yml:<name>" with no space is neither form: refused rather than
    # read as a check name of that spelling, which no job would ever have.
    # skills/release/scripts/required-checks_test.sh copies this split as
    # PREFIX_RE; change both together.
    if grep -q '^[A-Za-z0-9._-]*\.ya*ml:[^[:space:]]' <<<"$line"; then
        echo "required-checks-run: '$line' has no space after the colon; write \"<file>.yml: <check name>\"" >&2
        exit 2
    fi
    wf=$(printf '%s\n' "$line" | sed -n 's/^\([A-Za-z0-9._-]*\.ya*ml\):[[:space:]][[:space:]]*.*$/\1/p')
    if [ -n "$wf" ]; then
        name=$(printf '%s\n' "$line" | sed 's/^[A-Za-z0-9._-]*\.ya*ml:[[:space:]]*//')
    else
        name=$line
    fi
    NAMES+=("$name")
    WFS+=("$wf")
done
[ "${#NAMES[@]}" -gt 0 ] || { echo "required-checks-run: no required check names on stdin" >&2; exit 2; }
NAMES_TEXT=$(printf '%s\n' "${NAMES[@]}")

wf_of() {
    local i=0
    while [ "$i" -lt "${#NAMES[@]}" ]; do
        if [ "${NAMES[$i]}" = "$1" ]; then printf '%s' "${WFS[$i]}"; return; fi
        i=$((i + 1))
    done
}
# add_once <list> <item>: the newline list with item appended unless present.
add_once() {
    if grep -qxF -- "$2" <<<"$1"; then printf '%s' "$1"
    elif [ -z "$1" ]; then printf '%s' "$2"
    else printf '%s\n%s' "$1" "$2"; fi
}

READER=${SIGNOFF_READ:-}
if [ -z "$READER" ]; then
    if [ -f "$HERE/../../../scripts/signoff-read.sh" ]; then
        READER="$HERE/../../../scripts/signoff-read.sh"
    else
        READER="$HERE/signoff-read.sh"
    fi
fi
TAB=$(printf '\t')

# The gate's first read.
OUT=$(printf '%s\n' "$NAMES_TEXT" | bash "$GATE" "$REPO" "$SHA")
RC=$?
printf '%s\n' "$OUT"
case "$RC" in
    0) say "every required check is green on $SHA: nothing was run or waited on"; exit 0 ;;
    1) ;;
    *) exit "$RC" ;;
esac

# The baseline: each check's newest result before the release starts
# anything. A red result later counts as this release's only when it isn't the
# baseline's own (a re-run's failure has a new time; a check pending in the
# baseline that ends red has its completion time).
if ! BASE=$(bash "$READER" "$REPO" "$SHA" "${NAMES[@]}"); then
    echo "required-checks-run: the results of $SHA could not be read" >&2
    exit 3
fi
# base_of <name>: "<state> <at>" of the name's baseline result.
base_of() {
    printf '%s\n' "$BASE" | awk -F "$TAB" -v n="$1" '$1 == n { print $3 " " $6; exit }'
}

# Classify each refused check. Nothing starts until every one is suppliable.
RERUN_NAMES=""
DISPATCH_WFS=""
DISPATCHED=""
WAITING=""
UNSUPPLIED=""
while IFS= read -r l; do
    case "$l" in
        "pending: "*)
            n=$(printf '%s' "${l#pending: }" | sed 's/ ([^()]*)$//')
            WAITING=$(add_once "$WAITING" "$n") ;;
        "failed: "*)
            body=${l#failed: }
            n=$(printf '%s' "$body" | sed 's/ ([^()]*)$//')
            state=$(printf '%s' "$body" | sed -n 's/.* (\([^()]*\))$/\1/p')
            case "$state" in
                failure|cancelled|timed_out)
                    RERUN_NAMES=$(add_once "$RERUN_NAMES" "$n") ;;
                skipped)
                    wf=$(wf_of "$n")
                    if [ -n "$wf" ]; then DISPATCH_WFS=$(add_once "$DISPATCH_WFS" "$wf")
                    else UNSUPPLIED=$(add_once "$UNSUPPLIED" "$n ($state; its line names no workflow to dispatch)"); fi ;;
                *)
                    UNSUPPLIED=$(add_once "$UNSUPPLIED" "$n ($state)") ;;
            esac ;;
        "missing: "*)
            n=$(printf '%s' "${l#missing: }" | sed 's/ (no result on [0-9a-f]*)$//')
            wf=$(wf_of "$n")
            if [ -n "$wf" ]; then DISPATCH_WFS=$(add_once "$DISPATCH_WFS" "$wf")
            else UNSUPPLIED=$(add_once "$UNSUPPLIED" "$n (missing; its line names no workflow to dispatch)"); fi ;;
    esac
done <<<"$OUT"

if [ -n "$UNSUPPLIED" ]; then
    while IFS= read -r u; do say "cannot run: $u"; done <<<"$UNSUPPLIED"
    refuse "a required check can't be run by the release; nothing was started"
fi

# A dry run starts nothing on the repository: it says what the release would
# run and refuses, so its answer is the gate's own read.
if [ "$READ_ONLY" = 1 ]; then
    [ -z "$WAITING" ] || while IFS= read -r n; do say "dry run: would wait for $n"; done <<<"$WAITING"
    [ -z "$RERUN_NAMES" ] || while IFS= read -r n; do say "dry run: would re-run the failed jobs behind $n"; done <<<"$RERUN_NAMES"
    [ -z "$DISPATCH_WFS" ] || while IFS= read -r w; do say "dry run: would dispatch $w on $REF"; done <<<"$DISPATCH_WFS"
    refuse "a dry run doesn't wait, re-run or dispatch; nothing was started"
fi

# A check pending at the gate's read that ended red before the baseline was
# read has that red result as its baseline, which the wait would never count
# as new; it refuses here instead.
if [ -n "$WAITING" ]; then
    while IFS= read -r n; do
        st=$(base_of "$n")
        st=${st%% *}
        case "$st" in
            success|queued|in_progress|pending|waiting|requested|"") ;;
            *) refuse "$n ended $st on $SHA while the release started; nothing was started" ;;
        esac
    done <<<"$WAITING"
fi

# The workflow runs to re-run: the run behind each failed check's newest
# result on the commit.
RERUN_IDS=""
if [ -n "$RERUN_NAMES" ]; then
    while IFS= read -r n; do
        if ! J=$(gh api -X GET "repos/$REPO/commits/$SHA/check-runs" -f check_name="$n" -f filter=latest 2>&1); then
            echo "required-checks-run: reading the check run of $n failed: ${J:0:300}" >&2
            exit 3
        fi
        url=$(printf '%s' "$J" | jq -r '[.check_runs[]?] | sort_by(.completed_at // .started_at // "") | last | .details_url // ""')
        id=$(printf '%s' "$url" | sed -n 's|.*/actions/runs/\([0-9][0-9]*\)/.*|\1|p')
        [ -n "$id" ] || refuse "cannot run: $n (its result is not from a workflow run of this repository); nothing was started"
        RERUN_IDS=$(add_once "$RERUN_IDS" "$id")
    done <<<"$RERUN_NAMES"
fi

# A dispatch records on <ref>'s tip, so it waits for nothing unless that tip
# is the release commit.
ref_tip() {
    gh api "repos/$REPO/git/ref/heads/$REF" | jq -r '.object.sha // empty'
}
if [ -n "$DISPATCH_WFS" ]; then
    # The ref goes into an API path here, so only a dispatch needs it plain;
    # a release that dispatches nothing takes any branch name, as before.
    case "$REF" in
        *[!A-Za-z0-9_./-]*) refuse "cannot dispatch on $REF: a branch name with characters other than letters, digits, _ . / - can't be dispatched on here. Nothing was started" ;;
    esac
    TIP=$(ref_tip)
    [ -n "$TIP" ] || { echo "required-checks-run: could not read the tip of $REF" >&2; exit 3; }
    if [ "$TIP" != "$SHA" ]; then
        refuse "$REF is at $TIP, not the release commit $SHA: a dispatch would record its checks on $TIP. Nothing was started. Release $REF's tip instead, or get the missing checks onto $SHA another way first"
    fi
fi

# A re-run needs no commit check of its own: its run id came from a check run
# on the release commit, and a re-run keeps its run's head_sha.
if [ -n "$RERUN_IDS" ]; then
    while IFS= read -r id; do
        say "re-running the failed jobs of workflow run $id"
        if ! E=$(gh api -X POST "repos/$REPO/actions/runs/$id/rerun-failed-jobs" 2>&1); then
            refuse "re-running workflow run $id was refused (${E:0:200}); the release token needs actions: write, and GitHub refuses while other jobs of that run are still running"
        fi
    done <<<"$RERUN_IDS"
fi

# dispatch_runs <wf>: the workflow's dispatched runs on <ref>, newest first.
dispatch_runs() {
    gh api -X GET "repos/$REPO/actions/workflows/$1/runs" -f event=workflow_dispatch -f branch="$REF" -f per_page=20
}
if [ -n "$DISPATCH_WFS" ]; then
    # The newest dispatched run of each workflow before this release's own,
    # so the run it starts is told apart by id rather than by a clock.
    BEFORE=""
    while IFS= read -r wf; do
        R=$(dispatch_runs "$wf") || { echo "required-checks-run: listing the runs of $wf failed" >&2; exit 3; }
        top=$(printf '%s' "$R" | jq -r '[.workflow_runs[]?.id] | max // 0')
        case "$top" in ''|*[!0-9]*) echo "required-checks-run: the runs of $wf are not the expected JSON" >&2; exit 3 ;; esac
        BEFORE="$BEFORE$wf $top
"
    done <<<"$DISPATCH_WFS"
    while IFS= read -r wf; do
        say "dispatching $wf on $REF"
        if ! E=$(gh api -X POST "repos/$REPO/actions/workflows/$wf/dispatches" -f ref="$REF" 2>&1); then
            refuse "dispatching $wf was refused (${E:0:200}); the workflow needs a workflow_dispatch trigger and the release token actions: write"
        fi
    done <<<"$DISPATCH_WFS"
    # Each dispatched run must record on the release commit. GitHub lists a
    # run a few seconds after the dispatch.
    while IFS= read -r wf; do
        top=$(printf '%s' "$BEFORE" | awk -v w="$wf" '$1 == w { print $2; exit }')
        waited=0
        RUN=""
        LIST_ERR=""
        while :; do
            if R=$(dispatch_runs "$wf"); then LIST_ERR=""; else R=""; LIST_ERR=" (the last listing of its runs failed)"; fi
            RUN=$(printf '%s' "$R" | jq -r --argjson top "$top" \
                '[.workflow_runs[]? | select(.id > $top)] | sort_by(.id) | first | if . == null then empty else "\(.id) \(.head_sha)" end')
            [ -z "$RUN" ] || break
            [ "$waited" -lt "$FIND" ] || refuse "GitHub listed no run of $wf dispatched on $REF within ${FIND}s$LIST_ERR"
            sleep "$POLL"
            waited=$((waited + (POLL > 0 ? POLL : 1)))
        done
        id=${RUN%% *}
        head=${RUN#* }
        if [ "$head" != "$SHA" ]; then
            refuse "the dispatched run $id of $wf is on $head, not the release commit $SHA: $REF moved during the release. Its results don't count for $SHA"
        fi
        say "dispatched run $id of $wf is on $SHA"
        DISPATCHED="$DISPATCHED$wf $id
"
    done <<<"$DISPATCH_WFS"
fi

# finished_dispatch <name>: whether this release dispatched the name's
# workflow and that run has completed, as of a read made after the results
# were read. Sets FD_WF and FD_ID. Returns 0 when it completed and was already
# seen completed at an earlier poll, so the results just read were read after
# it finished; 1 otherwise; 3 when the run can't be read. Seeing a run
# completed for the first time only records it: a result it wrote just before
# finishing may have missed this poll's read. The wait loop sets PREV_DONE to
# DONE_SEEN at the top of each poll, so a run first seen completed for one
# check is not taken as finished for another check of the same run in that
# poll; READ_NOW holds the runs already read this poll, each read once.
DONE_SEEN=""
PREV_DONE=""
READ_NOW=""
finished_dispatch() {
    local rs
    FD_WF=$(wf_of "$1")
    FD_ID=""
    [ -n "$FD_WF" ] || return 1
    FD_ID=$(printf '%s' "$DISPATCHED" | awk -v w="$FD_WF" '$1 == w { print $2; exit }')
    [ -n "$FD_ID" ] || return 1
    if grep -qxF -- "$FD_ID" <<<"$PREV_DONE"; then return 0; fi
    if grep -qxF -- "$FD_ID" <<<"$READ_NOW"; then return 1; fi
    if ! rs=$(gh api "repos/$REPO/actions/runs/$FD_ID" | jq -r '.status // empty'); then
        echo "required-checks-run: reading workflow run $FD_ID failed" >&2
        return 3
    fi
    READ_NOW=$(add_once "$READ_NOW" "$FD_ID")
    [ "$rs" = completed ] && DONE_SEEN=$(add_once "$DONE_SEEN" "$FD_ID")
    return 1
}

# Wait until every required check is green on the commit. A check that
# concludes red with a result other than its baseline is this release's run
# of it: refuse at once. One whose dispatched run finished without giving it
# a new result never will: refuse then too, rather than wait out the cap.
waited=0
last_note=0
while :; do
    PREV_DONE=$DONE_SEEN
    READ_NOW=""
    if ! RES=$(bash "$READER" "$REPO" "$SHA" "${NAMES[@]}"); then
        echo "required-checks-run: the results of $SHA could not be read" >&2
        exit 3
    fi
    green=0
    open=""
    # Read from a here-string, not a pipe: finished_dispatch's DONE_SEEN and
    # READ_NOW must outlive each line, which a piped loop's subshell drops.
    while IFS="$TAB" read -r name kind state _login _type at _desc; do
        [ -n "$name" ] || continue
        if [ "$kind" = check-run ] && [ "$state" = success ]; then
            green=$((green + 1))
            continue
        fi
        if [ "$kind" = check-run ]; then
            case "$state" in
                queued|in_progress|waiting|requested|pending) ;;
                *)
                    if [ "$state $at" != "$(base_of "$name")" ]; then
                        refuse "$name concluded $state on $SHA while the release waited; nothing was tagged or pushed"
                    fi
                    # Still the result from before the release: once the run
                    # dispatched for it has finished, no new one is coming (a
                    # path filter or a job condition skipped it again).
                    finished_dispatch "$name"
                    case $? in
                        0) refuse "the dispatched run $FD_ID of $FD_WF finished without a new $name result on $SHA (its newest is still the $state from before the release); nothing was tagged or pushed" ;;
                        3) exit 3 ;;
                    esac ;;
            esac
        elif [ "$kind" = none ]; then
            # Still missing: once the run dispatched for it has finished, the
            # check will never arrive (the line names the wrong workflow, or a
            # job condition skips it on a dispatch).
            finished_dispatch "$name"
            case $? in
                0) refuse "the dispatched run $FD_ID of $FD_WF finished without a $name check on $SHA; nothing was tagged or pushed" ;;
                3) exit 3 ;;
            esac
        elif [ "$kind" = status ]; then
            # A commit status never stands in for a check run, and nothing the
            # release started will replace it.
            refuse "$name is a commit status ($state) on $SHA, not a check run; nothing was tagged or pushed"
        fi
        open="$open${open:+, }$name"
    done <<<"$RES"
    [ "$green" -lt "${#NAMES[@]}" ] || break
    if [ "$waited" -ge "$MAX_WAIT" ]; then
        refuse "still waiting after ${MAX_WAIT}s for: $open"
    fi
    if [ $((waited - last_note)) -ge 600 ]; then
        say "waiting for: $open"
        last_note=$waited
    fi
    sleep "$POLL"
    waited=$((waited + (POLL > 0 ? POLL : 1)))
done

say "the release's runs finished; reading $SHA again"
printf '%s\n' "$NAMES_TEXT" | bash "$GATE" "$REPO" "$SHA"
