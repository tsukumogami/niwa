#!/usr/bin/env bash
# head-ci.sh -- has any job failed at this commit, even inside a run that is
# still waiting on a runner?
#
# A run has no conclusion while any of its jobs is queued, so a Linux job that
# failed in a run whose macOS leg waits for one of the org's two macOS runners
# stays invisible to anything that reads a run's status or the commit's
# combined status, for hours (shirabe#2366). This reads below the run: every
# push run GitHub has at the commit, each run's jobs at their latest attempt,
# and the commit's statuses.
#
# Usage:
#   head-ci.sh [--repo <owner/repo>] [--exclude-run <id>] <sha>
#   head-ci.sh [--repo <owner/repo>] [--exclude-run <id>] --watch
#              [--interval <s>] [--settle <s>] [--deadline <s>] <sha>
#
#   <sha>           the full 40-hex commit
#   --repo          the repository; default `gh repo view`'s
#   --exclude-run   a run id to leave out (the watching run's own)
#
# The reads, every one `gh api --method GET`:
#   1. repos/R/actions/runs?head_sha=<sha>&event=push, paginated. A run for
#      another commit is dropped.
#   2. repos/R/actions/runs/<id>/jobs?filter=all, paginated, for every run
#      not completed with success, skipped or neutral. A run that concluded
#      success has no failed job to find, so its jobs aren't read. Each job
#      name keeps only its entry from the highest run_attempt, which is what
#      filter=latest lists; GitHub answers filter=latest with HTTP 502 often.
#      Any jobs listing can 502 now and then, so a 5xx is tried again after
#      2, 5 and 10 seconds before the read counts as failed.
#   3. repos/R/commits/<sha>/status, the latest status of each context.
#
# What counts:
#   failed   a job that completed failure or timed_out; a run that completed
#            failure, timed_out or startup_failure with no such job to name
#            (a run that never started has no jobs); a status in failure or
#            error.
#   pending  a job queued, waiting, in progress or otherwise not completed,
#            and a run not completed with no job listed yet. Never a failure.
#   noted    a cancelled job, listed and not counted. A push run is never
#            cancelled by concurrency, so one is a person's cancel.
#   no run   a commit with no push run at all (a squash-merge commit whose
#            paths matched no push workflow) is no failure.
#
# Output on stdout, one line each, then a summary line:
#   failed: <workflow> / <job> (<conclusion>) <url>
#   failed: <workflow> (run <conclusion>, no failed job listed) <url>
#   failed: status <context> (<state>) <url>
#   pending: <workflow> / <job> (<status>, <runner labels>)
#   pending: <workflow> (run <status>, no job listed yet)
#   cancelled: <workflow> / <job> (not counted)
#   head-ci: <sha>: <n> push runs, <m> jobs read: <f> failed, <p> pending
#   head-ci: <sha>: no push run at this commit
#
# Exit codes (one-shot):
#   0  nothing failed and nothing pending, or no push run at all
#   1  something failed
#   2  a read failed, or bad usage; never read it as green
#   3  nothing failed yet, something still pending
#
# --watch repeats the read every --interval seconds (default 120) and stops:
#   1  as soon as something failed, printing the read;
#   0  once nothing has been left to wait on for --settle seconds (default
#      120), counted from the first read in a row that found nothing, so a
#      run created late, or a job listed only once the jobs it `needs:`
#      finished, has a read in which to appear;
#   3  at --deadline seconds (default 10200) with something still waited on;
#   2  after three reads in a row failed.
# It waits only on the non-macOS jobs of a run that has a macOS job, and on a
# run with no job listed yet or whose listed jobs all finished while the run
# hasn't (a job that `needs:` others is listed late). A run with no macOS leg
# concludes on its own, and a queued macOS leg is the wait this exists to not
# make, so neither is waited on. A macOS job is one whose runner labels
# include one starting `macos`.
#
# Needs gh and jq. bash 3.2 floor: no associative arrays, no namerefs, no
# mapfile.

set -uo pipefail

usage() { echo "usage: head-ci.sh [--repo <owner/repo>] [--exclude-run <id>] [--watch [--interval <s>] [--settle <s>] [--deadline <s>]] <sha>" >&2; exit 2; }

REPO=""
EXCLUDE=""
WATCH=0
INTERVAL=120
SETTLE=120
DEADLINE=10200
SHA=""

is_uint() { case "$1" in ''|*[!0-9]*) return 1 ;; *) return 0 ;; esac; }

# gh_retry <out> <err> <gh args...>: gh into <out>, its stderr into <err>.
# GitHub's jobs listings fail with a 5xx now and then, on every form of the
# call, so a 5xx is tried again after 2, 5 and 10 seconds (GH_RETRY_DELAYS
# overrides the waits). Any other failure, a 4xx included, returns at once.
gh_retry() {
    local out=$1 err=$2 d; shift 2
    for d in ${GH_RETRY_DELAYS:-2 5 10} last; do
        gh "$@" >"$out" 2>"$err" && return 0
        if [ "$d" = last ] || ! grep -qE 'HTTP 5[0-9][0-9]' "$err"; then return 1; fi
        sleep "$d"
    done
}

while [ $# -gt 0 ]; do
    case "$1" in
        --repo) [ $# -ge 2 ] || usage; REPO=$2; shift 2 ;;
        --exclude-run) [ $# -ge 2 ] || usage; EXCLUDE=$2; shift 2 ;;
        --watch) WATCH=1; shift ;;
        --interval) [ $# -ge 2 ] || usage; INTERVAL=$2; shift 2 ;;
        --settle) [ $# -ge 2 ] || usage; SETTLE=$2; shift 2 ;;
        --deadline) [ $# -ge 2 ] || usage; DEADLINE=$2; shift 2 ;;
        --) shift; break ;;
        -*) echo "head-ci: unknown flag: $1" >&2; usage ;;
        *) [ -z "$SHA" ] || usage; SHA=$1; shift ;;
    esac
done
if [ $# -gt 0 ]; then
    [ -z "$SHA" ] && [ $# -eq 1 ] || usage
    SHA=$1
fi

case "$SHA" in
    *[!0-9a-f]*|'') sha_ok=0 ;;
    *) if [ "${#SHA}" -eq 40 ]; then sha_ok=1; else sha_ok=0; fi ;;
esac
if [ "$sha_ok" -ne 1 ]; then
    echo "head-ci: <sha> must be a full 40-hex commit, got '$SHA'" >&2
    exit 2
fi
[ -z "$EXCLUDE" ] || is_uint "$EXCLUDE" || { echo "head-ci: --exclude-run must be a run id" >&2; exit 2; }
for v in "$INTERVAL" "$SETTLE" "$DEADLINE"; do
    is_uint "$v" || { echo "head-ci: --interval, --settle and --deadline take whole seconds" >&2; exit 2; }
done
for need in gh jq; do
    command -v "$need" >/dev/null 2>&1 || { echo "head-ci: $need is not on PATH" >&2; exit 2; }
done

# gh's own error, when it can't name the repository, reaches stderr above ours.
if [ -z "$REPO" ]; then
    REPO=$(gh repo view --json nameWithOwner --jq .nameWithOwner) || REPO=""
fi
case "$REPO" in
    */*/*|/*|*/|*[!A-Za-z0-9_./-]*) repo_ok=0 ;;
    */*) repo_ok=1 ;;
    *) repo_ok=0 ;;
esac
if [ "$repo_ok" -ne 1 ]; then
    echo "head-ci: no repository (pass --repo <owner/repo>), got '$REPO'" >&2
    exit 2
fi

TMPD=$(mktemp -d "${TMPDIR:-/tmp}/head-ci.XXXXXX") || { echo "head-ci: mktemp failed" >&2; exit 2; }
case "$TMPD" in */head-ci.*) ;; *) echo "head-ci: mktemp gave '$TMPD'" >&2; exit 2 ;; esac
trap 'rm -rf "$TMPD"' EXIT

# read_head -- one read of the commit. Writes the report to $TMPD/report and
# the number of runs waited on (for --watch) to $TMPD/waiting. Returns the
# one-shot exit code.
read_head() {
    # A failed read leaves no report, so a stale one is never printed for it.
    rm -f "$TMPD/report"
    : >"$TMPD/runs.raw"
    if ! gh api --method GET "repos/$REPO/actions/runs?head_sha=$SHA&event=push&per_page=100" \
            --paginate >"$TMPD/runs.raw" 2>"$TMPD/err"; then
        echo "head-ci: reading the push runs at $SHA failed: $(head -c 300 "$TMPD/err")" >&2
        return 2
    fi
    if ! jq -s --arg sha "$SHA" --arg ex "$EXCLUDE" '
            [ .[].workflow_runs[]?
              | select(.head_sha == $sha and ((.id | tostring) != $ex))
              | {id, name, status, conclusion, html_url} ]
            | unique_by(.id)' "$TMPD/runs.raw" >"$TMPD/runs.json" 2>"$TMPD/err"; then
        echo "head-ci: the push runs at $SHA did not parse" >&2
        return 2
    fi

    echo '[]' >"$TMPD/jobs.json"
    ids=$(jq -r '.[] | select(.status != "completed" or ((.conclusion // "") | IN("success", "skipped", "neutral") | not)) | .id' "$TMPD/runs.json")
    for id in $ids; do
        if ! gh_retry "$TMPD/jobs.raw" "$TMPD/err" api --method GET \
                "repos/$REPO/actions/runs/$id/jobs?filter=all&per_page=100" --paginate; then
            echo "head-ci: reading the jobs of run $id failed: $(head -c 300 "$TMPD/err")" >&2
            return 2
        fi
        if ! jq -s --argjson run "$id" --slurpfile acc "$TMPD/jobs.json" '
                [ .[].jobs[]? ] as $all
                | ($all | group_by(.name) | map(max_by(.run_attempt // 1) | .id)) as $keep
                | $acc[0] + [ $all[] | select(.id | IN($keep[]))
                    | {run: $run, name, status, conclusion, html_url, labels: (.labels // [])} ]' \
                "$TMPD/jobs.raw" >"$TMPD/jobs.next" 2>"$TMPD/err"; then
            echo "head-ci: the jobs of run $id did not parse" >&2
            return 2
        fi
        mv "$TMPD/jobs.next" "$TMPD/jobs.json"
    done

    if ! gh api --method GET "repos/$REPO/commits/$SHA/status?per_page=100" >"$TMPD/status.raw" 2>"$TMPD/err"; then
        echo "head-ci: reading the statuses at $SHA failed: $(head -c 300 "$TMPD/err")" >&2
        return 2
    fi
    if ! jq '[ .statuses[]? | {context, state, target_url} ]' "$TMPD/status.raw" >"$TMPD/status.json" 2>"$TMPD/err"; then
        echo "head-ci: the statuses at $SHA did not parse" >&2
        return 2
    fi

    if ! jq -r -n --arg sha "$SHA" \
            --slurpfile runs "$TMPD/runs.json" \
            --slurpfile jobs "$TMPD/jobs.json" \
            --slurpfile st "$TMPD/status.json" '
        def mac: any(.labels[]?; ascii_downcase | startswith("macos"));
        def done: .status == "completed";
        def bad: done and ((.conclusion // "") | IN("failure", "timed_out"));
        $runs[0] as $R | $jobs[0] as $J | $st[0] as $S
        | ($R | map({key: (.id | tostring), value: .name}) | from_entries) as $wf
        | [ $J[] | select(bad) | "failed: \($wf[.run | tostring]) / \(.name) (\(.conclusion)) \(.html_url // "")" ] as $fj
        | [ $R[] | . as $r
            | select(done and ((.conclusion // "") | IN("failure", "timed_out", "startup_failure")))
            | select([ $J[] | select(.run == $r.id and bad) ] | length == 0)
            | "failed: \(.name) (run \(.conclusion), no failed job listed) \(.html_url // "")" ] as $fr
        | [ $S[] | select(.state == "failure" or .state == "error")
            | "failed: status \(.context) (\(.state)) \(.target_url // "")" ] as $fs
        | [ $J[] | select(done | not)
            | "pending: \($wf[.run | tostring]) / \(.name) (\(.status), \(.labels | join(" ")))" ] as $pj
        | [ $R[] | . as $r | select(done | not)
            | select([ $J[] | select(.run == $r.id) ] | length == 0)
            | "pending: \(.name) (run \(.status), no job listed yet)" ] as $pr
        | [ $J[] | select(done and .conclusion == "cancelled")
            | "cancelled: \($wf[.run | tostring]) / \(.name) (not counted)" ] as $cj
        | [ $R[] | . as $r | select(done | not)
            | [ $J[] | select(.run == $r.id) ] as $rj
            | select(($rj | length) == 0
                     or (any($rj[]; mac)
                         and (any($rj[]; (done | not) and (mac | not))
                              or all($rj[]; done)))) ] as $wait
        | ($fj + $fr + $fs) as $failed
        | ($pj + $pr) as $pending
        | { lines: ($failed + $pending + $cj
                    + [ if ($R | length) == 0
                        then "head-ci: \($sha): no push run at this commit"
                        else "head-ci: \($sha): \($R | length) push runs, \($J | length) jobs read: \($failed | length) failed, \($pending | length) pending"
                        end ]),
            code: (if ($failed | length) > 0 then 1 elif ($pending | length) > 0 then 3 else 0 end),
            waiting: ($wait | length) }
        | "\(.code) \(.waiting)", .lines[]' >"$TMPD/out" 2>"$TMPD/err"; then
        echo "head-ci: judging the read failed: $(head -c 300 "$TMPD/err")" >&2
        return 2
    fi
    sed -n '2,$p' "$TMPD/out" >"$TMPD/report"
    code=2
    waiting=0
    read -r code waiting <"$TMPD/out"
    printf '%s\n' "$waiting" >"$TMPD/waiting"
    return "$code"
}

if [ "$WATCH" -eq 0 ]; then
    read_head
    rc=$?
    [ -f "$TMPD/report" ] && [ "$rc" -ne 2 ] && cat "$TMPD/report"
    exit "$rc"
fi

start=$SECONDS
errors=0
quiet_since=
while :; do
    read_head
    rc=$?
    elapsed=$((SECONDS - start))
    if [ "$rc" -eq 2 ]; then
        errors=$((errors + 1))
        if [ "$errors" -ge 3 ]; then
            echo "head-ci: watch: three reads in a row failed; giving up" >&2
            exit 2
        fi
    else
        errors=0
        if [ "$rc" -eq 1 ]; then
            cat "$TMPD/report"
            exit 1
        fi
        waiting=$(cat "$TMPD/waiting")
        echo "head-ci: watch: ${elapsed}s: $waiting run(s) still waited on" >&2
        if [ "$waiting" -gt 0 ]; then
            quiet_since=
        else
            [ -n "$quiet_since" ] || quiet_since=$SECONDS
            if [ $((SECONDS - quiet_since)) -ge "$SETTLE" ]; then
                cat "$TMPD/report"
                exit 0
            fi
        fi
    fi
    if [ "$elapsed" -ge "$DEADLINE" ]; then
        [ -f "$TMPD/report" ] && cat "$TMPD/report"
        echo "head-ci: watch: still waiting after ${DEADLINE}s" >&2
        exit 3
    fi
    sleep "$INTERVAL"
done
