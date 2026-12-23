#!/usr/bin/env bash
# reconcile-pass.sh -- the reconcile_pass state's action: one bounded pass of
# the full reconcile, printing exactly one line for the engine to capture.
#
# koto runs this on entry to reconcile_pass and on every later tick without
# evidence. Each pass advances a work file scoped to the state's current
# visit: it reads the record once per visit (reconcile-read.sh), then runs the
# re-checks (reconcile-check.sh), at most four at once, launching none after
# 20 seconds and giving each a deadline clipped to the time left before the
# 24-second mark, which leaves the report and its seal the rest of koto's
# 30-second cap. Inventories hold at most two of the four slots at once. A
# re-check still running at the end of its budget is stopped and read again in
# a later pass; one stopped with its whole budget, not a clipped one, in two
# passes is stored as timed out, not verified, so a re-check that never fits
# can't hold the visit pending forever. The record read gets the same window: the time left before
# the 24-second mark, at least 2 s. A read that ends at or past the 20-second
# cutoff ends the pass pending, with nothing left to re-check if need be, and
# the next pass seals without reading the record again. When every re-check
# is done it builds the report (reconcile-report.sh), writes it to context,
# and prints the sealed line.
#
# Output, one line on stdout (every child's stdout goes to stderr):
#   pending:<seq>:<n>:<sha256 of the work file>   n re-checks left (0 after a
#                                                 late record read); tick again
#   blocked:<case>                                 none | unreadable
#   reconciled <sha256 of report.json> sealed:<seq>:<sha256>
# The last is sealed with the record feature's coord-log.sh for this state's
# visit <seq>. The state's gates hold the workflow until it appears and the
# stored report matches it. Exit 0 for all three; any other exit is an action
# failure, which koto reports without evaluating the gates.
#
# Context keys written (all under reconcile/): progress (while pending),
# refusal (when blocked), report.json, report.md, reasoning.md (when the
# predecessor left reasoning). A pass leaves progress only when it ends
# pending and refusal only when it ends blocked; a new visit removes the rest.
#
# koto's cost is per call, and on its cloud backend a context call takes
# seconds against the 30-second cap on this action (shirabe#844). So the pass
# lists its reconcile/ keys once, removes only a key that is there, and makes
# no other context call it can do without: a tick of a pending visit makes
# two, the sealing tick five at most. reconcile-pass_test.sh pins the counts.
#
# One re-check is not the record's: the misbehavior findings open in the
# scope's repository, `misbehavior.sh read --open --repo <repo>`, launched
# like the others under its budget. Its lines go into the facts as
# `findings`, which the report carries graded measured; a read that fails is
# reported under "Not verified", never as none open.
#
# The pass writes the record in four cases only. A holding left `dispatching`
# whose worker the listing finds (and whose leg, when it has one, is bound or
# resolved) is rewritten `dispatched` by reconcile-settle.sh. A dispatched
# holding whose leg's request this host's store doesn't hold (the run was
# imported here) gets its leg an end from reconcile-legs.sh: re-legged when
# the worker's session came along unbound, else moved to the message path
# (PRD R15). A Run `successor` row the record read finds `dispatching` or
# `dispatched` is settled by `reconcile-settle.sh --successor`, under the
# run's successor lock (.niwa/dispatch-briefs/.successor.<run>.lock, the one
# dispatch-worker.sh --successor takes, never taken over when held), with
# dispatch-worker.sh's own rule (dispatch-common.sh dc_successor_settle).
# Each of those three is launched like a re-check once the facts it needs
# are in, one write at a time and only when its whole budget fits; a pending
# row never makes the pass blocked, and a settle that fails is reported
# under "Not verified". The report's `Successor pending:` line, built with
# dc_successor_pending_msg, names a row still pending after the pass and
# what to run. And once per visit, before the record read, reconcile-owe.sh
# owes the verdict of every milestone a roadmap/v4 roadmap reads Completed
# that the record doesn't owe yet (a verdict-owed Work row through
# roadmap-status.sh --owe-completed; nothing on v1 to v3 or at discipline
# scope), so a run taking up such a roadmap offers those verdicts at its
# first pick (docs/designs/DESIGN-completed-verified-states.md, Decision 3).
# It runs first, with the whole pass ahead of it, so it is never cut short by
# the pass's own clock; the record read then gets what is left. Every write is
# reported under "Changed since then".
# A deferral's carry is judged against the chain start (coord-log.sh
# chain-start), so a restart or a takeover doesn't re-decide what the run it
# replaced carried. The walk to it reads every run before this one, and at
# the end of a long chain it alone took longer than koto's 30 seconds, so a
# pass killed in it never recorded anything (shirabe#1548). So the record
# read doesn't walk. A carry dated at or after the run start is never before
# the chain start, so when no deferral carries a time before the run start
# the run start is stored as the chain start and nothing is walked. Otherwise
# the work file keeps the earliest such carry's minute as the walk's bound
# and a null chain start, and each pass then takes one step of the walk in
# the time left before the 24-second mark (coord-log.sh's --back-to,
# --deadline and --from), saving its cursor or, once it ends, the start it
# reached. No deferral re-check starts before then, and the visit stays
# pending until they are done. The sealed report keeps what the walk found,
# chain: {start, back_to}, back_to the minute the start holds for, or null
# when the start is the run start and nothing was walked, so dispatch_check,
# which a run reaches only after this state seals, can take the start from
# the report instead of walking again (deferral-check.sh).
#
# The work file, <session-dir>/coordinate-reconcile/visit.json, is trusted
# only when its sha256 is the one this state's last engine-logged output
# named; otherwise (edited, or left by a killed pass) the visit's reads start
# again. A worker not found in the listing is read again no sooner than 30
# seconds after the first read: in the same pass when that fits before the
# 20-second cutoff, otherwise in a later pass. A teardown is confirmed only by
# two listing reads 30 seconds apart.
#
# Usage:
#   reconcile-pass.sh --session S --session-dir D
# Tests call
#   reconcile-pass.sh --test-entry --clock-file F --session S --session-dir D
# which takes the time from F (epoch seconds), where a wait adds to F instead
# of sleeping. The template never passes it.
#
# Like every check, the pass runs in the environment of the `koto next` call
# that triggered it (koto#261; see MAINTAINING.md's Known Limitations).
#
# Requires: bash 3.2+, jq, gh, git, koto, niwa, pkill, and a sha256 tool.
set -uo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
CLOCK_FILE="" TEST_ENTRY=0
[ "${1-}" = --test-entry ] && { shift; TEST_ENTRY=1; }

PROG=reconcile-pass
# The bash running this script runs every script it starts.
RUNBASH=("$BASH")
# shellcheck source=reconcile-deps.sh
. "$HERE/reconcile-deps.sh"

# Only the final line reaches stdout.
exec 3>&1 1>&2

STATE=reconcile_pass
CUTOFF=20
READS_END=24
# The owed verdicts' deadline (reconcile-owe.sh: a roadmap read, a record read
# and, when a row is owed, a record write). It runs first in a visit, so the
# whole of it fits under koto's 30-second limit; the record read after it gets
# what is left before READS_END, at least 2 s, and a read that ends late only
# leaves the pass pending. 16 s matches what a settle may take (its natural
# budget of 20 s, less the reads it makes that this doesn't).
OWE_BUDGET=16
PARALLEL=4
# Of the PARALLEL slots, inventories hold at most this many at once.
INV_PARALLEL=2
# A re-check stopped at its whole budget in this many passes is stored as
# timed out, not verified.
TRIES=2

SESSION="" SDIR=""
while [ $# -gt 0 ]; do
    [ $# -ge 2 ] || { echo "reconcile-pass: usage" >&2; exit 64; }
    case "$1" in
        --session) SESSION=$2 ;;
        --session-dir) SDIR=$2 ;;
        --clock-file) [ "$TEST_ENTRY" = 1 ] || { echo "reconcile-pass: --clock-file is for the test entry only" >&2; exit 64; }; CLOCK_FILE=$2 ;;
        *) echo "reconcile-pass: usage" >&2; exit 64 ;;
    esac
    shift 2
done
[[ $SESSION =~ ^[A-Za-z][A-Za-z0-9._-]*$ ]] || { echo "reconcile-pass: invalid session name" >&2; exit 64; }
[ -d "$SDIR" ] && [ "$(basename "$SDIR")" = "$SESSION" ] || { echo "reconcile-pass: the session directory does not name this session" >&2; exit 64; }

# The test entry's clock file is shared with the test's stand-in re-checks,
# which advance it while this pass reads it. Both sides write it whole (a
# temp file of the writer's own, renamed into place), and a read that still
# comes back empty is retried rather than taken for a time: an empty `t`
# reaches jq as `--argjson t ""`. `now` runs in `$(...)`, where `die` ends only
# the subshell, so every caller takes it in a plain assignment that exits on
# its status, never inside arithmetic, where a failed read turns into a
# wrong number instead.
now() {
    [ -n "$CLOCK_FILE" ] || { date +%s; return; }
    local v i=0
    while :; do
        v=$(cat "$CLOCK_FILE" 2>/dev/null)
        [ -n "$v" ] && { printf '%s\n' "$v"; return; }
        i=$((i + 1)); [ "$i" -ge 50 ] && die "the test clock $CLOCK_FILE read empty"
        sleep 0.02
    done
}
# Under the test entry the wait advances the clock without the stand-ins'
# lock: its one caller waits only when no re-check is running, so nothing
# else writes the clock meanwhile.
wait_secs() {
    if [ -n "$CLOCK_FILE" ]; then
        local c tmp
        c=$(now) || exit 1
        tmp=$(mktemp "$CLOCK_FILE.XXXXXX") || die "can't write the test clock"
        echo $(( c + $1 )) > "$tmp" && mv "$tmp" "$CLOCK_FILE" || die "can't write the test clock"
    else sleep "$1"; fi
}
iso() { date -u +%Y-%m-%dT%H:%M:%SZ; }
say() { printf '%s\n' "$1" >&3; exit 0; }
die() { echo "reconcile-pass: $1" >&2; exit 1; }

# HAVE: the reconcile/ keys the session holds, space-separated with a space at
# each end, from the one listing a pass makes and kept current by the pass's
# own adds and removes.
HAVE=" "
list_keys() {
    local out names
    out=$(koto context list "$SESSION" --prefix reconcile/ < /dev/null) || die "koto context list failed"
    names=$(jq -r '.[]' <<< "$out") || die "koto context list printed no JSON array"
    HAVE=" $(printf '%s ' $names)"
}
has_key() { case "$HAVE" in *" $1 "*) return 0 ;; esac; return 1; }
ctx_put() {
    koto context add "$SESSION" "$1" --from-file "$2" >/dev/null || die "koto context add $1 failed"
    has_key "$1" || HAVE="$HAVE$1 "
}
ctx_rm() {
    has_key "$1" || return 0
    koto context remove "$SESSION" "$1" >/dev/null || die "koto context remove $1 failed"
    HAVE=${HAVE/ $1 / }
}
ctx_rm_all() { local k; for k in progress refusal report.json report.md reasoning.md; do ctx_rm "reconcile/$k"; done; }

T0=$(now) || exit 1
W="$SDIR/coordinate-reconcile"
WORK="$W/visit.json"
mkdir -p "$W" || die "can't create the work directory"
T=$(mktemp -d "${TMPDIR:-/tmp}/reconcile-pass.XXXXXX") || die "no temp directory"
trap 'rm -rf "$T"' EXIT
# Before the first read, in this shell: command substitutions inherit the
# FIFO, where one opened inside a `$(...)` would be opened again by every
# read. If it can't be opened, every read returns 125 and reads as failed.
rd_idle "$T"
# This pass's reads and deferral rows: its own directory, gone when it ends.
R="$T/reads"
mkdir -p "$R" || die "can't create the reads directory"
# One record read for the pass: reconcile-read.sh's read, and the holding rows
# the settle and the legs classification read (state-holding.sh --read), all
# take it from here; a write drops it (shirabe#1095). It is of the seven
# sections reconcile-read.sh builds its view from, which hold every holding
# row those reads need, the Run `successor` row (shirabe#1315), and the
# Standing answers and owed-answer Work rows (shirabe#2306); a settle's write
# reads the whole record.
rs_once_begin "$T/once" "holdings deferrals side_effects decisions run standing work" || die "can't create the record read's directory"

list_keys
# A refusal belongs to the pass that wrote it; progress stays until this pass
# says pending again (rewriting it), seals or blocks.
ctx_rm reconcile/refusal

# The visit: the sequence number of the latest entry into this state.
PROBE=$("${RUNBASH[@]}" "$RD_COORD_LOG" seal --session "$SESSION" --state "$STATE" --token visit) \
    || die "the session log has no entry into $STATE"
[[ $PROBE =~ ^visit\ sealed:([0-9]+): ]] || die "unreadable seal from coord-log.sh"
VISIT=${BASH_REMATCH[1]}

# discard -- drop the work file and every reconcile/ key.
discard() { rm -rf "$WORK" "$W/report.json" "$W/report.md" "$W/reasoning.md" "$W/reads" "$W"/d*.row.json; WJ=""; ctx_rm_all; }

# The work document, held in memory for the whole pass. It is read from the
# file once, after its hash is checked against the last logged pass, and the
# file is only ever written after that, so an edit made while a pass runs is
# overwritten rather than trusted.
WJ=""
# save JSON -- keep JSON as the work document and replace the file atomically.
# Callers build JSON in `$(jq ...)` and check jq's status before calling this:
# `save "$(jq ...)"` would lose it and store jq's empty output as the work
# file. An empty document is refused here as well.
save() {
    [ -n "$1" ] || die "refusing to write an empty work file"
    WJ=$1; printf '%s\n' "$WJ" > "$WORK.tmp" && mv "$WORK.tmp" "$WORK" || die "can't write the work file"
}
wj() { printf '%s\n' "$WJ" | jq "$@"; }

if [ -f "$WORK" ]; then
    WJ=$(cat "$WORK")
    WSHA=$(printf '%s\n' "$WJ" | rd_sha256)
    LAST=$("${RUNBASH[@]}" "$RD_COORD_LOG" capture --session "$SESSION" --name RECONCILE_SEAL 2>/dev/null) || LAST=""
    WV=$(wj -r '.visit // empty' 2>/dev/null)
    if [ "$WV" != "$VISIT" ]; then
        discard
    elif [[ $LAST =~ ^reconciled\ ([0-9a-f]{64})\ sealed:([0-9]+): ]] && [ "${BASH_REMATCH[2]}" = "$VISIT" ] \
         && [ -f "$W/report.json" ] && [ "$(rd_sha256 < "$W/report.json")" = "${BASH_REMATCH[1]}" ] \
         && [ "$(wj -r '.done // false')" = true ]; then
        # This visit is already sealed: put the sealed report back (the keys
        # may have been removed) and say the same line again.
        ctx_put reconcile/report.json "$W/report.json"
        ctx_put reconcile/report.md "$W/report.md"
        [ -f "$W/reasoning.md" ] && ctx_put reconcile/reasoning.md "$W/reasoning.md"
        ctx_rm reconcile/progress
        say "$LAST"
    elif ! [[ $LAST =~ ^pending:$VISIT:[0-9]+:([0-9a-f]{64})$ ]] || [ "${BASH_REMATCH[1]}" != "$WSHA" ]; then
        # Edited since the last logged pass, or left by a pass that never
        # finished: its reads aren't trusted.
        discard
    fi
else
    discard
fi

# The record, once per visit. The read gets the time left before the
# 24-second mark, at least 2 s, measured on the pass's own clock; its
# per-read deadlines get the same budget. A read that ends at or past the
# 20-second cutoff ends the pass pending (READ_LATE), so the report and its
# seal happen on the next tick, inside that tick's own 30 seconds.
READ_LATE=0
if [ -z "$WJ" ]; then
    rm -f "$W/reasoning.md"
    # The owed verdicts, the visit's first step: its one fact, a not
    # verified one when it ran past its deadline or printed nothing readable.
    OWE=$(rd_deadline "$OWE_BUDGET" "${RUNBASH[@]}" "$HERE/reconcile-owe.sh" --session "$SESSION" 2> "$T/owe.err" 3>&-)
    ORC=$?
    if [ "$ORC" != 0 ] || ! OWE=$(jq -cen 'input | select((.kind == "owe") and (.status | type) == "string")' <<< "$OWE" 2>/dev/null); then
        if [ "$ORC" = 124 ]; then WHY="still running at the end of its ${OWE_BUDGET} s budget"
        else WHY="it printed nothing readable (exit $ORC)"; fi
        OWE=$(jq -nc --arg r "$WHY" '{kind: "owe", status: "not_verified", reason: $r}') || die "the owed verdicts could not be stored"
    fi
    tr=$(now) || exit 1
    RB=$((READS_END - (tr - T0)))
    [ "$RB" -lt 2 ] && RB=2
    echo "reconcile-pass: record read with ${RB}s" >&2
    REC=$(rd_deadline "$RB" env RECONCILE_READ_DEADLINE="$RB" "${RUNBASH[@]}" "$HERE/reconcile-read.sh" --session "$SESSION" --reasoning-out "$W/reasoning.md" 2> "$T/read.err" 3>&-)
    RC=$?
    if [ "$RC" -ne 0 ]; then
        case "$RC" in
            3) CASE=none ;;
            *) CASE=unreadable ;;
        esac
        REASON=$(printf '%s' "$REC" | jq -r '.reason // empty' 2>/dev/null)
        if [ "$RC" = 124 ]; then
            # The reader names each part before it reads it; the last one
            # named is where the time ran out.
            PART=$(sed -n 's/^reconcile-read: reading \(.*\)$/\1/p' "$T/read.err" | tail -n 1 | tr -d '\000-\037' | cut -c1-80)
            REASON="reading the record timed out after ${RB} s"
            [ -n "$PART" ] && REASON="$REASON, while reading $PART"
        fi
        [ -n "$REASON" ] || REASON="the record could not be read"
        printf 'case: %s\nreason: %s\n' "$CASE" "$REASON" > "$T/refusal"
        ctx_put reconcile/refusal "$T/refusal"
        ctx_rm reconcile/progress
        say "blocked:$CASE"
    fi
    RUN_START=$("${RUNBASH[@]}" "$RD_COORD_LOG" run-start --session "$SESSION") || die "the run's start can't be read"
    # A deferral carried by a run this one restarted counts as disposed, so
    # a carry is judged against the chain start. Only a carry dated before
    # the run start can be before it; with none, the run start serves for
    # every row of this record and nothing is walked. Otherwise the chain
    # start is left null, and the walk below finds it, bounded by the
    # earliest such carry's minute (state-read.sh's rs_carry_bound, the bound
    # deferral-check.sh puts on its own walk).
    BOUND=$(printf '%s' "$REC" | jq -c '[(.deferrals // [])[] | .row]' | rs_carry_bound "${RUN_START:0:16}") \
        || die "the record's deferrals can't be read"
    # Where the scripts sit relative to the repository being worked on.
    PR_ROOT=$(cd "$HERE/../../.." && pwd -P)
    TOP=$(rd_git rev-parse --show-toplevel 2>/dev/null) && TOP=$(cd "$TOP" && pwd -P) || TOP=""
    PLACE=null
    if [ -n "$TOP" ]; then
        case "$PR_ROOT/" in "$TOP"/*) PLACE='"inside"' ;; *) PLACE='"outside"' ;; esac
    fi
    # The record goes to jq from a file, not argv: a long-lived record outgrows
    # the 128 KiB one argument may hold on Linux (shirabe#2042).
    printf '%s' "$REC" > "$T/rec.json" || die "the record could not be stored"
    NEW=$(jq -c -n --slurpfile recs "$T/rec.json" --arg v "$VISIT" --arg rs "$RUN_START" --arg b "$BOUND" --argjson place "$PLACE" --argjson owe "$OWE" \
        '$recs[0] as $rec | {visit: $v, record: $rec, run_start: $rs, chain_start: (if $b == "" then $rs else null end),
          plugin_root: $place, facts: {}, owe: $owe, done: false}
         + (if $b == "" then {} else {chain_back_to: $b, chain_cursor: null} end)') \
        || die "the record could not be stored"
    save "$NEW"
    te=$(now) || exit 1
    [ $((te - T0)) -ge "$CUTOFF" ] && READ_LATE=1
fi

# The chain start, while it is unknown: one step of the walk per pass, in the
# time left before the 24-second mark, with coord-log.sh's own deadline a few
# seconds under that so the step ends on its own and leaves a cursor the
# next pass resumes from. The walk goes back no further than the bound the
# record read set (--back-to). Under coord-log.sh's precondition for that
# bound, that no run in the chain started before the run it continues, for
# every carry in this record, all dated at or after the bound, being before
# the start the walk prints is being before the chain start. A step cut at
# the hard deadline changes nothing, and the next pass takes the same step
# again; the record read stays saved either way.
CHAIN_KNOWN=1
if [ "$(wj -r '.chain_start == null')" = true ]; then
    CHAIN_KNOWN=0
    tw=$(now) || exit 1
    CB=$((READS_END - (tw - T0)))
    if [ "$CB" -ge 2 ]; then
        SOFT=$((CB - 3)); [ "$SOFT" -lt 0 ] && SOFT=0
        # The record read set the bound beside the null start, in the work
        # file whose hash this pass checked.
        BACK=$(wj -r '.chain_back_to // empty')
        CURSOR=$(wj -r '.chain_cursor // empty')
        WALK=(chain-start --session "$SESSION" --back-to "${BACK}Z" --deadline "$SOFT")
        [ -n "$CURSOR" ] && WALK+=(--from "$CURSOR")
        echo "reconcile-pass: chain walk to $BACK with ${CB}s${CURSOR:+, resumed}" >&2
        OUT=$(rd_deadline "$CB" "${RUNBASH[@]}" "$RD_COORD_LOG" "${WALK[@]}" 3>&-)
        WRC=$?
        case "$WRC" in
            0)
                case "$OUT" in '' | *$'\n'*) die "the run's chain start can't be read" ;; esac
                NEW=$(wj -c --arg cs "$OUT" '.chain_start = $cs | .chain_cursor = null') || die "the chain start could not be stored"
                save "$NEW"
                CHAIN_KNOWN=1
                ;;
            3)
                # The cursor is kept as printed; coord-log.sh checks it when
                # the next step hands it back.
                case "$OUT" in "partial "?*) ;; *) die "the chain walk stopped without a cursor" ;; esac
                NEW=$(wj -c --arg c "${OUT#partial }" '.chain_cursor = $c') || die "the chain walk's cursor could not be stored"
                save "$NEW"
                ;;
            124) ;;
            *) die "the run's chain start can't be read" ;;
        esac
    fi
fi

# plan NOW -- the re-checks not yet done, one JSON object per line:
# {id, sub, args, natural, due}. natural is the read's own deadline; a read
# with due later than NOW waits.
plan() {
    wj -c --argjson now "$1" --arg w "$R" --arg session "$SESSION" '
        . as $work | .facts as $f | .record as $rec
        | def okf($id): (($f[$id].status // "") == "ok");
          def prnum: [(. // "") | capture("^\\[#(?<n>[0-9]+)\\]") | .n][0];
          def target: [(. // "") | capture("^(?:(?<r>[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+))?#(?<n>[0-9]+)$")][0];
          # A link names the repository its pull request is in; the reads of
          # the pull request, its board, branch and files go there, and to
          # the repo of the holding only when the link names none (shirabe#1581).
          def prrepo: [(. // "") | capture("^\\[#[0-9]+\\]\\(https://github\\.com/(?<r>[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/[0-9]+\\)$") | .r][0];
          def pr_repo: (.pull_request | prrepo) // .repo;
          # The repository of a target that names none: the one repository
          # whose pull request #n a holding links; on a collision, the
          # repository of the scope when it is one of them, else none.
          def holding_repo($n): [$rec.holdings[].row | select((.pull_request | prnum) == $n) | pr_repo] | unique
            | if length == 1 then .[0] elif index($rec.scope.repo) != null then $rec.scope.repo else null end;
          def holds_pr($repo; $n): any($rec.holdings[].row; (.pull_request | prnum) == $n and pr_repo == $repo);
        [ ($rec.holdings | to_entries[] | .key as $i | .value.row as $h | "h\($i)" as $p
            | ($h.pull_request | prnum) as $n | ($h | pr_repo) as $pr_repo
            | (if $n != null then
                 {id: "\($p).pr", sub: "pr", args: ["--repo", $pr_repo, "--number", $n], natural: 8},
                 (if ($h.verified_head // "") != "" and okf("\($p).pr") then
                    {id: "\($p).board.v", sub: "board", args: ["--repo", $pr_repo, "--sha", $h.verified_head, "--base", ($f["\($p).pr"].base // "")], natural: 26}
                  else empty end),
                 (if okf("\($p).pr") and $f["\($p).pr"].state == "OPEN" and ($f["\($p).pr"].head // "") != ""
                     and $f["\($p).pr"].head != ($h.verified_head // "") then
                    {id: "\($p).board.l", sub: "board", args: ["--repo", $pr_repo, "--sha", $f["\($p).pr"].head, "--base", ($f["\($p).pr"].base // "")], natural: 26}
                  else empty end),
                 (if ($h.branch // "") != "" then {id: "\($p).branch", sub: "branch", args: ["--repo", $pr_repo, "--branch", $h.branch], natural: 8} else empty end),
                 (if (($h.phase // "") == "scoping-ahead" or ($h.phase // "") == "scoping") then {id: "\($p).files", sub: "files", args: ["--repo", $pr_repo, "--number", $n], natural: 8} else empty end)
               else
                 (if ($h.branch // "") != "" then {id: "\($p).appeared", sub: "appeared", args: ["--repo", $h.repo, "--branch", $h.branch], natural: 8} else empty end),
                 (if ($h.worker // "") != "" then
                    {id: "\($p).host1", sub: "host", args: ["--topic", $h.worker], natural: 8},
                    (if okf("\($p).host1") and $f["\($p).host1"].state == "missed" then
                       {id: "\($p).host2", sub: "host", args: ["--topic", $h.worker], natural: 8, due: ($f["\($p).host1"].t + 30)}
                     else empty end),
                    ([$f["\($p).host1"], $f["\($p).host2"]] | map(select(. != null and .status == "ok" and .state == "found")) | .[0]) as $found
                    | (if $found != null then {id: "\($p).inv", sub: "inventory", args: ["--path", $found.path], natural: 20} else empty end),
                      # A row left dispatching with its worker live (and its
                      # leg, when it has one, bound or resolved) is settled.
                      (if $found != null and ($h.dispatch_status // "") == "dispatching"
                          and ((($h.return_path // "") | startswith("leg ") | not)
                               or (okf("\($p).leg") and ($f["\($p).leg"].disposition | IN("bound", "resolved")))) then
                         {id: "\($p).settle", sub: "settle", args: ["--session", $session, "--topic", $h.worker, "--return-path", ($h.return_path // "")], natural: 20}
                       else empty end)
                  else empty end)
               end),
              (if (($h.return_path // "") | startswith("leg ")) then {id: "\($p).leg", sub: "leg", args: ["--return-path", $h.return_path], natural: 8} else empty end),
              # A dispatched holding whose leg the request store of this host
              # does not hold (the run was imported here) gets its leg an end:
              # re-legged, or moved to the message path (reconcile-legs.sh).
              (if ($h.dispatch_status // "") == "dispatched" and (($h.return_path // "") | startswith("leg "))
                  and ($f["\($p).leg"].status // "") == "not_verified"
                  and ($f["\($p).leg"].reason // "") == "request not found on this host" then
                 {id: "\($p).legs", sub: "legs", args: ["--session", $session, "--topic", $h.worker, "--return-path", $h.return_path], natural: 20}
               else empty end)),
          # A Run successor row still pending is settled against the listing,
          # one of the pass'"'"'s writes (reconcile-settle.sh --successor).
          ((($rec.successor // "") | tostring | split(" ")[0]) as $ss
            | if $ss == "dispatching" or $ss == "dispatched" then
                {id: "succ", sub: "successor", args: ["--successor", "--session", $session], natural: 20}
              else empty end),
          ($rec.side_effects | to_entries[] | .key as $j | .value.row as $s | "s\($j)" as $p
            | ($s.target | target) as $t
            | (($s.action // "") | ascii_downcase) as $a
            | (if $t == null then empty
               else ($t.r // holding_repo($t.n) // $rec.scope.repo) as $repo
               | if $a == "merge" then {id: $p, sub: "merge", args: ["--repo", $repo, "--number", $t.n, "--verified-head", ($s.verified_head // "")], natural: 20}
                 elif $a == "close" then {id: $p, sub: "close", args: ["--repo", $repo, "--kind", (if holds_pr($repo; $t.n) then "pr" else "issue" end), "--number", $t.n], natural: 8}
                 else empty end
               end),
              (if $a == "teardown" then
                 {id: $p, sub: "teardown", args: ["--topic", ($s.target // "")], natural: 8},
                 (if ($f[$p].verdict // "") == "confirmed" then {id: "\($p).2", sub: "teardown", args: ["--topic", ($s.target // "")], natural: 8, due: ($f[$p].t + 30)} else empty end)
               else empty end)),
          ($rec.deferrals | to_entries[] | "d\(.key)" as $p
            | {id: $p, sub: "deferral", args: ["--repo", $rec.scope.repo, "--row-file", "\($w)/\($p).row.json", "--run-start", $work.run_start, "--chain-start", $work.chain_start], natural: 8}),
          # koto'"'"'s view of each owner question the record cites: a Decisions
          # entry raised as a question, and a standing answer not owed
          # (shirabe#2306). One bounded history read each. An entry escalated
          # to a person also reads, while its question is open, the wording
          # koto keeps for it (reconcile-check.sh escalated, shirabe#2333):
          # two reads in turn, so twice the budget, each under half of it.
          (($rec.decisions // []) | to_entries[] | select((.value.identity // null) != null)
            | if (.value.target // "") == "a person" then
                {id: "q\(.key)", sub: "escalated", args: ["--identity", .value.identity], natural: 16}
              else {id: "q\(.key)", sub: "question", args: ["--identity", .value.identity], natural: 8} end),
          (($rec.answers // []) | to_entries[] | select(.value.owed != true)
            | {id: "a\(.key)", sub: "question", args: ["--identity", .value.identity], natural: 8}),
          # An owner answer koto has not recorded is retried, one of the
          # pass'"'"'s writes (owed-answer.sh --retry), by the session holding it.
          (($rec.owed_answers // []) | to_entries[]
            | {id: "o\(.key)", sub: "owed",
               args: ["--session", $session, "--retry", "--identity", .value.identity, "--holder", .value.row.who,
                      "--json", "--read-deadline", "4", "--retry-deadline", "10"], natural: 20}),
          # The misbehavior findings open in the scope'"'"'s repository: one
          # bounded read of its issues (misbehavior.sh read --open).
          (($rec.scope.repo // "") | strings | select(test("^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$"))
            | {id: "fo", sub: "findings", args: ["--repo", .], natural: 20})
        ]
        | map(select($f[.id] == null) | .due = (.due // 0))[]'
}

# The launch loop. Per running read: its id, pid, the time it is stopped at,
# whether its budget was clipped below its natural one, its sub and budget.
RUN_IDS=() RUN_PIDS=() RUN_END=() RUN_CLIPPED=() RUN_SUB=() RUN_BUDGET=()

# stopped I -- the pass stopped running read I at its budget. A read stopped
# with its budget clipped is read again in a later pass, which may give it its
# whole budget. One stopped with its whole budget counts a try in the work
# file; at the TRIES-th it is stored as not verified, so a read that never
# fits its budget can't hold the visit pending forever (shirabe#1166). Each
# stop is named on stderr as it happens, so a tick that koto kills later still
# shows which re-check was slow (shirabe#1548).
stopped() {
    local i=$1 id=${RUN_IDS[$1]} n t new
    local what="reconcile-pass: stopped $id (${RUN_SUB[$i]}) at its ${RUN_BUDGET[$i]}s budget"
    if [ "${RUN_CLIPPED[$i]}" = 1 ]; then
        echo "$what, clipped: read again in a later pass" >&2
        return 0
    fi
    n=$(wj -r --arg id "$id" '(.tries[$id] // 0) + 1') || die "the tries for $id could not be read"
    if [ "$n" -lt "$TRIES" ]; then
        echo "$what: try $n of $TRIES" >&2
        new=$(wj -c --arg id "$id" --argjson n "$n" '.tries[$id] = $n') || die "the tries for $id could not be written"
    else
        echo "$what: try $n of $TRIES, stored as timed out" >&2
        t=$(now) || exit 1
        new=$(wj -c --arg id "$id" --arg sub "${RUN_SUB[$i]}" --arg b "${RUN_BUDGET[$i]}" --argjson n "$n" --argjson t "$t" '
            .tries[$id] = $n
            | .facts[$id] = ({kind: $sub, status: "not_verified",
                              reason: ("timed out: still running at the end of its " + $b + " s budget in " + ($n | tostring) + " passes"),
                              t: $t}
                             + (if $sub == "inventory" then {taken: false} else {} end))') \
            || die "the fact for $id could not be written"
    fi
    save "$new"
}

# collect -- fold every finished read into the work file.
collect() {
    local i id keep_ids=() keep_pids=() keep_end=() keep_clip=() keep_sub=() keep_budget=() fact clipped t new why
    i=0
    while [ "$i" -lt "${#RUN_IDS[@]}" ]; do
        id=${RUN_IDS[$i]}
        t=$(now) || exit 1
        # A result counts only once its own read has ended.
        if [ -f "$R/$id.rc" ] && ! kill -0 "${RUN_PIDS[$i]}" 2>/dev/null; then
            fact=$(jq -c '.' "$R/$id.out" 2>/dev/null | head -1)
            clipped=${RUN_CLIPPED[$i]}
            if [ -z "$fact" ] || ! printf '%s' "$fact" | jq -e '(.kind | type) == "string" and (.status | type) == "string"' >/dev/null 2>&1; then
                # Say how it ended, so the report names what couldn't be read
                # rather than only that nothing came back: its exit code and
                # the last line it wrote to stderr (launch always creates the
                # .err file), token-shaped text redacted by state-common.sh's
                # lib_redact rule, copied since this pass doesn't source it.
                why=$(tail -n 1 "$R/$id.err" | tr -d '\r' \
                    | sed -E 's/(gh[pousr]_[A-Za-z0-9_]{6,}|github_pat_[A-Za-z0-9_]{6,})/[redacted]/g' \
                    | tr -d '\000-\010\013\014\016-\037' | cut -c1-200)
                fact=$(jq -nc --arg rc "$(cat "$R/$id.rc")" --arg why "$why" \
                    '{kind: "unknown", status: "not_verified",
                      reason: ("the re-check printed nothing readable (exit " + $rc + (if $why == "" then "" else ": " + $why end) + ")")}')
            fi
            if [ "$clipped" = 1 ] && printf '%s' "$fact" | jq -e '.status != "ok" and ((.reason // "") | test("timed out"))' >/dev/null 2>&1; then
                :   # cut short by this pass's budget, not by its own deadline: read again next pass
            else
                new=$(wj -c --arg id "$id" --argjson f "$fact" --argjson t "$t" '.facts[$id] = ($f + {t: $t})') \
                    || die "the fact for $id could not be written"
                save "$new"
            fi
            rm -f "$R/$id".*
        elif [ "$t" -ge "${RUN_END[$i]}" ]; then
            # Past its budget and still running: stop it; it is read again
            # in a later pass, or stored as timed out (stopped).
            pkill -TERM -P "${RUN_PIDS[$i]}" 2>/dev/null; kill -TERM "${RUN_PIDS[$i]}" 2>/dev/null
            rm -f "$R/$id".*
            stopped "$i"
        else
            keep_ids+=("$id"); keep_pids+=("${RUN_PIDS[$i]}"); keep_end+=("${RUN_END[$i]}"); keep_clip+=("${RUN_CLIPPED[$i]}")
            keep_sub+=("${RUN_SUB[$i]}"); keep_budget+=("${RUN_BUDGET[$i]}")
        fi
        i=$((i + 1))
    done
    RUN_IDS=(${keep_ids[@]+"${keep_ids[@]}"}); RUN_PIDS=(${keep_pids[@]+"${keep_pids[@]}"})
    RUN_END=(${keep_end[@]+"${keep_end[@]}"}); RUN_CLIPPED=(${keep_clip[@]+"${keep_clip[@]}"})
    RUN_SUB=(${keep_sub[@]+"${keep_sub[@]}"}); RUN_BUDGET=(${keep_budget[@]+"${keep_budget[@]}"})
}

running() { local x; for x in ${RUN_IDS[@]+"${RUN_IDS[@]}"}; do [ "$x" = "$1" ] && return 0; done; return 1; }
# inventories: how many inventories are running.
inventories() { local x n=0; for x in ${RUN_SUB[@]+"${RUN_SUB[@]}"}; do [ "$x" = inventory ] && n=$((n + 1)); done; echo "$n"; }
# writing: a settle, a legs classification or the successor settle, one of
# the pass's writes, is running.
writing() { local x; for x in ${RUN_IDS[@]+"${RUN_IDS[@]}"}; do case "$x" in *.settle | *.legs | succ | o[0-9]*) return 0 ;; esac; done; return 1; }

# launch SPEC LEFT -- start one re-check in the background with its deadline
# clipped to LEFT seconds.
launch() {
    local spec=$1 left=$2 id sub nat budget d bd clipped=0 pid tl
    id=$(printf '%s' "$spec" | jq -r .id)
    sub=$(printf '%s' "$spec" | jq -r .sub)
    nat=$(printf '%s' "$spec" | jq -r .natural)
    budget=$nat
    [ "$left" -lt "$budget" ] && { budget=$left; clipped=1; }
    d=8; [ "$budget" -lt "$d" ] && d=$budget
    # An escalated read is two koto reads in turn: each gets half the budget.
    if [ "$sub" = escalated ]; then d=$((budget / 2)); [ "$d" -gt 8 ] && d=8; [ "$d" -lt 1 ] && d=1; fi
    bd=26; [ "$budget" -lt "$bd" ] && bd=$budget
    echo "reconcile-pass: launch $id at +$((READS_END - left))s with ${budget}s" >&2
    # Nothing left from an earlier launch of this read.
    rm -f "$R/$id".*
    printf '%s' "$spec" | jq -r '.args[]' > "$R/$id.args"
    # A deferral's row, from the work document, written for this launch only.
    case "$id" in d[0-9]*) wj -c ".record.deferrals[${id#d}].row" > "$R/$id.row.json" || die "can't write a deferral row" ;; esac
    (
        # The engine's stdout stays with the pass: a re-check left running
        # past its budget must not hold the capture open.
        exec 3>&-
        args=()
        while IFS= read -r a; do args+=("$a"); done < "$R/$id.args"
        # The settle, the successor settle and the legs classification are
        # the pass's writes, each in a script of its own; every other read is
        # a re-check.
        if [ "$sub" = settle ] || [ "$sub" = successor ]; then
            RECONCILE_READ_DEADLINE=$d "${RUNBASH[@]}" "$HERE/reconcile-settle.sh" ${args[@]+"${args[@]}"} > "$R/$id.out" 2> "$R/$id.err" < /dev/null
        elif [ "$sub" = legs ]; then
            RECONCILE_READ_DEADLINE=$d "${RUNBASH[@]}" "$HERE/reconcile-legs.sh" ${args[@]+"${args[@]}"} > "$R/$id.out" 2> "$R/$id.err" < /dev/null
        elif [ "$sub" = owed ]; then
            "${RUNBASH[@]}" "$HERE/owed-answer.sh" ${args[@]+"${args[@]}"} > "$R/$id.out" 2> "$R/$id.err" < /dev/null
        elif [ "$sub" = findings ]; then
            # The reader prints lines, not a fact: the fact is made here, its
            # lines only the ones of read --open's own shapes.
            "${RUNBASH[@]}" "$RD_MISBEHAVIOR" read --open ${args[@]+"${args[@]}"} > "$R/$id.lines" 2> "$R/$id.err" < /dev/null
            frc=$?
            if [ "$frc" = 0 ] && ! grep -Ev '^(#[1-9][0-9]* (open|traced|fix-named|closed-product end=s[0-9]+[ -~]*)|skipped #[1-9][0-9]* [a-z-]+)$' "$R/$id.lines" | grep -q .; then
                jq -Rnc --arg repo "${args[1]-}" --arg at "$(iso)" \
                    '{kind: "findings", status: "ok", repo: $repo, lines: [inputs | select(. != "")], read_at: $at}' < "$R/$id.lines"
            else
                why=$(tail -n 1 "$R/$id.err" | tr -d '\r' | tr -d '\000-\010\013\014\016-\037' | cut -c1-200)
                [ "$frc" = 0 ] && why="it printed a line of another shape"
                jq -nc --arg repo "${args[1]-}" --arg rc "$frc" --arg why "$why" --arg at "$(iso)" \
                    '{kind: "findings", status: "not_verified", repo: $repo,
                      reason: ("misbehavior.sh read --open exited " + $rc + (if $why == "" then "" else ": " + $why end)), read_at: $at}'
            fi > "$R/$id.out"
        else
            RECONCILE_READ_DEADLINE=$d RECONCILE_BOARD_DEADLINE=$bd \
                "${RUNBASH[@]}" "$HERE/reconcile-check.sh" "$sub" ${args[@]+"${args[@]}"} > "$R/$id.out" 2> "$R/$id.err" < /dev/null
        fi
        echo $? > "$R/$id.rc.tmp" && mv "$R/$id.rc.tmp" "$R/$id.rc"
    ) &
    pid=$!
    tl=$(now) || exit 1
    RUN_IDS+=("$id"); RUN_PIDS+=("$pid"); RUN_END+=($((tl + budget + 2))); RUN_CLIPPED+=("$clipped")
    RUN_SUB+=("$sub"); RUN_BUDGET+=("$budget")
}

while :; do
    collect
    t=$(now) || exit 1
    el=$((t - T0))
    plan "$t" > "$T/plan" || die "the plan could not be read"
    ready=0 wait_until=0
    while IFS= read -r spec; do
        [ -n "$spec" ] || continue
        id=$(printf '%s' "$spec" | jq -r .id)
        running "$id" && continue
        # A deferral is judged against the chain start, so none starts while
        # the walk is unfinished. It stays in the plan, which keeps the visit
        # pending, and so never sealed without it.
        case "$id" in d[0-9]*) [ "$CHAIN_KNOWN" = 1 ] || continue ;; esac
        due=$(printf '%s' "$spec" | jq -r .due)
        if [ "$due" -gt "$t" ]; then
            { [ "$wait_until" = 0 ] || [ "$due" -lt "$wait_until" ]; } && wait_until=$due
            continue
        fi
        ready=$((ready + 1))
        tn=$(now) || exit 1
        el=$((tn - T0))
        left=$((READS_END - el))
        # A write is never clipped: the settle, the successor settle and the
        # legs classification start only when their whole budget fits, else
        # in a later pass,
        # which starts with them. And one write runs at a time: two would
        # each rewrite the record, and the second would find it changed.
        # Inventories hold at most INV_PARALLEL of the slots, so the reads of
        # GitHub and the other re-checks always have one (shirabe#1202).
        whole=1
        case "$(printf '%s' "$spec" | jq -r .sub)" in
            settle | legs | successor | owed)
                [ "$left" -lt "$(printf '%s' "$spec" | jq -r .natural)" ] && whole=0
                writing && whole=0
                ;;
            inventory)
                [ "$(inventories)" -ge "$INV_PARALLEL" ] && whole=0
                ;;
        esac
        if [ "$el" -lt "$CUTOFF" ] && [ "${#RUN_IDS[@]}" -lt "$PARALLEL" ] && [ "$left" -ge 2 ] && [ "$whole" = 1 ]; then
            launch "$spec" "$left"
            ready=$((ready - 1))
        fi
    done < "$T/plan"
    if [ "${#RUN_IDS[@]}" -eq 0 ]; then
        [ "$ready" -gt 0 ] && break                        # past the cutoff with reads left
        [ "$wait_until" = 0 ] && break                     # nothing left: done
        [ $((wait_until - T0)) -lt "$CUTOFF" ] || break    # the wait doesn't fit this pass
        wait_secs $((wait_until - t))
        continue
    fi
    sleep 0.05
done

# Anything left is read in a later pass. A plan that can't be read must not
# count as nothing left, or the pass would seal with re-checks unread. A
# record read that ended late leaves the report to the next pass even with
# nothing left to re-check.
t=$(now) || exit 1
plan "$t" > "$T/plan" || die "the plan could not be read"
LEFT=$(grep -c . "$T/plan" || true)
if [ "$LEFT" -gt 0 ] || [ "$READ_LATE" = 1 ]; then
    H=$(printf '%s\n' "$WJ" | rd_sha256)
    if [ "$CHAIN_KNOWN" != 1 ]; then
        printf 'The chain start, which the deferrals are judged against, is still being read; %s re-checks left in this visit; tick again with no evidence.\n' "$LEFT" > "$T/progress"
    elif [ "$LEFT" -gt 0 ]; then
        printf '%s re-checks left in this visit; tick again with no evidence.\n' "$LEFT" > "$T/progress"
    else
        printf 'The record was read late in this pass; the report is built on the next tick. Tick again with no evidence.\n' > "$T/progress"
    fi
    ctx_put reconcile/progress "$T/progress"
    # Name what is left, so a reader of the tick's stderr sees which re-checks
    # the next pass picks up. Nothing is running here: the loop ends only with
    # every launched read collected or stopped.
    if [ "$LEFT" -gt 0 ]; then
        echo "reconcile-pass: pending with $LEFT re-checks left: $(jq -rs 'map("\(.id) (\(.sub))") | join(", ")' "$T/plan")" >&2
    else
        echo "reconcile-pass: pending with 0 re-checks left: the record was read late" >&2
    fi
    say "pending:$VISIT:$LEFT:$H"
fi

# The Run successor row, when the record read found it pending: the
# settle's fact, and the row as the settle left it (as read when the settle
# didn't finish) with what the listing showed. dc_successor_pending_msg
# gives the sentence of the report's Successor pending: line, the one
# dispatch-worker.sh's exit 12 prints; a row the settle left
# dispatch-failed or stranded gets none, since the slot is free. A fact
# with no listing (a held lock, an unreadable row, a settle that didn't
# finish) means no listing was read this pass, so the sentence is the
# unread one: it names the row as read and never says a session is live.
# A record with no pending row gives the facts no successor, so its report
# is as before.
SUCC=null
SREAD=$(wj -r '.record.successor // "" | strings') || die "the successor row could not be read from the work file"
case "${SREAD%% *}" in
    dispatching | dispatched)
        SFACT=$(wj -c '.facts.succ // null | if . == null then null else del(.t) end') || die "the successor fact could not be read"
        SNOW=$(jq -r --arg r "$SREAD" 'if (.status // "") == "ok" then (.now // "") else $r end' <<< "$SFACT")
        SLISTING=$(jq -r 'if (.listing // "") != "" then .listing else "unread" end' <<< "$SFACT")
        SNAME=$(jq -r '.session // "" | strings' <<< "$SFACT")
        SMSG=$(bash -c '. "$1" && shift && dc_successor_pending_msg "$@"' _ "$HERE/dispatch-common.sh" "$SESSION" "$SNOW" "$SLISTING" "$SNAME" 2>/dev/null) || SMSG=""
        SUCC=$(jq -nc --arg read "$SREAD" --argjson fact "$SFACT" --arg now "$SNOW" --arg name "$SNAME" --arg msg "$SMSG" '
            {row: $read, fact: $fact,
             pending: (if $msg == "" then null
                       else {row: $now, status: ($now | split(" ")[0]), topic: (($now | split(" "))[1] // ""),
                             session: $name, sentence: $msg} end)}') || die "the successor facts could not be assembled"
        ;;
esac

# Every re-check is done: the facts, the report, the seal.
jq -c --arg at "$(iso)" --argjson succ "$SUCC" '
    .facts as $f | .record as $rec
    | def strip: del(.t);
      def get($id): if $f[$id] == null then empty else $f[$id] | strip end;
    {schema: "coordinate-reconcile-facts/v1",
     scope: $rec.scope, record: $rec.record, reconciled_at: $at, plugin_root: .plugin_root,
     chain: {start: .chain_start, back_to: (.chain_back_to // null)},
     decisions: [($rec.decisions // []) | to_entries[] | .value + {koto: ($f["q\(.key)"] // null | if . == null then null else strip end)}],
     owed_answers: [($rec.owed_answers // []) | to_entries[] | .value + {fact: ($f["o\(.key)"] // null | if . == null then null else strip end)}],
     answers: [($rec.answers // []) | to_entries[] | .value + {koto: ($f["a\(.key)"] // null | if . == null then null else strip end)}],
     holdings: [$rec.holdings | to_entries[] | .key as $i | "h\($i)" as $p
       | (if $f["\($p).host2"] != null then ($f["\($p).host2"] | strip | .reads = 2)
          elif $f["\($p).host1"] != null then ($f["\($p).host1"] | strip) else null end) as $host
       | {source: .value.source, row: .value.row, refused: null,
          facts: ([get("\($p).pr"), get("\($p).board.v"), get("\($p).board.l"), get("\($p).branch"),
                   get("\($p).appeared"), get("\($p).files"), get("\($p).leg"), get("\($p).settle"), get("\($p).legs")]
                  + (if $host == null then [] else [$host | del(.path)] end)
                  + (if $f["\($p).inv"] != null then [get("\($p).inv")]
                     elif $host != null and $host.status == "ok" and $host.state == "missed" then
                       [{kind: "inventory", status: "ok", taken: false, reason: "the worker was not found on this read", read_at: $host.read_at}]
                     elif $host != null and $host.status == "ok" and $host.state == "ambiguous" then
                       [{kind: "inventory", status: "ok", taken: false, reason: "the worker matched more than one instance", read_at: $host.read_at}]
                     else [] end))}],
     side_effects: [$rec.side_effects | to_entries[] | "s\(.key)" as $p | .value.row as $s
       | (($s.action // "") | ascii_downcase) as $a
       | {row: $s,
          fact: (if $f["\($p).2"] != null then get("\($p).2")
                 elif $f[$p] != null then get($p)
                 elif ($a == "merge" or $a == "close" or $a == "teardown") then
                   {kind: $a, status: "not_verified", reason: "the target is not #<number> or owner/repo#<number>", verdict: "not_confirmed"}
                 else {kind: "other", status: "ok", verdict: "not_rechecked", reason: ""} end)}],
     deferrals: [$rec.deferrals | to_entries[] | "d\(.key)" as $p
       | {row: .value.row} + (if $f[$p] != null then (get($p) | {disposed, how, status, reason}) else {status: "not_verified", reason: "not read"} end)],
     reasoning: $rec.reasoning, unparseable: $rec.unparseable}
    + (if (.owe // null) == null then {} else {owe: .owe} end)
    + (if $succ == null then {} else {successor: $succ} end)
    + (if $f.fo == null then {} else {findings: ($f.fo | strip)} end)' > "$T/facts.json" <<< "$WJ" \
    || die "the facts could not be assembled"
"${RUNBASH[@]}" "$HERE/reconcile-report.sh" json < "$T/facts.json" > "$W/report.json" || die "the report could not be built"
"${RUNBASH[@]}" "$HERE/reconcile-report.sh" md < "$W/report.json" > "$W/report.md" || die "the report could not be rendered"
DIGEST=$(rd_sha256 < "$W/report.json")
ctx_rm reconcile/progress
ctx_put reconcile/report.json "$W/report.json"
ctx_put reconcile/report.md "$W/report.md"
if [ "$(wj -r '.record.reasoning // empty')" = present ] && [ -f "$W/reasoning.md" ]; then
    ctx_put reconcile/reasoning.md "$W/reasoning.md"
else
    rm -f "$W/reasoning.md"
fi
koto context get "$SESSION" reconcile/report.json > "$T/back.json" 2>/dev/null || die "the stored report can't be read back"
[ "$(rd_sha256 < "$T/back.json")" = "$DIGEST" ] || die "the stored report differs from the one written"
NEW=$(wj -c '.done = true') || die "the work file could not be marked done"
save "$NEW"
LINE=$("${RUNBASH[@]}" "$RD_COORD_LOG" seal --session "$SESSION" --state "$STATE" --token "reconciled $DIGEST") \
    || die "the report could not be sealed"
# The facts are this visit's: a seal for a later entry into the state would
# put them on a visit they weren't read in.
[[ $LINE =~ \ sealed:$VISIT: ]] || die "the state was entered again during this pass; tick again"
say "$LINE"
