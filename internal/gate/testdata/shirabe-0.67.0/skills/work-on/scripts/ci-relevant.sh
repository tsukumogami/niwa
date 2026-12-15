#!/usr/bin/env bash
# ci-relevant.sh -- ci_passing's read of the checks a change can reach.
# Part of the work-on skill
#
# work-on.md's ci_passing gate runs this first. It waits on the relevant set
# rather than on every check: the hosted twins of the commands the change
# selects and the map's always_required list, read from the merge-base's
# verification map and again from the current default branch's on every
# read (run-verification.sh --relevant, which keeps the union and records it
# as the koto key relevant_checks.txt).
#
# Usage: ci-relevant.sh --session <s> [--ci-wait <all|>] [<pr>]
#
#   <pr>  the pull request, as pr-checks.sh takes it (a number, a URL or a
#         branch); without it, the current branch's.
#
# 1. run-verification.sh --relevant. `off` (no always_required at the
#    merge-base, CI_WAIT=all, or nothing relevant) is exit 3, and the gate
#    waits on every check as it did before the filter existed. A failure of
#    that read is exit 2, which the gate treats the same way.
# 2. pr-checks.sh <pr> --relevant <set> --json name,workflow,bucket,link. The
#    set is green when it lists at least one check and every one is in the
#    bucket `pass` (RELEVANT_GREEN_JQ). A relevant check that is skipped is
#    not passed: a twin like skill-gate (ubuntu-latest) `needs:` its slices,
#    so a failed slice leaves it skipped. A relevant check not reported yet
#    is pending. Not green is exit 1, each relevant check not passed named on
#    stderr, and so is a check read that fails.
#    A workflow the change edits is in the set as one `*` line (every check
#    of it). Its checks may also be skipped (RELEVANT_GREEN_JQ). Its runs at
#    the head are read too (step 2b): a run not completed holds the set, and
#    when the newest completed with a conclusion other than success, skipped
#    or neutral the set fails, so a job not reported yet can't let it pass.
#    When none of its checks is reported and it has no run at the head, runs
#    of other workflows only, the newest ten minutes old, mean it doesn't run
#    on this pull request, and it is dropped with a note on stderr, so a
#    path-filtered workflow holds the run ten minutes at most once the head
#    has any run; a head with no runs at all holds it until one appears.
# 3. Green: the checks outside the set that failed are noted, then exit 0.
#    A failing check outside the set never holds the green edge. Each one
#    gets one pull request comment per head, carrying only its name and its
#    link, both neutral (verification-route.sh's VR_NEUTRAL_JQ: control
#    characters, backticks, @, #, <, >, [ and ] can't mention, reference,
#    link or render anything), and a line in the koto key
#    ci_outside_failures.txt:
#
#      <head>\t<workflow>\t<check name>\t<link>\t<posted|not-posted>
#
#    (all neutral). A check whose line at this head says `posted` is never
#    commented on again; a `not-posted` one is tried again on the next green
#    read at the head. The run's final report names every check the key
#    lists. A failure anywhere in this step is said on stderr and leaves the
#    exit 0: the notice never holds the run.
#
# Exit codes: 0 green; 1 not green; 2 usage or a failed relevant read; 3 the
# filter is off. The gate waits on every check for anything but 0 and 1.
#
# Bash 3.2: no associative arrays, no mapfile.
set -uo pipefail

PROG=ci-relevant
OUTSIDE_KEY=ci_outside_failures.txt
# Green for the relevant set: at least one check, every one passed. A check
# the set names only through a workflow the change edits (job `*`) may also be
# skipped: a job its own `if:` skipped has finished and failed nothing. A
# check a twin or always_required line names still has to pass. $set comes
# from --slurpfile, so $set[0] is the set: an array of {workflow, job,
# display} objects.
RELEVANT_GREEN_JQ='
    def named($c): any($set[0][]; .job != "*" and .job == $c.name and .display == ($c.workflow // ""));
    length > 0 and all(.[]; .bucket == "pass"
        or (.bucket == "skipping" and .name != "*" and (named(.) | not)))'

usage() { echo "$PROG: $*" >&2; echo "usage: ci-relevant.sh --session <s> [--ci-wait <all|>] [<pr>]" >&2; exit 2; }
note() { echo "$PROG: $*" >&2; }

SESSION="" CI_WAIT_V="" SEL=""
while [ $# -gt 0 ]; do
    case "$1" in
        --session) [ $# -ge 2 ] && [ -z "$SESSION" ] || usage "--session needs one value"; SESSION=$2; shift 2 ;;
        --ci-wait) [ $# -ge 2 ] || usage "--ci-wait needs a value"; CI_WAIT_V=$2; shift 2 ;;
        -*) usage "unknown flag [$1]" ;;
        *) [ -z "$SEL" ] || usage "a second pull request [$1]"; SEL=$1; shift ;;
    esac
done
[ -n "$SESSION" ] || usage "--session is required"

HERE=$(CDPATH='' cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 2
TMP=$(mktemp -d "${TMPDIR:-/tmp}/ci-relevant.XXXXXX") || exit 2
trap 'rm -rf "$TMP"' EXIT

# ---- 1. the relevant set -----------------------------------------------------
"$HERE/run-verification.sh" --relevant --session "$SESSION" --ci-wait "$CI_WAIT_V" >"$TMP/set" \
    || { note "the relevant set could not be read, so the gate waits on every check"; exit 2; }
if [ "$(cat "$TMP/set")" = off ]; then
    exit 3
fi

# ---- 2. the relevant checks ---------------------------------------------------
"$HERE/pr-checks.sh" ${SEL:+"$SEL"} --relevant "$TMP/set" --json name,workflow,bucket,link >"$TMP/rel.json" \
    || { note "the relevant checks could not be read"; exit 1; }
jq -Rn '[inputs | select(test("\\S")) | split("\t") | {workflow: .[0], job: .[1], display: .[2]}]' "$TMP/set" >"$TMP/set.json" \
    || { note "the relevant set could not be read back"; exit 1; }

# ---- 2b. the runs of a workflow the change edits -------------------------------
# A workflow's checks are what GitHub has reported so far: a job that needs:
# another, or a matrix leg, may have no check until its turn comes, so the
# checks alone can be all green while the workflow is still running. A
# workflow run completes only once every job has. So for each workflow the
# change edits (a `*` line), the runs at the head are read too:
#
#   - any run of it not completed adds a pending entry, and the set holds;
#   - with every run completed, the newest (by creation time, then id)
#     decides: a conclusion other than success, skipped or neutral adds a
#     failed entry, and the set is not green, as with any failed relevant
#     check (exit 1, named on stderr with the bucket `fail`). Skipped and
#     neutral are tolerated as a skipped check is: the run finished and
#     failed nothing. Only the newest counts because an older run at the
#     same head can be cancelled by a newer one (a concurrency group), and
#     that cancellation says nothing about the workflow; a newest run that
#     was cancelled is still not green;
#   - otherwise it adds nothing, and its checks decide.
#
# pr-checks.sh lists a workflow with no check reported as one pending entry
# named `*`. Once the workflow has a run at the head, that entry is replaced
# by what the run says: pending while one is open, failed as above, and
# nothing at all once the newest has succeeded, since a completed run has
# reported its checks. With no run of it, the entry stays pending while the
# head has no runs yet. A head whose newest run is RUNS_SETTLE_SECONDS old
# and still has none of this workflow's is a head the workflow doesn't run
# on (a path filter, or no pull request trigger): the entry is dropped, said
# on stderr, and the run doesn't wait on it. The exception is a head with no
# runs at all, which leaves the clock unstarted and the entry pending until
# a run appears.
#
# The settle time is there because GitHub doesn't create an event's runs at
# once: the edited workflow's run can be queued after the others, and
# dropping it then would pass the gate before it ran. The clock is the newest
# run, so a run of another event at the same head (an earlier push) can't
# start it early: ten minutes with no new run at the head. Ten minutes is far
# past the usual few seconds between runs; a path-filtered edited workflow
# costs the run at most that long.
#
# A reusable workflow reports under its caller: its jobs are the caller's
# checks and its runs carry the caller's path, so an edited reusable file has
# no run of its own and, with no check either, is dropped after the settle
# time. What it changes is judged through its callers' checks only when the
# set names them.
#
# When the runs can't be read, an edited workflow with no check reported
# stays pending until they can, and one with checks reported is judged on
# those checks alone, as before this read existed: a host that can't read
# Actions runs then waits on what it can see rather than forever.
RUNS_SETTLE_SECONDS=600
edited_runs() {
    local head pr_url placeholders
    jq -e 'any(.[]; .job == "*")' "$TMP/set.json" >/dev/null || return 0
    placeholders=$(jq -r 'any(.[]; .name == "*")' "$TMP/rel.json")
    unread() {
        if [ "$placeholders" = true ]; then note "$1, so an edited workflow with no check stays pending"
        else note "$1, so an edited workflow is judged on its reported checks alone"; fi
    }
    gh pr view ${SEL:+"$SEL"} --json headRefOid,url --jq '[.headRefOid, .url] | @tsv' </dev/null >"$TMP/pr.head" \
        || { unread "the pull request could not be read"; return 0; }
    IFS=$'\t' read -r head pr_url <"$TMP/pr.head"
    [[ ${head:-} =~ ^[0-9a-f]{40}$ ]] || { unread "the pull request's head [${head:-}] is not a sha"; return 0; }
    # shellcheck source=pr-url.sh
    . "$HERE/pr-url.sh" || { unread "cannot load pr-url.sh"; return 0; }
    pr_url_parse "${pr_url:-}" || { unread "the pull request's URL can't be read"; return 0; }
    gh api "repos/$PR_OWNER/$PR_REPO/actions/runs?head_sha=$head&per_page=100" --hostname "$PR_HOST" --paginate \
        --jq '.workflow_runs[] | [.path, .created_at, .status, (.conclusion // ""), (.html_url // ""), (.id // 0)] | @tsv' </dev/null >"$TMP/runs" \
        || { unread "the runs at the head could not be read"; return 0; }
    # runs_of also takes a path with an @ suffix: a run's path names the
    # workflow file and, when GitHub adds one, the ref it ran from
    # (.github/workflows/ci.yml@refs/heads/main), while the set names the file.
    jq -c --rawfile runs "$TMP/runs" --slurpfile set "$TMP/set.json" --argjson settle "$RUNS_SETTLE_SECONDS" '
        ($runs | split("\n") | map(select(length > 0) | split("\t")
            | {path: .[0], created: (.[1] | fromdateiso8601), status: .[2], conclusion: .[3],
               link: (.[4] // ""), id: ((.[5] // "0") | tonumber)})) as $rows
        | (($rows | length) > 0 and (now - ($rows | map(.created) | max)) >= $settle) as $settled
        | [$set[0][] | select(.job == "*")] as $edited
        | def runs_of($f): [$rows[] | select(.path == $f or (.path | startswith($f + "@")))];
          def ran($d): any($edited[]; .display == $d and (runs_of(.workflow) | length) > 0);
          def entry($d; $bucket; $r): {name: "*", workflow: $d, bucket: $bucket, link: ($r.link // "")};
          def verdict($e): runs_of($e.workflow) as $r
              | ($r | map(select(.status != "completed"))) as $open
              | ($r | max_by([.created, .id])) as $newest
              | if ($open | length) > 0 then entry($e.display; "pending"; $open[0])
                elif $newest != null and ($newest.conclusion as $c | ["success", "skipped", "neutral"] | index([$c]) | not)
                then entry($e.display; "fail"; $newest)
                else empty end;
          {dropped: [.[] | select(.name == "*" and (ran(.workflow) | not) and $settled) | .workflow] | unique,
           rel: ([.[] | select(.name != "*" or ((ran(.workflow) | not) and ($settled | not)))]
                 + [$edited[] | verdict(.)] | unique_by([.name, .workflow, .bucket]))}' "$TMP/rel.json" >"$TMP/rel.next" \
        || { unread "the runs at the head could not be compared"; return 0; }
    [ -s "$TMP/runs" ] || { [ "$placeholders" = true ] && note "no run at the head yet, so an edited workflow with no check stays pending"; }
    jq -r '.dropped[]' "$TMP/rel.next" \
        | sed "s/^/$PROG: edited by this change, but it has no run at the head, so it is not waited on: /" >&2
    jq '.rel' "$TMP/rel.next" >"$TMP/rel.json"
}
edited_runs

GREEN=$(jq -r --slurpfile set "$TMP/set.json" "$RELEVANT_GREEN_JQ" "$TMP/rel.json") || { note "the relevant checks are not a list"; exit 1; }
if [ "$GREEN" != true ]; then
    jq -r '.[] | select(.bucket != "pass") | "\(.name) (\(.workflow)): \(.bucket)"' "$TMP/rel.json" \
        | sed "s/^/$PROG: relevant, not passed: /" >&2
    exit 1
fi

# ---- 3. the failing checks outside the set ------------------------------------
# notice: never changes the exit; every failure is said and returns.
notice() {
    local head pr_url n i check name wf link status
    "$HERE/pr-checks.sh" ${SEL:+"$SEL"} --outside "$TMP/set" --json name,workflow,bucket,link >"$TMP/out.json" \
        || { note "the checks outside the relevant set could not be read, so none is noted"; return 0; }
    # shellcheck source=verification-route.sh
    . "$HERE/verification-route.sh" || { note "cannot load verification-route.sh, so no outside check is noted"; return 0; }
    jq -c "$VR_NEUTRAL_JQ"' [.[] | select(.bucket == "fail")
        | {name: (.name // "" | neutral), workflow: (.workflow // "" | neutral), link: (.link // "" | neutral)}]' \
        "$TMP/out.json" >"$TMP/failed.json" || { note "the outside checks could not be read"; return 0; }
    [ "$(jq 'length' "$TMP/failed.json")" -gt 0 ] || return 0

    gh pr view ${SEL:+"$SEL"} --json headRefOid,url --jq '[.headRefOid, .url] | @tsv' </dev/null >"$TMP/pr" \
        || { note "the pull request could not be read, so no outside check is noted"; return 0; }
    IFS=$'\t' read -r head pr_url <"$TMP/pr"
    [[ ${head:-} =~ ^[0-9a-f]{40}$ ]] || { note "the pull request's head [${head:-}] is not a sha, so no outside check is noted"; return 0; }

    : >"$TMP/key"
    koto context exists "$SESSION" "$OUTSIDE_KEY"
    case $? in
        0) koto context get "$SESSION" "$OUTSIDE_KEY" >"$TMP/key" \
               || { note "could not read $OUTSIDE_KEY, so no outside check is noted"; return 0; } ;;
        1) ;;
        *) note "could not ask koto for $OUTSIDE_KEY, so no outside check is noted"; return 0 ;;
    esac
    jq -Rn '[inputs | select(length > 0) | split("\t")]' "$TMP/key" >"$TMP/key.json" \
        || { note "$OUTSIDE_KEY could not be read"; return 0; }

    # The checks still to post: no `posted` line at this head.
    jq -c --arg h "$head" --slurpfile k "$TMP/key.json" '
        [.[] | . as $c | select(any($k[0][]; .[0] == $h and .[1] == $c.workflow and .[2] == $c.name and .[4] == "posted") | not)]' \
        "$TMP/failed.json" >"$TMP/todo.json" || { note "the outside checks could not be compared"; return 0; }
    n=$(jq 'length' "$TMP/todo.json")
    : >"$TMP/new"
    i=0
    while [ "$i" -lt "$n" ]; do
        check=$(jq -c --argjson i "$i" '.[$i]' "$TMP/todo.json")
        name=$(jq -r '.name' <<<"$check")
        wf=$(jq -r '.workflow' <<<"$check")
        link=$(jq -r '.link' <<<"$check")
        {
            printf 'A check outside the ones this change can reach failed. This run did not wait on it.\n\n'
            printf '`%s` `%s`\n' "$name" "$link"
        } >"$TMP/body"
        status=not-posted
        if gh pr comment ${SEL:+"$SEL"} --body-file "$TMP/body" </dev/null >"$TMP/comment.out" 2>"$TMP/comment.err"; then
            status=posted
        else
            note "the comment on $name could not be posted: $(head -n 1 "$TMP/comment.err")"
        fi
        printf '%s\t%s\t%s\t%s\t%s\n' "$head" "$wf" "$name" "$link" "$status" >>"$TMP/new"
        note "outside the relevant set, failed: $name ($link), comment $status on ${pr_url:-the pull request}"
        i=$((i + 1))
    done
    [ -s "$TMP/new" ] || return 0
    # The key: every line kept but the ones just retried, then the new ones.
    jq -Rn '[inputs | select(length > 0) | split("\t")]' "$TMP/new" >"$TMP/new.json" \
        || { note "the new lines could not be read"; return 0; }
    jq -r --slurpfile n "$TMP/new.json" '
        [.[] | . as $l | select(any($n[0][]; .[0] == $l[0] and .[1] == $l[1] and .[2] == $l[2]) | not)] + $n[0]
        | .[] | join("\t")' "$TMP/key.json" >"$TMP/key.next" \
        || { note "$OUTSIDE_KEY could not be rebuilt"; return 0; }
    koto context add "$SESSION" "$OUTSIDE_KEY" --from-file "$TMP/key.next" >/dev/null \
        || note "could not write $OUTSIDE_KEY"
    return 0
}
notice
exit 0
