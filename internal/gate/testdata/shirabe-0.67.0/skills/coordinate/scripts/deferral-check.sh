#!/usr/bin/env bash
# deferral-check.sh -- the check action of state dispatch_check: may this
# dispatch go ahead? Also a row mode other scripts call to judge one Deferrals
# row.
#
# Check mode, first that applies:
#   unknown-topic         the pick being checked dispatches (dispatch,
#                         scope, scope_ahead, send_execution) and its `unit` isn't a
#                         dispatch topic (dispatch-common.sh dc_valid_topic,
#                         the grammar render-brief.sh holds a brief to): a
#                         unit's tag such as "Feature 2" is refused before
#                         any GitHub read or any use of the record (the koto
#                         reads started beside the log's are ignored),
#                         nothing is written, and pick is asked again
#   record-changed        the record the run found (coord-log.sh run-facts) is
#                         gone from its session, or no longer a canonical
#                         record of this scope, or the run has no found record
#   deferral-open <count> <count> deferrals are open: a row raised before the
#                         run start (coord-log.sh run-start) that isn't
#                         disposed (row mode below, with the chain start from
#                         coord-log.sh chain-start, so a carry made by a run
#                         this one restarted or took over still counts; the
#                         start is needed only for a carry dated before the
#                         run start, and is taken from the sealed reconcile
#                         report when that holds one good for the carry, else
#                         walked to, only back to the carry's minute), or a `filed #<n>` naming no
#                         issue in the host repository. A discipline rotation's
#                         predecessor's deferrals are rows of this record from
#                         its first state (state-open.sh --carry), judged the
#                         same way
#   paused <id>           a pause in the record's Standing section holds
#                         this dispatch (pause-read.sh): a dispatch whose
#                         topic is the Worker of a holding (send_execution, a
#                         redispatch) is held by a pause on `all` or on that
#                         unit, unless a go-ahead names the unit; a new
#                         dispatch by a pause on `all` unless a go-ahead
#                         stands. A new dispatch's unit isn't known here
#                         (pick's evidence names only its topic), so
#                         dispatch-worker.sh refuses a new dispatch of a unit
#                         pick marked paused.
#                         It comes after unknown-topic and record-changed and
#                         before every verdict below, so a paused dispatch
#                         isn't sent to dispose of deferrals or settle
#                         decisions first; the redispatch's unit is resolved
#                         before it (docs/designs/current/DESIGN-coordinate-paused-state.md,
#                         Decision 1)
#   verdict-owed <tag>    the topic's unit is a milestone whose verdict is
#                         owed (a verdict-owed Work row): its holding covers
#                         <tag>, or the row's Who is the topic. Nothing is
#                         written and pick is asked again
#                         (docs/designs/DESIGN-milestone-verdicts.md,
#                         Decision 1)
#   decision-owed <rule>  decision-next.sh --owed dispatch names a rule that
#                         blocks this dispatch (the DESIGN's blocking table):
#                         before the run's first dispatch any owed rule, after
#                         it an unrecorded write or an owed message
#   unresolved-topic      a redispatch (or any visit not from a pick) whose
#                         unit resolves to no dispatch topic: the failed
#                         unit can't be found (a leg no Holdings row
#                         carries), or its Worker isn't a topic the
#                         dispatch path takes. Nothing is written and the
#                         run goes back to failure, where escalate stays
#   duplicate-topic <topic>
#                         the pick dispatches (dispatch, scope or scope_ahead) a
#                         topic a Holdings row already names as its Worker:
#                         worker session names are machine-wide, so a second
#                         live worker on the topic would collide with the
#                         first (koto refuses the attach as origin_mismatch
#                         and nothing is recorded on a leg already bound)
#   at-cap <active>/<cap> <parked>/<bound>
#                         the pick being checked (the latest `pick` evidence)
#                         would pass the cap or the parked bound: dispatch,
#                         scope and scope_ahead add an active worker, so they need
#                         active < CAP and parked < PARKED_BOUND;
#                         send_execution to a scoping-ahead holding, and a
#                         redispatch of a unit still held, move a worker
#                         already counted, so they are at the cap only when
#                         active > CAP
#   ok <topic>            clear; <topic> is the unit this visit checks, by the
#                         path into it (the pick after the latest entry into
#                         pick, or on a redispatch the unit that failed),
#                         always a dispatch topic: with none, the verdict is
#                         unknown-topic or unresolved-topic. state-confirm.sh holds the
#                         dispatch that follows to this topic
# A row is parked when it has a Verified head and its pull request is open and
# not a draft; a row with a Verified head and a cleared Pull request cell, or
# one whose linked pull request GitHub reads merged and that state-common.sh
# lib_link_merge_frees allows, is merged and counts as neither; one whose
# worker's Claude jobs on this host are all finished (dispatch-common.sh
# dc_topic_stopped) is stopped and leaves the active count, whatever its
# pull request's state, though a stopped row that is also parked still
# counts as parked (shirabe#1419); every other Holdings row is active. CAP and PARKED_BOUND are the
# session's variables, each overridden by the record's Run `cap` or
# `parked-bound` row when there is one. The detail goes to context key coord/dispatch_check.json.
#
# Row mode judges one Deferrals row (a JSON object with deferral, reason,
# raised, disposition) against a run start, and prints one of:
#   disposed filed <n> | disposed closed | disposed carried <time>
#   undisposed empty | undisposed malformed | undisposed carried-before-chain-start
#   undisposed decide-by-passed   (a carry whose `until` time has passed)
#   undisposed raised-this-run    (undisposed, but raised at or after the run
#                                 start, so not a predecessor's; exit 0)
# A carry is `carried <time>: <reason>` or, with a decide-by,
# `carried <time> until <time>: <reason>`. Its time counts when it is at or
# after the chain start (--chain-start, default the run start): the start of
# the earliest run in the chain of restarts and takeovers that led to this one
# (coord-log.sh chain-start), so a restart or a takeover doesn't re-decide what
# the run it replaced carried, while a rotation's next run still does. A carry
# whose until time is before now is open again,
# chain or not: the until time is compared with the clock now, and a carry is
# still disposed through the until minute itself. An until at or before the
# carry time is allowed; it only makes a carry that is already open. Times
# compare to the minute (the Disposition's resolution).
# Row mode reads nothing from GitHub, so it can't tell whether a filed issue
# exists; check mode does.
#
# Usage:
#   deferral-check.sh --session S
#   deferral-check.sh --session S --scope roadmap|discipline --name N --repo O/R
#                     [--no-seal]                                    (tests)
#   deferral-check.sh --row-file F --run-start YYYY-MM-DDTHH:MM[:SS[.fff]]Z
#                     [--chain-start YYYY-MM-DDTHH:MM[:SS[.fff]]Z]
#
# Exit codes, check mode: 0 a verdict was printed; 2 a read failed; 64 usage.
# Row mode: 0 disposed or raised-this-run; 1 undisposed; 64 usage.
#
# The record is read through state-read.sh: its Holdings, Deferrals,
# Decisions, Run, Standing and Work sections, each key got directly, never the
# record/ listing. A carry dated before the run start also reads the sealed
# reconcile report's file in the session directory, checked against the
# reconcile_pass seal (sealed_chain below). GitHub reads:
# gh api --method GET repos/R/issues/<n> (a filed deferral's issue);
# gh pr view <n> --repo <repo> --json state,isDraft for each verified holding.
set -uo pipefail

PROG=deferral-check
HERE=$(cd "$(dirname "$0")" && pwd)
SESSION= SCOPE= NAME= REPO= ROWFILE= RUNSTART= CHAINSTART=
NO_SEAL=0

usage() { sed -n '/^# Usage:/,/^# Exit codes,/p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 64; }
while [ $# -gt 0 ]; do
    case "$1" in
        --session) [ $# -ge 2 ] || usage; SESSION=$2; shift 2 ;;
        --scope) [ $# -ge 2 ] || usage; SCOPE=$2; shift 2 ;;
        --name) [ $# -ge 2 ] || usage; NAME=$2; shift 2 ;;
        --repo) [ $# -ge 2 ] || usage; REPO=$2; shift 2 ;;
        --row-file) [ $# -ge 2 ] || usage; ROWFILE=$2; shift 2 ;;
        --run-start) [ $# -ge 2 ] || usage; RUNSTART=$2; shift 2 ;;
        --chain-start) [ $# -ge 2 ] || usage; CHAINSTART=$2; shift 2 ;;
        --no-seal) NO_SEAL=1; shift ;;
        *) usage ;;
    esac
done
. "$HERE/state-common.sh"
# dc_valid_topic: the dispatch topic's grammar, the dispatch path's own.
. "$HERE/dispatch-common.sh"

# minute <time>: YYYY-MM-DDTHH:MM of a valid time, else empty.
minute() { lib_epoch "$1" > /dev/null 2>&1 && printf '%s' "${1:0:16}"; }

# judge_row <row-json> <chain-start-minute>: sets ROW_VERDICT; returns 0 when
# disposed, 1 when not. The raised-this-run exemption is the caller's. A
# carry is read with state-read.sh's RS_RE_CARRIED, the pattern its
# rs_carry_bound bounds the chain-start walk by.
judge_row() {
    local d re_filed='^filed #([1-9][0-9]*)$' t u why
    local re_carried=$RS_RE_CARRIED
    d=$(printf '%s' "$1" | jq -r '.disposition // "" | tostring')
    ROW_FILED=
    if [ -z "$d" ]; then ROW_VERDICT="undisposed empty"; return 1; fi
    if [[ $d =~ $re_filed ]]; then ROW_FILED=${BASH_REMATCH[1]}; ROW_VERDICT="disposed filed $ROW_FILED"; return 0; fi
    case "$d" in "closed: "?*) ROW_VERDICT="disposed closed"; return 0 ;; esac
    if [[ $d =~ $re_carried ]]; then
        t=${BASH_REMATCH[1]} u=${BASH_REMATCH[3]} why=${BASH_REMATCH[4]}
        [ -n "$(minute "$t")" ] || { ROW_VERDICT="undisposed malformed"; return 1; }
        [ -z "$u" ] || [ -n "$(minute "$u")" ] || { ROW_VERDICT="undisposed malformed"; return 1; }
        case "$why" in *[![:space:]]*) ;; *) ROW_VERDICT="undisposed malformed"; return 1 ;; esac
        if [ "$(minute "$t")" \< "$2" ]; then ROW_VERDICT="undisposed carried-before-chain-start"; return 1; fi
        if [ -n "$u" ] && [ "$(minute "$u")" \< "$(date -u +%Y-%m-%dT%H:%M)" ]; then ROW_VERDICT="undisposed decide-by-passed"; return 1; fi
        ROW_VERDICT="disposed carried $t"; return 0
    fi
    ROW_VERDICT="undisposed malformed"
    return 1
}

# raised_this_run <row-json> <run-start-minute>: the row's Raised is a valid
# time at or after the run start.
raised_this_run() {
    local r
    r=$(printf '%s' "$1" | jq -r '.raised // "" | tostring')
    r=$(minute "$r")
    [ -n "$r" ] && [ ! "$r" \< "$2" ]
}

# ---- row mode ----------------------------------------------------------------
if [ -n "$ROWFILE$RUNSTART$CHAINSTART" ]; then
    [ -n "$ROWFILE" ] && [ -n "$RUNSTART" ] && [ -z "$SESSION$SCOPE$NAME$REPO" ] && [ "$NO_SEAL" = 0 ] || usage
    [ -r "$ROWFILE" ] || usage
    RS=$(minute "$RUNSTART"); [ -n "$RS" ] || usage
    CS=$RS
    if [ -n "$CHAINSTART" ]; then CS=$(minute "$CHAINSTART"); [ -n "$CS" ] || usage; fi
    ROW=$(jq -c 'select(type == "object")' "$ROWFILE")
    [ -n "$ROW" ] || { echo "undisposed malformed"; exit 1; }
    if judge_row "$ROW" "$CS"; then echo "$ROW_VERDICT"; exit 0; fi
    if raised_this_run "$ROW" "$RS"; then echo "undisposed raised-this-run"; exit 0; fi
    echo "$ROW_VERDICT"
    exit 1
fi

# ---- check mode --------------------------------------------------------------
[ -n "$SESSION" ] || usage
lib_facts

# The reads below that don't wait on each other start here, together, as
# background jobs (state-common.sh lib_job_start): the log's count, the
# entries into dispatch_check and pick, the run's facts, the record and the
# run start. Each answer is taken where the check read it before, in the same
# order, so the verdict, output and exit code are those of the reads made one
# after another; a read past the verdict reached is made and ignored. One
# after another, on a loaded host, they outran koto's 30-second action limit
# (shirabe#1406). A job's stderr is replayed where its answer is taken. A
# temporary directory that can't be made is still refused where it was, after
# the log check; no job starts without one.
# The chain start is not one of them. Its walk reads every run before this
# one, and at the end of a long chain it alone outran the limit
# (shirabe#1548), so it is read only once the record says a deferral needs
# it: from the sealed reconcile report when that holds a start good for the
# deferral's carry, else by a walk bounded to that carry (where the record's
# answer is taken, below).
#
# The EXIT trap is set before the directory is made, so a signal can't land
# between the two and leave the directory behind (shirabe#1695). While mktemp
# runs, a signal is only recorded: an `exit` from the trap then would run
# before T is assigned, and the EXIT trap would have nothing to remove. Once
# T is set the signal traps exit, and a signal recorded during mktemp exits
# here. The EXIT trap ignores further signals first, so a second one can't
# cut the cleanup short.
T=
trap 'trap "" HUP INT TERM; lib_jobs_stop; [ -z "$T" ] || rm -rf "$T"' EXIT
SIG=
trap 'SIG=129' HUP
trap 'SIG=130' INT
trap 'SIG=143' TERM
T=$(mktemp -d "${TMPDIR:-/tmp}/deferral-check.XXXXXX") || T=
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
[ -z "$SIG" ] || exit "$SIG"
CL="$HERE/coord-log.sh"
if [ -n "$T" ]; then
    lib_job_start "$T" count bash "$CL" count --session "$SESSION"
    lib_job_start "$T" ent bash "$CL" entry --session "$SESSION" --state dispatch_check
    lib_job_start "$T" pe bash "$CL" entry --session "$SESSION" --state pick
    [ "$OVERRIDE" = 1 ] || lib_job_start "$T" found bash "$CL" run-facts --session "$SESSION"
    lib_job_start "$T" record rs_record "$T/parsed.json" "holdings deferrals decisions run standing work"
    lib_job_start "$T" start bash "$CL" run-start --session "$SESSION"
fi
# answer <name>: wait for the job, replay its stderr and set JOB_RC.
answer() { lib_job_wait "$1"; cat "$T/$1.err" >&2; }

lib_bounds
if [ -n "$T" ]; then
    answer count
    [ "$JOB_RC" = 0 ] || lib_die2 "no readable log for $SESSION"
else
    lib_log_readable || lib_die2 "no readable log for $SESSION"
    lib_die2 "cannot make a temporary directory"
fi

REASON= ACTIVE=0 PARKED=0 CHOICE= TOPIC=-
# The open rows go to jq from a file, not argv: a long-lived record's open
# deferrals outgrow the 128 KiB one argument may hold on Linux.
OPEN="$T/open.json"
printf '[]\n' > "$OPEN" || lib_die2 "cannot write the open deferrals"
finish() {
    jq -n --arg v "${1%% *}" --arg reason "$REASON" --slurpfile o "$OPEN" \
        --argjson a "$ACTIVE" --argjson p "$PARKED" --argjson cap "$CAP" --argjson pb "$PARKED_BOUND" \
        --arg choice "$CHOICE" --arg topic "$TOPIC" \
        '{verdict: $v, reason: $reason, open_deferrals: $o[0], active: $a, parked: $p, cap: $cap,
          parked_bound: $pb, choice: $choice, topic: $topic}' > "$T/detail.json"
    lib_emit dispatch_check "$1" coord/dispatch_check.json "$T/detail.json"
}

# The unit being checked, by the path into this visit, never the latest pick
# anywhere in the log. From pick (or deferral_dispose, which pick led to): the
# pick evidence submitted after the latest entry into pick. From failure (a
# redispatch): the unit that failed, which is the topic this state sealed on its
# previous visit when the failure came from dispatch, else the latest `wait`
# evidence's unit. state-confirm.sh then holds the dispatch to this topic.
# rd <var> <args...>: a coord-log.sh read into <var>, in this shell (not a
# command substitution, so a failure exits the script). Exit 1 means "none"
# and leaves <var> empty; any other failure is a read failure (exit 2), never
# "no path".
rd() {
    local var=$1 out rc; shift
    out=$(bash "$CL" "$@"); rc=$?
    case $rc in 0) ;; 1) out= ;; *) lib_die2 "cannot read the session log ($1)" ;; esac
    printf -v "$var" '%s' "$out"
}
# rdj <var> <job> <subcommand>: rd's reading of a coord-log.sh read started
# as a job above.
rdj() {
    local out=
    answer "$2"
    case $JOB_RC in 0) out=$(cat "$T/$2.out") ;; 1) ;; *) lib_die2 "cannot read the session log ($3)" ;; esac
    printf -v "$1" '%s' "$out"
}
UNIT_FROM_LOG=0
rdj ENT ent entry
FROMST=${ENT#* }
U=
case "$FROMST" in
    pick|deferral_dispose)
        rdj PE pe entry
        if [ -n "$PE" ]; then
            rd PICK evidence --session "$SESSION" --state pick --after "${PE%% *}"
            if [ -n "$PICK" ]; then
                CHOICE=$(printf '%s' "$PICK" | jq -r '.fields.choice // "" | tostring')
                U=$(printf '%s' "$PICK" | jq -r '.fields.unit // "" | tostring')
            fi
        fi ;;
    failure)
        CHOICE=redispatch
        rd FE entry --session "$SESSION" --state failure
        if [ "${FE#* }" = dispatch ]; then
            PREV=$(bash "$CL" capture --session "$SESSION" --name DISPATCH_CHECK --state dispatch_check --any-visit 2> /dev/null) || PREV=
            case "$PREV" in "ok "*) U=${PREV#ok }; U=${U%% *} ;; esac
        else
            # The unit the failure is about, resolved like report-facts.sh's
            # (lib_unit): a leg arrival names no unit in its evidence, so it
            # needs the record's rows, read below.
            UNIT_FROM_LOG=1
        fi ;;
esac
[[ $U =~ $RE_TOPIC ]] && TOPIC=$U
case "$CHOICE" in ''|dispatch|scope|scope_ahead|send_execution|redispatch) ;; *) CHOICE=other ;; esac

# A pick that dispatches must name a topic the dispatch path can take
# (dispatch-common.sh's dc_valid_topic, the check render-brief.sh and
# dispatch-worker.sh apply), never a unit's tag from coord/pick.json. One
# that doesn't is refused before any of the record is used, and pick is
# asked again.
case "$CHOICE" in dispatch|scope|scope_ahead|send_execution)
    if ! dc_valid_topic "$U"; then
        TOPIC=-
        REASON="pick's unit [${U:0:80}] is not a dispatch topic: unit takes the topic the worker is dispatched under, matching $DC_TOPIC_GRAMMAR, never a unit's tag or title from coord/pick.json such as \"Feature 2\" or \"#12\""
        [ "$CHOICE" = send_execution ] && REASON="$REASON; send_execution names a scoping-ahead holding's Worker"
        finish unknown-topic
    fi ;;
esac

# The run's record: lib_run_found's reading of the run's facts, from the job.
if [ "$OVERRIDE" != 1 ]; then
    lib_job_wait found
    case $JOB_RC in
        0) ;;
        1) REASON="the run has no found record"; finish record-changed ;;
        *) lib_die2 "cannot read the run's facts" ;;
    esac
fi
# The record, through the seam (state-read.sh): only the sections the verdicts
# below read, each got directly. The record/ listing names every entry, and on
# koto's cloud backend each call costs more as the keys grow, so the check
# makes a fixed few calls whatever the record holds (shirabe#1308).
answer record; RS_RC=$JOB_RC
case $RS_RC in
    0) ;;
    4) REASON="$(lib_record_name) holds no record: $(lib_scrub < "$T/parsed.json.err" | head -1)"; finish record-changed ;;
    65) REASON="$(lib_record_name) no longer reads back as a $SCOPE record for $NAME: $(lib_scrub < "$T/parsed.json.err" | head -1)"; finish record-changed ;;
    *) lib_die2 "cannot read the record: $(lib_scrub < "$T/parsed.json.err" | head -1)" ;;
esac
# The owed decision work, judged on that record (below), starts now beside the
# reads in between; its temporary directory goes in this check's.
lib_job_start "$T" owed env TMPDIR="$T" bash "$HERE/decision-next.sh" --session "$SESSION" --owed dispatch --parsed "$T/parsed.json"

# sealed_chain <bound-minute>: the chain start the sealed reconcile report
# holds, as a minute in SEALED_CS, when it is good for every carry at or after
# <bound-minute>; returns 1, leaving the start to the walk, otherwise. Every
# run passes reconcile_pass, which seals its report, before it reaches this
# state, and the pass stores beside the start the minute its walk went back to
# (reconcile-pass.sh, chain: {start, back_to}). A walk that went back to that
# minute stopped at a start no later than it, or at the chain start, so the
# start holds for any bound at or after it. The report is
# <session-dir>/coordinate-reconcile/report.json, read here without a koto
# context call, and trusted only when its sha256 is the digest in the latest
# RECONCILE_SEAL capture sealed for the latest entry into reconcile_pass, the
# check reconcile-pass.sh makes of its own sealed visit: one edited since, or
# left from an earlier visit, fails it. A back_to of null (no carry dated
# before the run start when the pass read the record) holds for no carry
# dated before the run start, so it never serves here.
sealed_chain() {
    local dir cap want pair st bt
    SEALED_CS=
    dir=$("$KOTO" session dir "$SESSION" < /dev/null 2> /dev/null) || return 1
    # One copy of the report, so the digest checked and the fields read are
    # of the same bytes.
    cp "$dir/coordinate-reconcile/report.json" "$T/sealed.json" 2> /dev/null || return 1
    cap=$(bash "$CL" capture --session "$SESSION" --name RECONCILE_SEAL --state reconcile_pass 2> /dev/null) || return 1
    [[ $cap =~ ^reconciled\ ([0-9a-f]{64})\ sealed:[0-9]+:[0-9a-f]{64}$ ]] || return 1
    want=${BASH_REMATCH[1]}
    [ "$(lib_sha256 "$T/sealed.json")" = "$want" ] || return 1
    pair=$(jq -r '.chain | if type == "object" and (.start | type == "string") and (.back_to | type == "string")
        then "\(.start) \(.back_to)" else empty end' "$T/sealed.json" 2> /dev/null) || return 1
    st=${pair%% *} bt=${pair#* }
    [[ $bt =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}$ ]] || return 1
    ! [[ $1 < $bt ]] || return 1
    SEALED_CS=$(minute "$st")
    [ -n "$SEALED_CS" ]
}

# The chain start, as far as these deferrals need it. Only a carry decides
# by it, and a carry dated at or after the run start is never before the
# chain start, which is no later than the run start; so with no carry dated
# before the run start the chain start is taken to be the run start, with no
# walk (state-read.sh's rs_carry_bound finds the earliest carry dated before
# it, the bound reconcile-pass.sh walks to as well). Otherwise the sealed
# reconcile report gives the start when it holds one good for that carry
# (sealed_chain, above), with no walk. Failing that the walk starts now,
# beside the reads in between, and stops once it has met a run that started
# at or before that carry's minute (--back-to): under coord-log.sh's
# precondition for the bound, that no run in the chain started before the
# run it continues, every carry here is before the start it prints exactly
# when it is before the chain start. The run start's answer is taken here to
# find that carry; a run start that can't be read or isn't a time starts no
# walk, and is still refused where it was, below.
lib_job_wait start; START_RC=$JOB_RC
START='' RS='' CHAIN_JOB=0 SEALED_CS=
[ "$START_RC" != 0 ] || { START=$(cat "$T/start.out"); RS=$(minute "$START"); }
if [ -n "$RS" ]; then
    BOUND=$(jq -c '.deferrals // []' "$T/parsed.json" | rs_carry_bound "$RS") || lib_die2 "jq failed"
    if [ -n "$BOUND" ] && ! sealed_chain "$BOUND"; then
        lib_job_start "$T" chain bash "$CL" chain-start --session "$SESSION" --back-to "${BOUND}Z"
        CHAIN_JOB=1
    fi
fi
# The cap and parked bound a person set in the record's Run section win over
# the session's. The first lib_bounds, above, read only the session, for the
# verdicts that finish before the record is read; the cap check below uses
# this one.
lib_bounds "$T/parsed.json"

# A redispatch's unit, resolved from the record's rows before the pause read
# needs it (its refusal, unresolved-topic, still comes after the deferrals and
# the decisions).
jq '.holdings' "$T/parsed.json" > "$T/holdings.json"
if [ "$UNIT_FROM_LOG" = 1 ]; then
    parsed_holdings() { cat "$T/holdings.json"; }
    lib_unit "" "" parsed_holdings; rc=$?
    case $rc in 0) TOPIC=$UNIT ;; *) TOPIC=- ;; esac
fi

# The pauses. A dispatch whose topic is a holding's Worker is held by
# whatever holds that holding's unit (a pause on `all` or on the unit, unless
# a go-ahead names it). A new dispatch's unit isn't known here: a pause on
# `all` holds it unless some go-ahead stands, in which case the unit may be
# the one let through and dispatch-worker.sh, which knows it, decides.
jq '{standing: (.standing // [])}' "$T/parsed.json" > "$T/standing.json" || lib_die2 "jq failed"
jq -c --arg t "$TOPIC" '[.[] | select(.worker == $t) | .unit]' "$T/holdings.json" > "$T/punits.json" || lib_die2 "jq failed"
bash "$HERE/pause-read.sh" --standing "$T/standing.json" --units "$T/punits.json" ${SESSION:+--session "$SESSION"} > "$T/pauses.json" 2> "$T/pauses.err" \
    || lib_die2 "cannot read the record's pauses: $(lib_scrub < "$T/pauses.err")"
if [ "$(jq length "$T/punits.json")" -gt 0 ]; then
    PAUSED=$(jq -r '[.covers[] | select(. != null)][0] // empty' "$T/pauses.json")
else
    PAUSED=$(jq -r 'if (.go_aheads | length) > 0 then empty else (.all // empty) end' "$T/pauses.json")
fi
if [ -n "$PAUSED" ]; then
    REASON="held by pause $PAUSED: $(jq -r --arg s "$PAUSED" '.pauses[] | select(.standing == $s) | "on \(.on), until \(.until), set \(.set) by \(.owner)"' "$T/pauses.json")"
    finish "paused $PAUSED"
fi

# A milestone whose verdict is owed (a verdict-owed Work row, which only
# roadmap-status.sh writes and clears) gets no worker until its verdict's
# roadmap edit is confirmed. The topic's unit is the one its holding covers
# (Unit the tag or `<tag>: <title>`), or the one a verdict-owed row names
# with the topic as its Who, the worker that held it. A brand-new topic for
# such a unit names no unit here; dispatch-worker.sh refuses that one, since
# pick marks the unit verdict_owed.
OWED_TAG=
if [ "$TOPIC" != - ]; then
    OWED_TAG=$(jq -r --arg t "$TOPIC" '
        ([.holdings[] | select(.worker == $t) | .unit | split(": ")[0]]) as $units
        | [(.work // [])[] | select(.kind == "verdict-owed" and (.who == $t or (.item as $i | $units | index($i))))
           | .item][0] // empty' "$T/parsed.json") || lib_die2 "jq failed"
fi
if [ -n "$OWED_TAG" ]; then
    REASON="a verdict is owed on $OWED_TAG, which $TOPIC's work is for: no worker is dispatched to it until its verdict's roadmap edit is confirmed (roadmap-status.sh --confirm)"
    finish "verdict-owed $OWED_TAG"
fi

# Deferrals raised before the run start.
# Both from their jobs, whose stderr the check never showed.
[ "$START_RC" = 0 ] || lib_die2 "cannot read the run start"
[ -n "$RS" ] || lib_die2 "the run start $START is not a time"
CS=$RS
[ -z "$SEALED_CS" ] || CS=$SEALED_CS
if [ "$CHAIN_JOB" = 1 ]; then
    lib_job_wait chain
    [ "$JOB_RC" = 0 ] || lib_die2 "cannot read the chain start"
    CHAIN=$(cat "$T/chain.out")
    CS=$(minute "$CHAIN"); [ -n "$CS" ] || lib_die2 "the chain start $CHAIN is not a time"
fi
: > "$T/open.jsonl"
open_row() { # open_row <deferral-text> <why>
    jq -nc --arg d "$1" --arg w "$2" '{deferral: ($d | .[0:200]), why: $w}' >> "$T/open.jsonl"
}
N=$(jq '.deferrals | length' "$T/parsed.json")
i=0
while [ "$i" -lt "$N" ]; do
    ROW=$(jq -c --argjson i "$i" '.deferrals[$i]' "$T/parsed.json")
    TEXT=$(printf '%s' "$ROW" | jq -r .deferral)
    i=$((i + 1))
    if judge_row "$ROW" "$CS"; then
        if [ -n "$ROW_FILED" ]; then
            if gh api --method GET "repos/$REPO/issues/$ROW_FILED" > "$T/filed.json" 2> "$T/filed.err" < /dev/null; then
                jq -e 'has("pull_request") | not' "$T/filed.json" > /dev/null || open_row "$TEXT" "filed #$ROW_FILED is a pull request, not an issue"
            else
                grep -q 'HTTP 404' "$T/filed.err" || lib_die2 "cannot read issue #$ROW_FILED: $(lib_scrub < "$T/filed.err")"
                open_row "$TEXT" "filed #$ROW_FILED names no issue in $REPO"
            fi
        fi
        continue
    fi
    raised_this_run "$ROW" "$RS" && continue
    open_row "$TEXT" "${ROW_VERDICT#undisposed }"
done

jq -s -c 'unique_by(.deferral + "\u0000" + .why)' "$T/open.jsonl" > "$OPEN" || lib_die2 "jq failed"
COUNT=$(jq 'map(.deferral) | unique | length' "$OPEN") || lib_die2 "jq failed"
if [ "$COUNT" -gt 0 ]; then
    REASON="$COUNT deferral(s) open"; finish "deferral-open $COUNT"
fi

# Owed decision work, by the one owed predicate: before the run's first
# dispatch every owed rule blocks it, after it only an unrecorded write and an
# owed message do. A held entry, and an escalation that owes nothing, never do.
# It judges the record read above (--parsed), so the check reads it once: on
# the session store each read is a dozen koto calls, and the check has 30
# seconds (shirabe#1156). It ran as a job from the record read on.
answer owed
[ "$JOB_RC" = 0 ] || lib_die2 "cannot read what the decisions are owed"
OWED_RULE=$(cat "$T/owed.out")
if [ "$OWED_RULE" != none ]; then
    REASON="decision work is owed first: $OWED_RULE"; finish "decision-owed $OWED_RULE"
fi

# Nothing passes without a topic the dispatch path can take: a redispatch
# whose unit can't be resolved, or resolves to a Worker the dispatch path
# would refuse, goes back to failure rather than sealing `ok -`.
if ! dc_valid_topic "$TOPIC"; then
    if [ "$TOPIC" = - ]; then
        REASON="the unit to redispatch could not be resolved (a leg arrival no Holdings row carries, or no failed dispatch this run)"
    else
        REASON="the unit to redispatch resolves to the Worker [${TOPIC:0:80}], which is not a dispatch topic matching $DC_TOPIC_GRAMMAR"
    fi
    REASON="$REASON; redispatch needs a Holdings row's Worker that is one, and the rows' Workers are: $(jq -r '[.[].worker] | if length == 0 then "none" else join(", ") end' "$T/holdings.json"); escalate if none fits"
    TOPIC=-
    finish unresolved-topic
fi
# A topic already held. send_execution is judged below, as it targets a holding.
if { [ "$CHOICE" = dispatch ] || [ "$CHOICE" = scope ] || [ "$CHOICE" = scope_ahead ]; } && [ "$TOPIC" != - ] \
    && jq -e --arg t "$TOPIC" 'any(.[]; .worker == $t)' "$T/holdings.json" > /dev/null; then
    REASON="a Holdings row already names $TOPIC as its worker"
    finish "duplicate-topic $TOPIC"
fi

# The cap and the parked bound.
lib_parked "$T/holdings.json" "$T/counted.json" || lib_die2 "a holding's pull request read failed"
PARKED=$(jq '[.[] | select(.parked)] | length' "$T/counted.json")
ACTIVE=$(jq '[.[] | select((.parked | not) and (.merged | not) and (.stopped | not))] | length' "$T/counted.json")
ATCAP=0
# send_execution moves a worker already counted only when the unit really is
# a scoping-ahead holding; otherwise it would start a worker, and is judged as
# a dispatch. The choice is the coordinator's word; the holding is GitHub's.
SCOPING=$(jq -r --arg t "$TOPIC" '[.[] | select(.worker == $t and .phase == "scoping-ahead")] | length' "$T/holdings.json")
HELD=$(jq -r --arg t "$TOPIC" '[.[] | select(.worker == $t)] | length' "$T/holdings.json")
if { [ "$CHOICE" = send_execution ] && [ -n "$TOPIC" ] && [ "$SCOPING" -gt 0 ]; } \
    || { [ "$CHOICE" = redispatch ] && [ "$HELD" -gt 0 ]; }; then
    [ "$ACTIVE" -gt "$CAP" ] && ATCAP=1
else
    { [ "$ACTIVE" -ge "$CAP" ] || [ "$PARKED" -ge "$PARKED_BOUND" ]; } && ATCAP=1
fi
if [ "$ATCAP" = 1 ]; then
    REASON="active $ACTIVE of $CAP, parked $PARKED of $PARKED_BOUND"
    finish "at-cap $ACTIVE/$CAP $PARKED/$PARKED_BOUND"
fi
REASON="clear to dispatch"
finish "ok $TOPIC"
