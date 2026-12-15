#!/usr/bin/env bash
# quiet-check.sh -- the check action of state quiet_check: which workers have
# gone quiet, and is this their first or second silent check? Read-only: it
# never messages, redispatches or tears anything down.
#
# For every Holdings row (state-holding.sh --list) the last activity is the
# latest of: its pull request's head commit date (gh pr view --json
# headRefOid, then the commit), the latest `wait` evidence with event
# `report` naming it as unit, the latest `dispatch` evidence naming it as
# topic, and the run start (a restart resets the counts, erring toward one
# more status message).
#
# A topic's earlier silent checks are the QUIET captures in this run (each
# seal checked against a real entry into quiet_check) that named it silent
# after its last activity. The topic is silent in this sweep when 30 minutes
# have passed since the later of its last activity and its latest earlier
# silent check, so a worker is checked at most once per 30 minutes and a
# status message gets 30 minutes to be answered.
#
# Verdict tokens:
#   quiet-none                 no topic is silent
#   first-silence <t1> <t2>... silent topics, none checked silent before
#   second-silence <t1>...     the silent topics with an earlier silent check
#                              since their last activity (wins over first)
# Topics are space-separated: koto captures only letters, digits, spaces and
# `: / _ . - @`, and a dispatch topic never holds a space.
# A holding a pause in the record holds (pause-read.sh over the Standing rows
# state-stored-set.sh --list reads) is never silent: its worker was told to stop at
# a safe point, so its silence is what the pause asked for, and the sweep that
# skips it isn't a silent check. The resume doesn't reset its last activity,
# but a silent check made before the latest `resume` tick no longer counts, so
# the first sweep after a resume sends one status message rather than going
# straight to the failure branch on a silence from before the pause
# (docs/designs/current/DESIGN-coordinate-paused-state.md, Decision 1).
#
# The detail goes to context key coord/quiet.json as data: per holding its
# last activity, whether it is silent, its earlier silent checks, and the
# pause that holds it, or null.
#
# Usage:
#   quiet-check.sh --session S [--now YYYY-MM-DDTHH:MM:SSZ] [--no-seal]
#
# The record is the run's, read through its session; --now and --no-seal are
# for tests.
#
# Exit codes: 0 a verdict was printed; 2 a read failed; 64 usage.
#
# The record through state-holding.sh --list and state-stored-set.sh --list.
# GitHub reads: gh pr view <n> --repo <repo> --json headRefOid;
# gh api --method GET repos/<repo>/commits/<sha> --jq .commit.committer.date
set -uo pipefail

PROG=quiet-check
HERE=$(cd "$(dirname "$0")" && pwd)
SESSION= SCOPE= NAME= REPO= NOW=
NO_SEAL=0
QUIET_SECONDS=1800

usage() { sed -n '/^# Usage:/,/^# Exit codes:/p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 64; }
while [ $# -gt 0 ]; do
    case "$1" in
        --session) [ $# -ge 2 ] || usage; SESSION=$2; shift 2 ;;
        --now) [ $# -ge 2 ] || usage; NOW=$2; shift 2 ;;
        --no-seal) NO_SEAL=1; shift ;;
        *) usage ;;
    esac
done
[ -n "$SESSION" ] || usage
. "$HERE/state-common.sh"
lib_facts
[ -n "$NOW" ] || NOW=$(lib_now)
NOW_S=$(lib_epoch "$NOW") || usage
lib_log_readable || lib_die2 "no readable log for $SESSION"

T=$(mktemp -d "${TMPDIR:-/tmp}/quiet-check.XXXXXX") || lib_die2 "cannot make a temporary directory"
trap 'rm -rf "$T"' EXIT
# One record read for the step: the holdings and the Standing rows come from
# one read of the sections the two listers print (shirabe#1315).
rs_once_begin "$T/once" "holdings run standing work" || lib_die2 "cannot make a temporary directory"

bash "$HERE/state-holding.sh" --session "$SESSION" --list > "$T/holdings.json" 2> "$T/h.err" \
    || lib_die2 "state-holding.sh --list failed: $(lib_scrub < "$T/h.err")"
# The pauses, for the units the holdings carry.
bash "$HERE/state-stored-set.sh" --session "$SESSION" --list > "$T/state.json" 2> "$T/s.err" \
    || lib_die2 "state-stored-set.sh --list failed: $(lib_scrub < "$T/s.err")"
jq -c '[.[].unit]' "$T/holdings.json" > "$T/units.json" || lib_die2 "jq failed"
bash "$HERE/pause-read.sh" --standing "$T/state.json" --units "$T/units.json" --session "$SESSION" > "$T/pauses.json" 2> "$T/p.err" \
    || lib_die2 "cannot read the record's pauses: $(lib_scrub < "$T/p.err")"

START=$(bash "$HERE/coord-log.sh" run-start --session "$SESSION" 2>/dev/null) || lib_die2 "cannot read the run start"
START_S=$(lib_epoch "$START") || lib_die2 "the run start $START is not a time"

# Earlier sweeps: "<epoch>\t<word>\t<topics>" per QUIET capture whose seal checks.
: > "$T/sweeps.tsv"
bash "$HERE/coord-log.sh" captures --session "$SESSION" --name QUIET > "$T/quiet.jsonl" 2> /dev/null
[ $? -eq 2 ] && lib_die2 "cannot read the session log"
while IFS= read -r E; do
    TS=$(printf '%s' "$E" | jq -r '.timestamp')
    V=$(printf '%s' "$E" | jq -r '.value')
    bash "$HERE/coord-log.sh" check --session "$SESSION" --state quiet_check --sealed "$V" --any-visit > /dev/null 2>&1 || continue
    S=$(lib_epoch "$TS") || continue
    B=${V% sealed:*}
    W=${B%% *}
    case "$W" in first-silence|second-silence) printf '%s\t%s\t%s\n' "$S" "$W" "${B#* }" >> "$T/sweeps.tsv" ;; esac
done < "$T/quiet.jsonl"

# latest_evidence <state> <field> <value>: epoch of the latest such evidence
# (at wait, only a report), or empty.
latest_evidence() {
    local ts
    set -- --state "$1" --where "$2=$3"
    [ "$2" = wait ] && set -- "$@" --where 'event=report|progress'
    local out rc
    out=$(bash "$HERE/coord-log.sh" evidence --session "$SESSION" "$@"); rc=$?
    case $rc in 0) ;; 1) return 0 ;; *) echo x > "$T/read-failed"; return 0 ;; esac
    ts=$(printf '%s' "$out" | jq -r '.timestamp // empty')
    [ -n "$ts" ] && lib_epoch "$ts"
}

# The latest resume tick: silent checks before it don't count. It is the
# run's latest, whichever pause it ended, so one lane's resume also gives
# every other worker one more status-message cycle before the failure branch.
RESUME_S=0
RESUME_OUT=$(bash "$HERE/coord-log.sh" evidence --session "$SESSION" --state wait --where 'event=resume'); rc=$?
case $rc in
    0) TS=$(printf '%s' "$RESUME_OUT" | jq -r '.timestamp // empty'); [ -n "$TS" ] && RESUME_S=$(lib_epoch "$TS") ;;
    1) ;;
    *) lib_die2 "cannot read the session log's evidence" ;;
esac

FIRST= SECOND=
: > "$T/detail.jsonl"
N=$(jq length "$T/holdings.json")
i=0
while [ "$i" -lt "$N" ]; do
    ROW=$(jq -c --argjson i "$i" '.[$i]' "$T/holdings.json")
    i=$((i + 1))
    W=$(printf '%s' "$ROW" | jq -r .worker)
    [[ $W =~ $RE_TOPIC ]] || continue
    # A merged row (lib_row_merged) waits for its worker's teardown: its
    # silence is expected until the teardown removes the row, not a sign of
    # a stalled worker.
    lib_row_merged "$ROW" && continue
    PAUSED=$(jq -r --arg u "$(printf '%s' "$ROW" | jq -r .unit)" '.covers[$u] // empty' "$T/pauses.json")
    if [ -n "$PAUSED" ]; then
        jq -nc --arg w "$W" --arg p "$PAUSED" '{worker: $w, silent: false, paused: $p}' >> "$T/detail.jsonl"
        continue
    fi
    LAST=$START_S
    for S in "$(latest_evidence wait unit "$W")" "$(latest_evidence dispatch topic "$W")"; do
        [ -n "$S" ] && [ "$S" -gt "$LAST" ] && LAST=$S
    done
    # A read inside the command substitutions can't exit this script; it
    # leaves a mark instead, and a failed read is a read failure, not silence.
    [ -e "$T/read-failed" ] && lib_die2 "cannot read the session log's evidence"
    if lib_pr_link "$(printf '%s' "$ROW" | jq -r '.pull_request // ""')"; then
        H=$(gh pr view "$LINK_NUM" --repo "$LINK_REPO" --json headRefOid --jq .headRefOid 2> "$T/pr.err" < /dev/null) \
            || lib_die2 "cannot read $LINK_REPO#$LINK_NUM: $(lib_scrub < "$T/pr.err")"
        [[ $H =~ $RE_SHA ]] || lib_die2 "$LINK_REPO#$LINK_NUM has no usable head"
        D=$(gh api --method GET "repos/$LINK_REPO/commits/$H" --jq .commit.committer.date 2> "$T/c.err" < /dev/null) \
            || lib_die2 "cannot read commit $H: $(lib_scrub < "$T/c.err")"
        S=$(lib_epoch "$D") || lib_die2 "commit $H has no usable date"
        [ "$S" -gt "$LAST" ] && LAST=$S
    fi
    # Earlier silent checks since the last activity, and the latest of them.
    EARLIER=0 LATEST_CHECK=$LAST
    while IFS='	' read -r S WORD TOPICS; do
        [ -n "$S" ] || continue
        [ "$S" -gt "$LAST" ] || continue
        [ "$S" -gt "$RESUME_S" ] || continue
        case " $TOPICS " in *" $W "*) ;; *) continue ;; esac
        EARLIER=$((EARLIER + 1))
        [ "$S" -gt "$LATEST_CHECK" ] && LATEST_CHECK=$S
    done < "$T/sweeps.tsv"
    SILENT=false
    if [ $((NOW_S - LATEST_CHECK)) -ge "$QUIET_SECONDS" ]; then
        SILENT=true
        if [ "$EARLIER" -gt 0 ]; then SECOND="$SECOND $W"; else FIRST="$FIRST $W"; fi
    fi
    jq -nc --arg w "$W" --argjson l "$LAST" --argjson s "$SILENT" --argjson e "$EARLIER" \
        '{worker: $w, last_activity: ($l | todate), silent: $s, earlier_silent_checks: $e, paused: null}' >> "$T/detail.jsonl"
done
jq -s -c --arg now "$NOW" '{now: $now, holdings: .}' "$T/detail.jsonl" > "$T/quiet.json" || lib_die2 "jq failed"

if [ -n "$SECOND" ]; then lib_emit quiet_check "second-silence${SECOND}" coord/quiet.json "$T/quiet.json"; fi
if [ -n "$FIRST" ]; then lib_emit quiet_check "first-silence${FIRST}" coord/quiet.json "$T/quiet.json"; fi
lib_emit quiet_check quiet-none coord/quiet.json "$T/quiet.json"
