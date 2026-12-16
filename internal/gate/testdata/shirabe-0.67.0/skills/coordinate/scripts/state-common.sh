# state-common.sh -- shared helpers for /coordinate's record scripts. Sourced,
# never run: `. "$HERE/state-common.sh"` after the caller sets HERE, PROG and
# the flag globals below.
#
# It holds the pieces every record script repeats: the run's facts (scope,
# name, host) from the session or from the test-only override flags, the
# closed patterns, date checks, sealing a check's verdict, and the session
# checks every write makes first. The record's state lives in the
# coordinator's koto session, read through state-read.sh; it is written
# only by state-write-core.sh, which only the agent-run write scripts source,
# so a lint over a check script's own text and this file finds only reads.
#
# Globals the caller sets before calling lib_facts:
#   SESSION   --session, may be empty when OVERRIDE=1 and the script only reads
#   SCOPE NAME REPO   --scope --name --repo (all three, or none: tests, which
#             name the session holding the record in RS_SESSION)
# lib_facts sets SCOPE NAME REPO (validated), ROADMAP (roadmap path, may be
# empty), and OVERRIDE (1 when the facts came from the flags).
#
# Requires: bash 3.2+, jq, and coord-log.sh beside this file.

RE_REPO='^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'
# RE_NAME is a scope's name (a roadmap's or a discipline's), state-schema.jq's
# re_name: unlike a topic it may start with `.`, `_` or `-`.
RE_NAME='^[A-Za-z0-9._-]+$'
# RE_TOPIC is a dispatch topic, the Worker cell's shape (state-schema.jq's
# check_worker): a letter or digit, then letters, digits, `.`, `_` or `-`.
# Every script that holds a topic to its shape uses this one.
RE_TOPIC='^[A-Za-z0-9][A-Za-z0-9._-]*$'
RE_LOGIN='^[A-Za-z0-9][A-Za-z0-9-]*(\[bot\])?$'
RE_NUM='^[1-9][0-9]*$'
RE_SHA='^[0-9a-f]{40}$'
KOTO=${KOTO_BIN:-koto}
OVERRIDE=0
ROADMAP=
# Only a write script (lib_write_guard) reads SKIP_CHECKS, and each of those
# sets it from --skip-session-checks; every other script leaves it off.
: "${SKIP_CHECKS:=0}"

lib_die2() { echo "$PROG: $*" >&2; exit 2; }

# lib_sha256 <file>: the file's sha256, 64 hex, as rule-files.sh digests a
# rule file; prints nothing when the file can't be read.
lib_sha256() {
    {
        if command -v sha256sum > /dev/null 2>&1; then sha256sum < "$1" | cut -d' ' -f1
        else shasum -a 256 < "$1" | cut -d' ' -f1; fi
    } 2> /dev/null
}

# lib_redact: replace anything shaped like a GitHub token (a ghp_, gho_,
# ghu_, ghs_ or ghr_ prefix, or github_pat_, then six or more token
# characters) and drop control characters. The one token rule; lib_scrub and
# board-lib.sh's bl_scrub differ only in how much text they keep.
lib_redact() {
    sed -E 's/(gh[pousr]_[A-Za-z0-9_]{6,}|github_pat_[A-Za-z0-9_]{6,})/[redacted]/g' | tr -d '\000-\010\013\014\016-\037'
}

# lib_scrub: a gh error quoted inside one diagnostic, redacted and capped at
# 300 bytes, so it can never carry a credential.
lib_scrub() {
    lib_redact | head -c 300
}

# lib_facts: the run's scope, name and host. From the session's init variables
# (coord-log.sh vars), or from --scope --name --repo when a test passes them.
lib_facts() {
    if [ -n "$SCOPE$NAME$REPO" ]; then
        [ -n "$SCOPE" ] && [ -n "$NAME" ] && [ -n "$REPO" ] || { echo "$PROG: --scope, --name and --repo go together" >&2; exit 64; }
        OVERRIDE=1
        [ -n "$ROADMAP" ] || ROADMAP="docs/roadmaps/ROADMAP-$NAME.md"
    else
        [ -n "$SESSION" ] || { echo "$PROG: --session is required" >&2; exit 64; }
        local vars
        vars=$(bash "$HERE/coord-log.sh" vars --session "$SESSION") || lib_die2 "cannot read the session's variables"
        SCOPE=$(printf '%s' "$vars" | jq -r '.SCOPE // ""')
        REPO=$(printf '%s' "$vars" | jq -r '.HOST_REPO // ""')
        ROADMAP=$(printf '%s' "$vars" | jq -r '.ROADMAP // ""')
        if [ "$SCOPE" = roadmap ]; then
            NAME=$(basename "$ROADMAP" .md)
            NAME=${NAME#ROADMAP-}
        else
            NAME=$(printf '%s' "$vars" | jq -r '.DISCIPLINE // ""')
        fi
    fi
    case "$SCOPE" in roadmap|discipline) ;; *) echo "$PROG: scope is not roadmap or discipline" >&2; exit 64 ;; esac
    [[ $NAME =~ $RE_NAME ]] || { echo "$PROG: the scope's name is not a name" >&2; exit 64; }
    [[ $REPO =~ $RE_REPO ]] || { echo "$PROG: the host is not owner/repo" >&2; exit 64; }
}

# lib_valid_date YYYY-MM-DD: a real calendar date. Pure bash arithmetic, so it
# behaves the same on GNU and BSD systems, whose `date` parsers differ.
lib_valid_date() {
    case "$1" in [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;; *) return 1 ;; esac
    local y m d max
    y=$((10#${1%%-*})); m=${1#*-}; m=$((10#${m%-*})); d=$((10#${1##*-}))
    [ "$m" -ge 1 ] && [ "$m" -le 12 ] && [ "$d" -ge 1 ] || return 1
    case $m in
        4|6|9|11) max=30 ;;
        2) if [ $((y % 4)) -eq 0 ] && { [ $((y % 100)) -ne 0 ] || [ $((y % 400)) -eq 0 ]; }; then max=29; else max=28; fi ;;
        *) max=31 ;;
    esac
    [ "$d" -le "$max" ]
}

# ENTRY_MARKER_PREFIX: an outward entry's first line up to its kind, the one
# definition the entry's poster (state-entry.sh) and its readers share.
ENTRY_MARKER_PREFIX='<!-- coordinator-record-entry v1 kind='

# lib_emit <state> <token> <context-key> <detail-file>: finish a check. Under
# --no-seal print the bare token; otherwise store the detail as data in the
# context key, seal the token to this visit, and print the sealed token.
lib_emit() {
    if [ "$NO_SEAL" = 1 ]; then
        printf '%s\n' "$2"
        exit 0
    fi
    [ -n "$SESSION" ] || { echo "$PROG: sealing needs --session" >&2; exit 64; }
    if [ -n "$3" ]; then
        "$KOTO" context add "$SESSION" "$3" --from-file "$4" >/dev/null || lib_die2 "koto context add $3 failed"
    fi
    local sealed
    sealed=$(bash "$HERE/coord-log.sh" seal --session "$SESSION" --state "$1" --token "$2") || lib_die2 "cannot seal the verdict"
    printf '%s\n' "$sealed"
    exit 0
}

# lib_slug: SLUG, the scope slug coordinate-open.sh names sessions by, from
# coord-log.sh slug, the one derivation both use.
lib_slug() {
    SLUG=$(bash "$HERE/coord-log.sh" slug --scope "$SCOPE" --name "$NAME") || lib_die2 "cannot derive the scope slug"
}

# lib_write_guard: every write refuses (exit 10) when the session wasn't
# created from the shipped template for this plugin root, when it isn't the
# one live session for its scope (coord-log.sh live-session; so a --session
# naming an older run of the same scope, still provenanced and pointing at
# the same record, is refused), or when the run has any directed transition
# (`koto next --to` skipped gates before koto 0.14.0, koto#251; kept as defence in depth),
# or, last, when the writing Claude session isn't the record's driver
# (lib_driver_check).
# --skip-session-checks bypasses it, only with the test override flags.
lib_write_guard() {
    if [ "$SKIP_CHECKS" = 1 ]; then
        [ "$OVERRIDE" = 1 ] || { echo "$PROG: --skip-session-checks is only for tests with --scope --name --repo" >&2; exit 64; }
        return 0
    fi
    [ -n "$SESSION" ] || { echo "$PROG: --session is required" >&2; exit 64; }
    if ! bash "$HERE/coord-log.sh" provenance --session "$SESSION" > /dev/null 2>&1; then
        echo "$PROG: refused: the session fails provenance (not created from the shipped template for this plugin)" >&2
        exit 10
    fi
    local out rc live
    lib_slug
    live=$(bash "$HERE/coord-log.sh" live-session --scope-slug "$SLUG" 2>/dev/null)
    rc=$?
    case $rc in
        0) [ "$live" = "$SESSION" ] || { echo "$PROG: refused: $SESSION is not the live $SLUG session ($live is)" >&2; exit 10; } ;;
        1) echo "$PROG: refused: no live $SLUG session; $SESSION has ended" >&2; exit 10 ;;
        3) echo "$PROG: refused: several live $SLUG sessions; restart the run" >&2; exit 10 ;;
        *) lib_die2 "cannot find the live $SLUG session" ;;
    esac
    out=$(bash "$HERE/coord-log.sh" directed-since --session "$SESSION" --from 0 2>/dev/null)
    rc=$?
    case $rc in
        0) ;;
        1) echo "$PROG: refused: the run has a directed transition ($(head -1 <<<"$out")); restart the run" >&2; exit 10 ;;
        *) lib_die2 "cannot read the session log" ;;
    esac
    lib_driver_check
}

# RE_CLAUDE_ID: a Claude Code session id, the shape coordinate-open.sh holds
# CLAUDE_CODE_SESSION_ID to before it records one as a run's driver.
RE_CLAUDE_ID='^[0-9a-f][0-9a-f-]{7,63}$'

# LIB_COORD_ROW_JQ: the Run section with its coordinator row set to $v, set
# by $b at $t, and every `told`, `pending` and `missing` row gone, since
# nobody has been told the new address. The one filter a `--run coordinator` write
# (state-stored-set.sh) and a carry's in-copy row (core_carry, state-open.sh
# --carry) apply.
LIB_COORD_ROW_JQ='.run = ([(.run // [])[] | select(.key != "coordinator" and .key != "told" and .key != "pending" and .key != "missing")] + [{key: "coordinator", value: $v, set_by: $b, set: $t}])'

# lib_caller: the Claude session running this script. LIB_CALLER_ID is
# CLAUDE_CODE_SESSION_ID when it has a session id's shape, else empty;
# LIB_CALLER_NAME is the name its job state file gives it under
# DC_CLAUDE_HOME (default $HOME/.claude), its messaging address, read through
# dispatch-common.sh's dc_claude_name in a subshell, empty when it can't be
# read. coordinate-open.sh reads its caller the same way.
lib_caller() {
    LIB_CALLER_ID=${CLAUDE_CODE_SESSION_ID:-}
    [[ $LIB_CALLER_ID =~ $RE_CLAUDE_ID ]] || LIB_CALLER_ID=
    LIB_CALLER_NAME=
    [ -n "$LIB_CALLER_ID" ] || return 0
    # shellcheck source=dispatch-common.sh
    LIB_CALLER_NAME=$( . "$HERE/dispatch-common.sh" > /dev/null 2>&1 \
        && dc_claude_name "${DC_CLAUDE_HOME:-$HOME/.claude}" "$LIB_CALLER_ID" 2> /dev/null ) || LIB_CALLER_NAME=
}

# lib_carrier_row <run-json-in> <run-json-out> <carrier-name> <time>: a
# carry's Run section with the carrier's own coordinator row, as a `--run
# coordinator` write would leave it (LIB_COORD_ROW_JQ), so the row lands with
# the copy and the driver check passes every write after it. Done only when
# the name is set, is a worker the schema accepts as a coordinator row's
# value (check_worker), and the section holds a coordinator row naming anyone
# else. Returns 0 when <out> holds the changed section, 1 when nothing
# changes (<out> not written), 2 when <in> isn't a JSON array.
lib_carrier_row() {
    [ -n "$3" ] || return 1
    jq -e 'type == "array"' "$1" > /dev/null 2>&1 || return 2
    jq -n -L "$HERE" --arg w "$3" 'include "state-schema"; $w | check_worker' > /dev/null 2>&1 || return 1
    jq -e --arg w "$3" '([.[] | select(.key == "coordinator") | .value][0] // "") as $a | $a != "" and $a != $w' "$1" > /dev/null 2>&1 \
        || return 1
    jq -c --arg v "$3" --arg b "$3" --arg t "$4" "{run: .} | $LIB_COORD_ROW_JQ | .run" "$1" > "$2" 2> /dev/null || return 2
}

# lib_driver_check: refuse (exit 10, one stderr line, nothing on stdout) a
# write from a Claude session that isn't the record's driver
# (docs/designs/DESIGN-coordinator-standing-rule-provenance.md, the driver
# check). It reads record/meta and the Run coordinator row of the session
# --session names, from this koto store, and decides in this order:
#   (a) no record/meta at all passes: a fresh seed;
#   (b) a record/meta that can't be read, or a `driver` key holding anything
#       but a Claude session id, refuses;
#   (c) no caller id (CLAUDE_CODE_SESSION_ID unset or not of an id's shape)
#       passes;
#   (d) a recorded driver must be the caller, or the write is refused;
#   (e) with no driver, the coordinator row is read (a row that can't be read
#       refuses as (b)), and the write is refused only when the row names
#       someone and the caller's name reads and differs from it, the opener's
#       own test of whose run it is.
# lib_write_guard runs it last; state-entry.sh runs it before it posts. A
# refusal ends "nothing was written", or LIB_DRIVER_TAIL when the caller set
# it: state-stored-set.sh does, for the entries it posts after its write.
lib_driver_check() {
    local s=${SESSION:-} d drv row
    [ -n "$s" ] || { echo "$PROG: --session is required" >&2; exit 64; }
    d=$(mktemp -d "${TMPDIR:-/tmp}/state-driver.XXXXXX") || _lib_driver_unread "$s" "no scratch directory"
    rs_key "$s" record/meta "$d/meta"
    case $? in
        0) ;;
        1) rm -rf "$d"; return 0 ;;
        *) _lib_driver_unread "$s" "its record/meta couldn't be read: $(lib_scrub < "$d/meta.err" | tr -s '\n\t' '  ')" "$d" ;;
    esac
    drv=$(jq -r --arg re "$RE_CLAUDE_ID" 'if type != "object" then error("not an object")
        elif has("driver") | not then ""
        elif (.driver | type) == "string" and (.driver | test($re)) then .driver
        else error("not an id") end' "$d/meta" 2> /dev/null) \
        || _lib_driver_unread "$s" "its record/meta driver isn't a Claude session id" "$d"
    lib_caller
    if [ -z "$LIB_CALLER_ID" ]; then rm -rf "$d"; return 0; fi
    if [ -n "$drv" ]; then
        rm -rf "$d"
        [ "$drv" = "$LIB_CALLER_ID" ] && return 0
        echo "$PROG: refused: driver: $s is driven by Claude session $drv, not this one ($LIB_CALLER_ID); ${LIB_DRIVER_TAIL:-nothing was written}" >&2
        exit 10
    fi
    rs_key "$s" record/run "$d/run"
    case $? in
        0) row=$(jq -r 'if type != "array" then error("not an array")
                else ([.[] | select(.key == "coordinator") | .value][0] // "")
                    | if type == "string" then . else error("not a string") end end' "$d/run" 2> /dev/null) \
               || _lib_driver_unread "$s" "its coordinator row isn't readable" "$d" ;;
        1) row= ;;
        *) _lib_driver_unread "$s" "its coordinator row couldn't be read: $(lib_scrub < "$d/run.err" | tr -s '\n\t' '  ')" "$d" ;;
    esac
    rm -rf "$d"
    [ -n "$row" ] && [ -n "$LIB_CALLER_NAME" ] && [ "$row" != "$LIB_CALLER_NAME" ] || return 0
    echo "$PROG: refused: driver: $s has no driver and its coordinator row names $row, not this Claude session ($LIB_CALLER_NAME, $LIB_CALLER_ID); ${LIB_DRIVER_TAIL:-nothing was written}. When this session should drive the run, take it over: run coordinate-open.sh again with the same invocation, from a new args file" >&2
    exit 10
}
# _lib_driver_unread <session> <reason> [<scratch dir>]: the driver check's
# refusal of a driver it couldn't read.
_lib_driver_unread() {
    [ -z "${3:-}" ] || rm -rf "$3"
    echo "$PROG: refused: driver: $1's driver couldn't be read (${2%% }); ${LIB_DRIVER_TAIL:-nothing was written}" >&2
    exit 10
}

# lib_dispatched: has this run entered `dispatch`? Without a session (a test
# with overrides only) the answer is no.
lib_dispatched() {
    [ -n "$SESSION" ] || return 1
    bash "$HERE/coord-log.sh" entered --session "$SESSION" --state dispatch > /dev/null 2>&1
    local rc=$?
    [ $rc -eq 2 ] && lib_die2 "cannot read the session log"
    return $rc
}

# lib_drop_disposed <json-in> <json-out>: drop Deferrals rows already filed or
# closed. Carried rows and open rows stay. Returns 0 when a row was dropped.
lib_drop_disposed() {
    jq '.deferrals |= map(select((.disposition | startswith("filed ") or startswith("closed:")) | not))' "$1" > "$2" || lib_die2 "jq failed"
    [ "$(jq '.deferrals | length' "$1")" != "$(jq '.deferrals | length' "$2")" ]
}

lib_now() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# ---- reads run together ------------------------------------------------------
# A check with reads that don't wait on each other starts them as background
# jobs and takes each answer where it read it before, so its verdict, output
# and exit code are what the reads made one after another give. On a loaded
# host each koto call can cost seconds, and one after another they outrun
# koto's 30-second action limit (shirabe#1406).
#
# lib_job_start <dir> <name> <command...>: run the command as a background
# job, its stdout in <dir>/<name>.out and its stderr in <dir>/<name>.err.
# LIB_JOBS keeps `<name>:<pid>` for each job not yet waited for.
LIB_JOBS=
lib_job_start() {
    local d=$1 n=$2
    shift 2
    "$@" < /dev/null > "$d/$n.out" 2> "$d/$n.err" &
    LIB_JOBS="$LIB_JOBS $n:$!"
}

# lib_job_wait <name>: wait for the job and set JOB_RC to its exit status.
lib_job_wait() {
    local p=${LIB_JOBS#* "$1":}
    p=${p%% *}
    JOB_RC=0
    wait "$p" || JOB_RC=$?
    LIB_JOBS=${LIB_JOBS/ "$1:$p"/}
}

# lib_jobs_stop: stop every background job the shell started, recorded in
# LIB_JOBS or not, and wait for each to go. A check ends with it, so a read
# past the verdict it reached, or one still out when the check is killed,
# starts nothing more and is gone before the check removes its temporary
# directory. The shell's own job table covers a job that lib_job_start forked
# but hadn't recorded yet when a signal ran the EXIT trap (shirabe#1695). Only
# the job itself is signalled: a koto call it had already started runs to its
# end, writing only to the files it already holds open, which the removal
# unlinks.
lib_jobs_stop() {
    local j p
    for j in $LIB_JOBS; do kill "${j#*:}" 2> /dev/null; done
    for j in $LIB_JOBS; do wait "${j#*:}" 2> /dev/null; done
    p=$(jobs -p)
    [ -z "$p" ] || kill $p 2> /dev/null
    wait 2> /dev/null
    LIB_JOBS=
}

# lib_run_stamp: RUN, the run's own stamp, the UTC time in the session's name
# (coordinate-<slug>-<YYYYMMDDTHHMMSSZ>, one per run). Every Decisions stamp
# starts with it, so a write keyed on a log sequence is never mistaken for
# another run's: sequences restart with each run, the record outlives them.
lib_run_stamp() {
    RUN=${SESSION##*-}
    [[ $RUN =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || lib_die2 "the session's name carries no run stamp: $SESSION"
}

# lib_log_readable: the session's log is there and in a schema coord-log.sh
# knows. A check calls it before its first GitHub read, so a run whose log
# can't be read reads nothing; every event it needs comes through coord-log.sh.
lib_log_readable() {
    bash "$HERE/coord-log.sh" count --session "$SESSION" > /dev/null
}

# lib_unit <before-seq> <event> <holdings-fn>: set UNIT to the dispatch topic
# of the unit the run's latest arrival names (coord-log.sh unit, with
# --before and --event when given). On the message path that is the wait
# evidence's unit. On the leg path (wait_leg, then take_report) the hub's
# evidence carries no unit, so the unit is the one Holdings row whose Return
# path is the `leg <request>:<leg>` coord-log.sh prints; <holdings-fn> is a
# function printing the Holdings rows as a JSON array, called only then (it
# may exit the script on a failed read). On the leg path UNIT_LEG is that
# leg and LEG_ROWS how many rows carry it (both empty otherwise). Returns 0
# UNIT set; 1 no arrival, or evidence whose unit is empty; 3 an arrival
# naming no unit (not a topic, or a leg no single row carries). Exits 2 on a
# read failure.
lib_unit() {
    local before=$1 event=$2 fn=$3 out rc rows n
    UNIT= UNIT_LEG= LEG_ROWS=
    set --
    [ -n "$before" ] && set -- --before "$before"
    [ -n "$event" ] && set -- "$@" --event "$event"
    out=$(bash "$HERE/coord-log.sh" unit --session "$SESSION" "$@" 2> /dev/null)
    rc=$?
    case $rc in 0) ;; 1|3) return $rc ;; *) lib_die2 "cannot read the session log" ;; esac
    case "$out" in
        "topic ") return 1 ;;
        "topic "*) UNIT=${out#topic } ;;
        "leg "*)
            rows=$("$fn") || exit 2
            n=$(printf '%s' "$rows" | jq --arg l "$out" '[.[] | select(.return_path == $l)] | length') || lib_die2 "the Holdings rows are not JSON"
            UNIT_LEG=$out LEG_ROWS=$n
            [ "$n" = 1 ] && UNIT=$(printf '%s' "$rows" | jq -r --arg l "$out" '.[] | select(.return_path == $l) | .worker')
            ;;
    esac
    [[ $UNIT =~ $RE_TOPIC ]] || { UNIT=; return 3; }
}

# lib_run_found: 0 when the run has a found record, its find's sealed token
# (coord-log.sh run-facts), or when the facts came from the test override
# flags. Returns 1 when the run has no found record; exits 2 on a read failure.
lib_run_found() {
    [ "$OVERRIDE" = 1 ] && return 0
    bash "$HERE/coord-log.sh" run-facts --session "$SESSION" > /dev/null 2>&1
    case $? in
        0) return 0 ;;
        1) return 1 ;;
        *) lib_die2 "cannot read the run's facts" ;;
    esac
}

# lib_record_name: how a diagnostic names the record: the session that holds it.
lib_record_name() {
    printf 'session %s' "${RS_SESSION:-${SESSION:-}}"
}

# ---- the turn's and the close-outs' reads -----------------------------------

# lib_default_branch: set DEFAULT_BRANCH from the host. Returns 2 on a failed read.
lib_default_branch() {
    DEFAULT_BRANCH=$(gh api --method GET "repos/$REPO" --jq .default_branch 2> /dev/null < /dev/null) || return 2
    [[ $DEFAULT_BRANCH =~ ^[A-Za-z0-9._/-]+$ ]] || return 2
}

# lib_b64d <in> <out>: decode base64, ignoring line breaks and spaces (GitHub
# wraps it in lines). GNU decodes with -d, older macOS with -D.
lib_b64d() {
    tr -d '\n\r ' < "$1" > "$1.flat"
    base64 -d < "$1.flat" > "$2" 2> /dev/null || base64 -D < "$1.flat" > "$2" 2> /dev/null
}

# lib_file_at <path> <ref> <out> [<owner/repo>]: a file's bytes at a ref in the
# repository (the host, $REPO, when not given), through the contents API.
# Returns 0 read, 1 absent (404), 2 a read or decode failed.
lib_file_at() {
    if ! gh api --method GET "repos/${4:-$REPO}/contents/$1?ref=$2" --jq .content > "$3.b64" 2> "$3.err" < /dev/null; then
        grep -q 'HTTP 404' "$3.err" && return 1
        return 2
    fi
    lib_b64d "$3.b64" "$3" || return 2
}

# lib_roadmap_path: check ROADMAP's closed shape (docs/roadmaps/.../ROADMAP-*.md,
# no `..`). Exits 64 otherwise.
lib_roadmap_path() {
    local re='^docs/roadmaps/([A-Za-z0-9._-]+/)*ROADMAP-[A-Za-z0-9._-]+\.md$'
    [[ $ROADMAP =~ $re ]] || { echo "$PROG: the roadmap path is not docs/roadmaps/.../ROADMAP-<name>.md" >&2; exit 64; }
    case "$ROADMAP" in *..*) echo "$PROG: the roadmap path holds .." >&2; exit 64 ;; esac
}

# lib_roadmap_at <ref> <out>: the roadmap's bytes at a ref of the host. A
# roadmap set Done can move to a done/ directory beside the one the run opened
# it in (docs/roadmaps/ROADMAP-x.md to docs/roadmaps/done/ROADMAP-x.md), as a
# host's lifecycle check may ask, and the pull request that finishes the
# roadmap is the one that moves it. So the opening path, $ROADMAP, is read
# first, and ROADMAP_DONE, its done/ path, only when the opening path is
# absent; a roadmap opened under done/ has no second path. ROADMAP_READ names
# the path read last, the one a failed read's diagnostic names. Returns as
# lib_file_at does: 0 read, 1 absent at every path, 2 a read or decode failed.
lib_roadmap_at() {
    local rc
    ROADMAP_READ=$ROADMAP
    ROADMAP_DONE="${ROADMAP%/*}/done/${ROADMAP##*/}"
    case "${ROADMAP%/*}" in */done) ROADMAP_DONE= ;; esac
    lib_file_at "$ROADMAP" "$1" "$2"
    rc=$?
    [ "$rc" = 1 ] && [ -n "$ROADMAP_DONE" ] || return "$rc"
    ROADMAP_READ=$ROADMAP_DONE
    lib_file_at "$ROADMAP_DONE" "$1" "$2"
}

# lib_roadmap_where: how a diagnostic names where lib_roadmap_at looked for
# the roadmap: the opening path, and its done/ path when it has one.
lib_roadmap_where() {
    if [ -n "${ROADMAP_DONE:-}" ]; then printf '%s (or %s)' "$ROADMAP" "$ROADMAP_DONE"; else printf '%s' "$ROADMAP"; fi
}

# lib_roadmap_words <roadmap.md>: RM_SCHEMA, the roadmap's `schema:` as
# milestone.sh schema reads it, and RM_SECTION and RM_WORD, its items section
# and the word of its classic headings: `Milestones` and `Milestone` on
# roadmap/v3 and roadmap/v4, `Features` and `Feature` on any other (v1, v2,
# none). A reader takes only its version's pair, so a v3 roadmap's
# `## Features` section or `### Feature 3:` heading is no item, and the same
# holds for `## Milestones` and `### Milestone 3:` on v2, as shirabe-validate
# reads them.
lib_roadmap_words() {
    RM_SCHEMA=$(bash "$HERE/milestone.sh" schema "$1" 2> /dev/null)
    case "$RM_SCHEMA" in
        roadmap/v3|roadmap/v4) RM_SECTION=Milestones RM_WORD=Milestone ;;
        *) RM_SECTION=Features RM_WORD=Feature ;;
    esac
}

# The milestone status table, skills/roadmap/references/milestone-statuses.json,
# the one definition of what each Status word means; shirabe-validate embeds
# the same file (crates/shirabe-validate/src/statuses.rs). Per schema family
# (`v1-v3`, `v4`) it maps each status to its spellings and four properties:
# satisfies (meets a dependency), closes (counts toward the roadmap closing),
# takes_work (can be offered as work) and renders ({struck, class}). Any
# status no entry spells is the table's `open` entry. No script here compares
# status words itself; each asks these properties.
#
# STATUS_TABLE is the table as compact JSON once loaded; STATUS_TABLE_FILE the
# path it is loaded from, beside the scripts in the same plugin.
STATUS_TABLE=
STATUS_TABLE_FILE="$HERE/../../roadmap/references/milestone-statuses.json"
if [ -d "${STATUS_TABLE_FILE%/*}" ]; then
    STATUS_TABLE_FILE="$(cd "${STATUS_TABLE_FILE%/*}" && pwd)/${STATUS_TABLE_FILE##*/}"
fi

# JQ_STATUS: the jq defs status_entry($t; $fam), the table entry a Status
# value reads as, and status_props($t; $fam), its four properties. A value
# reads as the entry with a spelling it opens: the spelling, then its end or
# a character other than a letter, digit or hyphen, case-sensitive, so
# `Done -- shipped in #12` is Done and `Doneness`, `Done-ish` and `done` fall
# to open. Prefix it to a jq program that calls them, with the table as $t.
JQ_STATUS='def status_entry($t; $fam): . as $s
        | ([($t.schemas[$fam] // {}) | to_entries[] | .value
            | select(any(.spellings[]; . as $w | ($s | startswith($w))
                and ((($s | length) == ($w | length)) or ($s[($w | length):(($w | length) + 1)] | test("^[^A-Za-z0-9-]")))))][0])
          // $t.open;
    def status_props($t; $fam): status_entry($t; $fam) | {satisfies, closes, takes_work, renders};'

# lib_status_load: load the status table into STATUS_TABLE, once. A missing
# file, one jq can't parse, a `version` other than 1, or a table without the
# shape the readers ask (both families, `open`, each entry's spellings and
# properties) is refused: the message names the file, on stderr prefixed by
# PROG, and the return is 2. A coordinator that can't read the statuses
# doesn't guess them.
lib_status_load() {
    [ -z "$STATUS_TABLE" ] || return 0
    local f=$STATUS_TABLE_FILE v
    if [ ! -f "$f" ]; then
        echo "${PROG:-state-common}: the milestone status table $f is missing" >&2
        return 2
    fi
    if ! v=$(jq -r '.version | tostring' "$f" 2> /dev/null); then
        echo "${PROG:-state-common}: the milestone status table $f is not JSON jq can read" >&2
        return 2
    fi
    if [ "$v" != 1 ]; then
        echo "${PROG:-state-common}: the milestone status table $f has version $v; this script reads version 1" >&2
        return 2
    fi
    if ! STATUS_TABLE=$(jq -c -e '
            def props: type == "object" and (.satisfies | type) == "boolean" and (.closes | type) == "boolean"
                and (.takes_work | type) == "boolean" and (.renders | type) == "object"
                and (.renders.struck | type) == "boolean" and ((.renders.class | type) | IN("string", "null"));
            def entry: props and (.spellings | type) == "array" and (.spellings | length) > 0
                and all(.spellings[]; type == "string" and length > 0);
            if (.schemas | type) == "object"
                and all(.schemas["v1-v3"], .schemas.v4; type == "object" and length > 0 and all(.[]; entry))
                and (.open | props)
            then . else false end' "$f" 2> /dev/null); then
        STATUS_TABLE=
        echo "${PROG:-state-common}: the milestone status table $f does not have the shape this script reads" >&2
        return 2
    fi
}

# lib_status: lib_status_load, or stop the script (exit 2) with its message.
# A script that reads statuses calls it before any read or write, so a table
# it can't read stops it having written nothing.
lib_status() { lib_status_load || exit 2; }

# lib_status_family <schema>: the table's family for a roadmap's `schema:`
# value, `v4` for roadmap/v4 and `v1-v3` for any other (v1, v2, v3, none).
lib_status_family() {
    case "$1" in roadmap/v4) printf 'v4\n' ;; *) printf 'v1-v3\n' ;; esac
}

# lib_status_prop <schema> <status> <property>: one property of a Status
# value on a roadmap of that schema: `true` or `false` for satisfies, closes
# and takes_work, the {struck, class} object as compact JSON for renders.
# Returns 2 when the table can't be loaded, 64 for another property.
lib_status_prop() {
    case "$3" in satisfies|closes|takes_work|renders) ;; *) echo "${PROG:-state-common}: no status property $3" >&2; return 64 ;; esac
    lib_status_load || return
    jq -n -r --argjson t "$STATUS_TABLE" --arg fam "$(lib_status_family "$1")" --arg s "$2" --arg p "$3" \
        "$JQ_STATUS"'$s | status_entry($t; $fam) | .[$p] | if type == "object" then tojson else tostring end'
}

# lib_status_move <status> <trigger>: the Status word a roadmap/v4 milestone
# reading <status> moves to on <trigger> (finished, verified, changes-needed,
# reopen, drop), as the table's v4 transition list gives it, printed as the
# table spells it. <status> is first read as the status it names (the v4
# entry whose spelling it opens, or the open spelling it opens, so
# `In progress -- the loader` is In progress); a move the list doesn't hold,
# from that status on that trigger, returns 1 and prints nothing, and so does
# a <status> that names no status at all. Returns 2 when the table can't be
# loaded or its transitions aren't a list of {from, to, trigger}. Only v4 has
# transitions; v1 to v3 roadmaps never ask.
lib_status_move() {
    lib_status_load || return
    local to
    to=$(jq -n -r --argjson t "$STATUS_TABLE" --arg s "$1" --arg g "$2" '
        def opens($w): . as $s | ($s | startswith($w))
            and ((($s | length) == ($w | length)) or ($s[($w | length):(($w | length) + 1)] | test("^[^A-Za-z0-9-]")));
        ($t.transitions.v4 // null) as $moves
        | if ($moves | type) != "array"
             or any($moves[]; (.from | type) != "array" or (.to | type) != "string" or (.trigger | type) != "string")
          then error("transitions") else . end
        | ([($t.schemas.v4 | to_entries[] | select(any(.value.spellings[]; . as $w | $s | opens($w))) | .key),
            ($t.open.spellings[] | select(. as $w | $s | opens($w)))][0] // "") as $from
        | if $from == "" then "" else
            ([$moves[] | select(.trigger == $g and any(.from[]; . == $from)) | .to][0] // "") end' 2> /dev/null) \
        || { echo "${PROG:-state-common}: the milestone status table $STATUS_TABLE_FILE has no v4 transition list this script reads" >&2; return 2; }
    [ -n "$to" ] || return 1
    printf '%s\n' "$to"
}

# JQ_TAG_KEY: the jq def `tag_key`, a tag's key, through which every match of
# a unit to a roadmap heading compares (a holding, a landed row, a Work row,
# a verdict, goal-fit or failure entry, a follow-up, an amendment, a
# reopen, a pause's or go-ahead's On): `ms:<N>` for exactly `Feature <N>` or `Milestone <N>` (one space,
# the decimal digits as written, nothing after them, case-sensitive), so a
# record written under `Feature 2` matches the heading `Milestone 2`; any
# other text is its own key. The key is a string: `Feature 03` keys `ms:03`
# and matches no `Milestone 3`, `feature 2` and `AB1` are themselves, and
# `#3` (an issue) is never `ms:3`. lib_tag_key below and milestone.sh
# ms_tag_key are the bash ones, with the same rule. Prefix it to a jq program
# that calls tag_key.
JQ_TAG_KEY='def tag_key: if type == "string" and test("\\A(Feature|Milestone) [0-9]+\\z") then "ms:" + .[(index(" ") + 1):] else . end;'

# lib_tag_key <tag>: the tag's key, as JQ_TAG_KEY's tag_key gives it.
lib_tag_key() {
    local re='^(Feature|Milestone) ([0-9]+)$'
    if [[ $1 =~ $re ]]; then printf 'ms:%s\n' "${BASH_REMATCH[2]}"; else printf '%s\n' "$1"; fi
}

# lib_heading_tag <tag>: TAG as the roadmap read by lib_roadmap_words spells
# its heading: `<RM_WORD> <N>` for `Feature <N>` or `Milestone <N>`, TAG
# itself otherwise. Call lib_roadmap_words first.
lib_heading_tag() {
    local re='^(Feature|Milestone) ([0-9]+)$'
    if [[ $1 =~ $re ]]; then printf '%s %s\n' "$RM_WORD" "${BASH_REMATCH[2]}"; else printf '%s\n' "$1"; fi
}

# lib_roadmap_features <roadmap.md>: the items under the roadmap's items
# section (lib_roadmap_words: `## Milestones` on roadmap/v3 and v4,
# `## Features` otherwise), as a JSON array in source order: {number, id,
# title, status, finished, done, satisfies, closes, takes_work, renders,
# dependencies}. The picker's reading of a roadmap of any
# version, its rules applied in this order:
#   1. An item is a `### <tag>: <title>` heading whose tag is `<RM_WORD> <N>`
#      (`Feature <N>`, or `Milestone <N>` on v3) or `<PREFIX><N>` with an
#      optional lower-case letter (`AB10a`); any other `### ` heading ends the
#      item before it. Items are numbered by position, as shirabe-validate
#      numbers them; `id` is the tag.
#   2. The `**Status:**` value's four properties, `satisfies`, `closes`,
#      `takes_work` and `renders`, from the status table (JQ_STATUS: the
#      entry of the roadmap's family, lib_status_family of RM_SCHEMA, whose
#      spelling the value opens, else `open`). `finished` is satisfies and
#      `done` is not takes_work, kept for the readers that ask them: on v1
#      to v3 finished is Done, Shipped or Closed and done adds Dropped; on
#      v4 finished is Completed or Verified and done adds Dropped. A
#      missing Status, `Doneness` or `done` is open.
#   3. The Dependencies paragraph is the `**Dependencies:**` line and the
#      lines below it, joined with single spaces, up to a blank line, the
#      next field line or a heading. One whose first word is None names none.
#   4. A tag followed by an optional `(` and then soft, optional, preferred,
#      sequencing-preferred or `paced by` (any case) is a soft mention, and
#      only that mention goes: a bare marker is struck with its tag, so it
#      can't make rule 6 drop the sentence (`AB2 soft, AB5` still names AB5);
#      a marker in parentheses strikes the tag alone and rule 5 takes the
#      parenthetical. A hard mention of the same tag elsewhere still counts.
#   5. Parenthesised text goes, innermost pair first, replaced by nothing so
#      `Features 1 (x), 2 and 3` still reads as one list (at most 20 passes;
#      an unbalanced paren stays rather than loop).
#   6. The rest splits into sentences at `.` or `;` and whitespace; one
#      whose first word is soft (any case) goes.
#   7. What is left names `Feature N`, `Features N, M and K` and `F<N>`
#      (the item tagged `Feature N` when there is one, else the Nth item),
#      and every whole word equal to another item's tag. Soft mentions, the
#      item itself and tags no item carries are not dependencies. On a
#      roadmap/v3 or roadmap/v4 roadmap only, `Milestone N` and `Milestones N, M and K`
#      name items too, and either word's N is the item tagged `Milestone N`
#      when there is one, else the Nth item; rules 4 and 7 read `milestone`
#      beside `feature` there. On v1 and v2 a `milestone 3` in prose (a
#      free-prose roadmap mentions one in passing) names nothing.
# `dependencies` is those positions, ascending, each once. A paragraph over
# 4096 bytes fails the read: non-zero, the item's tag on stderr, prefixed by
# the caller's PROG. So does a status table lib_status_load refuses.
lib_roadmap_features() {
    local tsv
    lib_status_load || return
    lib_roadmap_words "$1"
    # LC_ALL=C: length() counts bytes, and the classes are ASCII. The section
    # and word are from lib_roadmap_words' closed set, never the roadmap's text.
    tsv=$(tr -d '\r' < "$1" | RF_SECTION="$RM_SECTION" RF_WORD="$RM_WORD" LC_ALL=C awk -v prog="${PROG:-state-common}" '
        BEGIN { sect = "## " ENVIRON["RF_SECTION"]; headre = "^(" ENVIRON["RF_WORD"] " [0-9]+|[A-Za-z]+[0-9]+[a-z]?): " }
        function flush() {
            if (have) {
                gsub(/\t/, " ", title); gsub(/\t/, " ", status); gsub(/\t/, " ", deps)
                # exit still runs END; `failed` keeps END from flushing again.
                if (length(deps) > 4096) {
                    printf "%s: %s: the Dependencies paragraph is over 4096 bytes\n", prog, id > "/dev/stderr"
                    failed = 1; exit 3
                }
                printf "%d\t%s\t%s\t%s\t%s\n", n, id, title, status, deps
            }
            have = 0; indeps = 0
        }
        /^## / { if (infeat) { flush(); infeat = 0 } s = $0; sub(/[ \t]+$/, "", s); if (s == sect) infeat = 1; next }
        !infeat { next }
        indeps && (/^[ \t]*$/ || /^\*\*[A-Z][A-Za-z ]*:\*\*/ || /^#+([ \t]|$)/) { indeps = 0 }
        indeps { s = $0; sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s); deps = (deps == "" ? s : deps " " s); next }
        /^### / {
            flush()
            line = substr($0, 5)
            if (match(line, headre)) {
                n++; have = 1
                id = substr(line, 1, RLENGTH - 2); title = substr(line, RLENGTH + 1)
                status = ""; deps = ""
            }
            next
        }
        have && /^\*\*Status:\*\*/ { s = $0; sub(/^\*\*Status:\*\*[ \t]*/, "", s); sub(/[ \t]+$/, "", s); status = s; next }
        have && /^\*\*Dependencies:\*\*/ { s = $0; sub(/^\*\*Dependencies:\*\*[ \t]*/, "", s); sub(/[ \t]+$/, "", s); deps = s; indeps = 1; next }
        END { if (infeat && !failed) flush() }') || return
    # The words dependency prose reads: `feature` everywhere, and `milestone`
    # beside it on v3 and v4 only. RM_WORD is lib_roadmap_words' closed set.
    local word='feature' words='features?'
    if [ "$RM_WORD" = Milestone ]; then word='feature|milestone' words='features?|milestones?'; fi
    printf '%s\n' "$tsv" | jq -R -s -c --arg w "$word" --arg ws "$words" --arg cw "$RM_WORD" \
        --argjson st "$STATUS_TABLE" --arg fam "$(lib_status_family "$RM_SCHEMA")" "$JQ_STATUS"'split("\n") | map(select(. != "") | split("\t"))
        | map(.[1]) as $ids | length as $count
        # num: `Feature N` or `F<N>` (and `Milestone N` on v3 and v4), the item
        # tagged `<the version'"'"'s word> N`, else the Nth.
        | def num($n): ($ids | index("\($cw) \($n)")) as $i
            | if $i != null then $i + 1 elif $n >= 1 and $n <= $count then $n else empty end;
          def tag($t): range(0; $count) | select($ids[.] == $t) | . + 1;
          def named: (scan("\\b(?i:" + $ws + ") ([0-9]+(?:(?:,? and |, | & )[0-9]+)*)") | .[0] | scan("[0-9]+") | tonumber | num(.)),
              (scan("\\bF([0-9]+)\\b") | .[0] | tonumber | num(.)),
              (scan("[A-Za-z0-9]+") | tag(.));
          # A soft mark in parentheses strikes only the tag: the parenthetical
          # is left whole for rule 5. A bare mark goes with its tag.
          def desoft: gsub("\\b((?i:" + $w + ") [0-9]+|[A-Za-z]+[0-9]+[a-z]?)(?=\\s*\\(\\s*(?i:soft|optional|preferred|sequencing-preferred|paced by)\\b)"; "")
              | gsub("\\b((?i:" + $w + ") [0-9]+|[A-Za-z]+[0-9]+[a-z]?)\\s*(?i:soft|optional|preferred|sequencing-preferred|paced by)\\b"; "");
          # The space a removed parenthetical leaves before `,` goes too, so
          # `Features 2 (x), 3 and 4` stays one list.
          def unparen: reduce range(20) as $_ (.; if test("\\([^()]*\\)") then gsub("\\([^()]*\\)"; "") else . end)
              | gsub("\\s+(?<p>[,;])"; "\(.p)");
          def deps($p; $self): if ($p | test("^None([^A-Za-z0-9]|$)")) then [] else
              ([$p | desoft | unparen | splits("[.;]\\s+") | select(test("^\\s*(?i:soft)\\b") | not) | named] | unique)
              - [$self] end;
        map((.[3] | status_props($st; $fam)) as $p
            | {number: (.[0] | tonumber), id: .[1], title: (.[2] | .[0:120]), status: (.[3] | .[0:60]),
               finished: $p.satisfies, done: ($p.takes_work | not),
               satisfies: $p.satisfies, closes: $p.closes, takes_work: $p.takes_work, renders: $p.renders,
               dependencies: deps(.[4] // ""; .[0] | tonumber)})'
}

# lib_pr_link <cell>: split a Pull request cell `[#n](https://github.com/o/r/pull/n)`
# into LINK_REPO and LINK_NUM. Returns 1 when the cell isn't that shape or the
# two numbers differ. The one bash parser of the cell; state-schema.jq's
# pr_link is the jq one, with the same grammar.
lib_pr_link() {
    local re='^\[#([0-9]+)\]\(https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/([0-9]+)\)$'
    LINK_REPO= LINK_NUM=
    [[ $1 =~ $re ]] || return 1
    [ "${BASH_REMATCH[1]}" = "${BASH_REMATCH[3]}" ] || return 1
    LINK_REPO=${BASH_REMATCH[2]}
    LINK_NUM=${BASH_REMATCH[1]}
    [[ $LINK_NUM =~ $RE_NUM ]]
}

# lib_pr_ref <ref>: split a pull request as a report names it, its URL
# `https://github.com/o/r/pull/n` (one trailing `/` allowed) or `o/r#n`, into
# LINK_REPO and LINK_NUM. Returns 1 on any other shape.
lib_pr_ref() {
    local url='^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/([1-9][0-9]*)/?$'
    local short='^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#([1-9][0-9]*)$'
    LINK_REPO= LINK_NUM=
    [[ $1 =~ $url ]] || [[ $1 =~ $short ]] || return 1
    LINK_REPO=${BASH_REMATCH[1]}
    LINK_NUM=${BASH_REMATCH[2]}
}

# lib_report_pr: set REPORT_PR to the pull request the run's latest report
# names, as it names it; empty when it names none. Call it after lib_unit ""
# report, whose UNIT_LEG says which path the report came by. On the leg path
# it is the `pr` of the result koto holds for that leg, promoted by the
# worker's own session: koto's record, never the worker_report text. On the
# message path it is the `pull_request` field of the latest `wait` evidence
# whose event is report or progress, the arrival lib_unit read. A value that isn't a
# string is kept as JSON, so it fails lib_pr_ref rather than reading as none.
# Exits 2 on a failed read.
lib_report_pr() {
    local leg req out rc
    REPORT_PR=
    if [ -n "$UNIT_LEG" ]; then
        leg=${UNIT_LEG#leg }
        req=${leg%%:*}
        leg=${leg#*:}
        out=$("$KOTO" request get "$req" < /dev/null 2> /dev/null) || lib_die2 "cannot read request $req"
        REPORT_PR=$(printf '%s' "$out" | jq -r --arg l "$leg" '
            (.request // .) | .legs[$l] // empty
            | select(.disposition == "resolved" and .result_source == "promoted")
            | .result.payload | if type == "object" then .pr else null end
            | if . == null then "" elif type == "string" then . else tojson end') \
            || lib_die2 "koto's record of request $req is not JSON"
    else
        out=$(bash "$HERE/coord-log.sh" evidence --session "$SESSION" --state wait --where 'event=report|progress' 2> /dev/null)
        rc=$?
        case $rc in 0) ;; 1) return 0 ;; *) lib_die2 "cannot read the session log" ;; esac
        REPORT_PR=$(printf '%s' "$out" | jq -r '.fields.pull_request
            | if . == null then "" elif type == "string" then . else tojson end') || lib_die2 "the wait evidence is not JSON"
    fi
    # Surrounding blanks are how a person types it, not part of the name.
    REPORT_PR=$(printf '%s' "$REPORT_PR" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')
}

# LIB_ARRIVAL_EVENTS: the wait events that tell a unit it has new state to
# verify: a worker's report, a leg's arrival, and a director's hold or lift
# message (docs/designs/DESIGN-director-alignment-review.md). Named once, as a
# coord-log.sh --where alternation; every other event that carries a unit
# (progress, merged, a quiet tick, a retire) keeps the meaning it has.
LIB_ARRIVAL_EVENTS='report|leg|director-hold'

# lib_unreported_arrival: did the run's latest arrival (wait evidence whose
# event is in LIB_ARRIVAL_EVENTS) come after its latest entry into
# report_facts? A report and a leg pass report_facts on their way to verify;
# an arrival that carried no report doesn't, so the report_facts capture is an
# older report's. Returns 0 with ARRIVAL_UNIT set to its `unit` evidence
# (empty when it named none); 1 when the latest arrival went through
# report_facts, or there is none. Exits 2 on a failed read.
lib_unreported_arrival() {
    local ev ent rc seq
    ARRIVAL_UNIT=
    ev=$(bash "$HERE/coord-log.sh" evidence --session "$SESSION" --state wait --where "event=$LIB_ARRIVAL_EVENTS" 2> /dev/null)
    rc=$?
    case $rc in 0) ;; 1) return 1 ;; *) lib_die2 "cannot read the session log" ;; esac
    ent=$(bash "$HERE/coord-log.sh" entry --session "$SESSION" --state report_facts 2> /dev/null)
    rc=$?
    case $rc in 0) ;; 1) ent=0 ;; *) lib_die2 "cannot read the session log" ;; esac
    seq=$(printf '%s' "$ev" | jq -r '.seq') || lib_die2 "the wait evidence is not JSON"
    [[ $seq =~ ^[0-9]+$ ]] || lib_die2 "the wait evidence has no sequence"
    [ "$seq" -gt "${ent%% *}" ] || return 1
    ARRIVAL_UNIT=$(printf '%s' "$ev" | jq -r '.fields.unit // "" | tostring') || lib_die2 "the wait evidence is not JSON"
    return 0
}

# lib_in_scope <repo> <holdings-json-file>: is <repo> the host ($REPO) or the
# Repo of a Holdings row? Compared case-insensitively. The scope a report's
# pull request must be in.
lib_in_scope() {
    jq -e --arg r "$1" --arg h "$REPO" '($r | ascii_downcase) as $l
        | ($l == ($h | ascii_downcase)) or any(.[]; (.repo | ascii_downcase) == $l)' "$2" > /dev/null
}

# lib_pr_held <repo> <number> <topic> <holdings-json-file>: does a Holdings row
# other than <topic>'s link <repo>#<number>? Such a pull request's owner is
# ambiguous, so it is reported, never adopted.
lib_pr_held() {
    jq -e -L "$HERE" --arg r "$1" --arg n "$2" --arg t "$3" 'include "state-schema";
        any(.[]; .worker != $t and ((.pull_request // "" | pr_link) as $p
            | $p != null and $p.number == $n and ($p.repo | ascii_downcase) == ($r | ascii_downcase)))' "$4" > /dev/null
}

# lib_row_merged <row-json>: the row's merge was confirmed and it waits for
# its worker's teardown: a Verified head kept and the Pull request cell
# blank, which only the cleared cell after a confirmed merge writes
# (state-confirm.sh; state-holding.sh's header keeps the rule). The record's
# rule, which the quiet check reads; the handover reads it only beside
# lib_worker_finished, since a worker that goes on to its unit's next pull
# request carries the same pair while it is live. pick and dispatch_check
# read lib_parked instead, which also counts a holding as merged for the cap
# when GitHub reads its linked pull request merged (lib_link_merge_frees).
# Reconcile's report reads the same row more narrowly, as merged only when
# every pull request on its branch is merged, because it reports what it
# measured.
lib_row_merged() {
    printf '%s' "$1" | jq -e '((.verified_head // "") != "") and ((.pull_request // "") == "")' > /dev/null
}

# lib_worker_finished <row-json>: has the row's worker finished, so it has
# nothing left to report? The pair lib_row_merged reads doesn't say so alone:
# a worker that goes on past its unit's first merged pull request keeps that
# Verified head and a blank Pull request cell until it links the next one
# (shirabe#2080). A leg-bound row's worker has finished when its leg is no
# longer open (resolved or abandoned), read from this host's request store
# (koto request get; KOTO_BIN names koto); a message row's when every Claude
# job of its worker on this host has finished (dispatch-common.sh
# dc_topic_stopped, under DC_CLAUDE_HOME, default $HOME/.claude). A leg this
# store doesn't hold, a failed read, or no job seen here is not finished: the
# worker is treated as live. The handover's live set and the reconcile
# report's teardown read it beside lib_row_merged; a merged row (the pair)
# whose worker has finished is merged and waiting only for its teardown.
lib_worker_finished() {
    local rp req leg out
    rp=$(printf '%s' "$1" | jq -r '.return_path // ""') || return 1
    case "$rp" in
        "leg "*)
            rp=${rp#leg }
            req=${rp%%:*} leg=${rp#*:}
            out=$("${KOTO:-${KOTO_BIN:-koto}}" request get "$req" < /dev/null 2> /dev/null) || return 1
            printf '%s' "$out" | jq -e --arg l "$leg" '(.legs[$l].disposition // "") | IN("resolved", "abandoned")' > /dev/null
            ;;
        *)
            declare -F dc_topic_stopped > /dev/null || . "$HERE/dispatch-common.sh" || return 1
            dc_topic_stopped "${DC_CLAUDE_HOME:-$HOME/.claude}" "$(printf '%s' "$1" | jq -r '.worker // ""')"
            ;;
    esac
}

# LIB_MERGE_ROW_JQ: a jq def, merge_row($re; $pr; $sha), true for the Side
# effects row a merge not confirmed adds: Action `merge`, Verified head $sha,
# and a Target naming pull request $pr of the repository $re (its name with
# dots escaped, lib_re_repo) as `o/r#n` or by its URL. A confirmed merge of
# that head settles it: state-holding.sh's write that clears the Pull request
# cell drops it, a row a takeover carried included, and state-confirm.sh's
# record step waits while one stands (shirabe#1824).
LIB_MERGE_ROW_JQ='def merge_row($re; $pr; $sha): .action == "merge" and .verified_head == $sha
    and (.target | tostring | test("(^|[^A-Za-z0-9_./-])" + $re + "#" + $pr + "([^0-9]|$)"; "i")
        or test("github\\.com/" + $re + "/(pull|issues)/" + $pr + "([^0-9]|$)"; "i"));'

# lib_re_repo <o/r>: the repository name with its dots escaped, for a regex.
lib_re_repo() { printf '%s' "$1" | sed 's/\./\\./g'; }

# lib_link_merge_frees <row-json>: may the row's linked pull request, read
# MERGED on GitHub, free its cap slot before the record confirms the merge?
# Only when its worker has nothing left for the unit: not at Phase
# scoping-ahead, whose worker still waits for its execution (send_execution
# keeps the link), and with the work-on entry point, which lands one pull
# request, or a Verified head (its finished report was verified) on any entry
# point but execute. A /deliver or /execute holding without a Verified head
# may be on a multi-pr plan whose first pull request merged while the rest
# are in flight: the first stays linked, since a report links a pull request
# only into a blank cell. An execute holding is one send_execution moved on
# from scoping ahead, keeping the scoping's Verified head and link while its
# execution runs, so its Verified head says nothing about the execution.
lib_link_merge_frees() {
    printf '%s' "$1" | jq -e '((.entry_point // "") | ltrimstr("/shirabe:")) as $ep
        | ((.phase // "") != "scoping-ahead")
        and ($ep == "work-on" or (((.verified_head // "") != "") and $ep != "execute"))' > /dev/null
}

# lib_parked <holdings-json-file> <out>: the Holdings rows as a JSON array,
# each with `parked` and `merged` set. A row is parked when it has a Verified
# head and its pull request is open and not a draft (gh pr view in the linked
# repository). A row is merged when lib_row_merged holds (a confirmed merge
# cleared the cell and keeps the row until its worker's teardown), or when
# its linked pull request reads MERGED and lib_link_merge_frees holds: a merge
# made before a handover, by a person or while no coordinator ran takes no
# slot either, though the usual path still confirms it and retires the unit.
# The pull request is read only for a row with a Verified head or one
# lib_link_merge_frees allows. A row is also marked `stopped` when its
# worker's Claude jobs on this host are all finished (dispatch-common.sh
# dc_topic_stopped, under DC_CLAUDE_HOME, default $HOME/.claude): a worker
# stopped past its handoff, say, is kept until its pull request merges, but
# nothing runs for it, so it takes no slot under the cap whatever its pull
# request's state (shirabe#1419). With no job seen here the row isn't
# stopped. The stopped mark is set beside parked and merged, not in place of
# them: it takes a row out of the active count only, and a row that is both
# stopped and parked still counts as parked. A row that is neither parked,
# merged nor stopped is active. Local
# agents never have a row, so they are never counted. Returns 2 on a failed
# read.
lib_parked() {
    local n i row vh pr st mg sp
    declare -F dc_topic_stopped > /dev/null || . "$HERE/dispatch-common.sh" || return 2
    n=$(jq length "$1") || return 2
    : > "$2.rows"
    i=0
    while [ "$i" -lt "$n" ]; do
        row=$(jq -c --argjson i "$i" '.[$i]' "$1")
        vh=$(printf '%s' "$row" | jq -r '.verified_head // ""')
        pr=$(printf '%s' "$row" | jq -r '.pull_request // ""')
        st=false mg=false
        lib_row_merged "$row" && mg=true
        if lib_pr_link "$pr" && { [ -n "$vh" ] || lib_link_merge_frees "$row"; }; then
            gh pr view "$LINK_NUM" --repo "$LINK_REPO" --json state,isDraft > "$2.pr" 2> /dev/null < /dev/null || return 2
            st=$(jq -r --arg vh "$vh" 'if $vh != "" and .state == "OPEN" and .isDraft == false then "true" else "false" end' "$2.pr") || return 2
            if jq -e '.state == "MERGED"' "$2.pr" > /dev/null && lib_link_merge_frees "$row"; then
                mg=true
            fi
        fi
        sp=false
        dc_topic_stopped "${DC_CLAUDE_HOME:-$HOME/.claude}" "$(printf '%s' "$row" | jq -r '.worker // ""')" && sp=true
        printf '%s' "$row" | jq -c --argjson p "$st" --argjson m "$mg" --argjson s "$sp" '. + {parked: $p, merged: $m, stopped: $s}' >> "$2.rows"
        i=$((i + 1))
    done
    jq -s -c '.' "$2.rows" > "$2" || return 2
}

# lib_bounds [record-json]: CAP and PARKED_BOUND from the session's variables
# (defaults 5 and 3 without a session, or when a variable is unset). Given the
# record as JSON (parsed, or state-stored-set.sh --list), a `cap` row in its Run
# section wins over CAP and a `parked-bound` row over PARKED_BOUND: a bound a
# person changed is in the record, and survives a restart that didn't pass it.
# Every reader of the bounds comes here, so they agree on them.
lib_bounds() {
    CAP=5 PARKED_BOUND=3
    if [ -n "$SESSION" ]; then
        local vars
        vars=$(bash "$HERE/coord-log.sh" vars --session "$SESSION") || lib_die2 "cannot read the session's variables"
        CAP=$(printf '%s' "$vars" | jq -r '.CAP // "5"')
        PARKED_BOUND=$(printf '%s' "$vars" | jq -r '.PARKED_BOUND // "3"')
    fi
    if [ -n "${1-}" ]; then
        local rc rp
        rc=$(jq -r '[(.run // [])[] | select(.key == "cap") | .value][0] // empty' "$1") || lib_die2 "cannot read the record's Run section"
        rp=$(jq -r '[(.run // [])[] | select(.key == "parked-bound") | .value][0] // empty' "$1") || lib_die2 "cannot read the record's Run section"
        [ -z "$rc" ] || CAP=$rc
        [ -z "$rp" ] || PARKED_BOUND=$rp
    fi
    [[ $CAP =~ $RE_NUM ]] && [[ $PARKED_BOUND =~ $RE_NUM ]] || lib_die2 "CAP or PARKED_BOUND is not a number"
}

# lib_epoch <time>: seconds since the epoch for YYYY-MM-DDTHH:MM[:SS[.fff]]Z,
# in bash arithmetic so GNU and BSD systems agree. Returns 1 on another shape.
lib_epoch() {
    local re='^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2})(:([0-9]{2})(\.[0-9]+)?)?Z$'
    [[ $1 =~ $re ]] || return 1
    local y=$((10#${BASH_REMATCH[1]})) m=$((10#${BASH_REMATCH[2]})) d=$((10#${BASH_REMATCH[3]}))
    local H=$((10#${BASH_REMATCH[4]})) M=$((10#${BASH_REMATCH[5]})) S=0
    [ -n "${BASH_REMATCH[7]}" ] && S=$((10#${BASH_REMATCH[7]}))
    lib_valid_date "${BASH_REMATCH[1]}-${BASH_REMATCH[2]}-${BASH_REMATCH[3]}" || return 1
    [ "$y" -ge 1970 ] || return 1
    y=$(( m <= 2 ? y - 1 : y ))
    local era=$(( y / 400 ))
    local yoe=$(( y - era * 400 ))
    local doy=$(( (153 * (m > 2 ? m - 3 : m + 9) + 2) / 5 + d - 1 ))
    local doe=$(( yoe * 365 + yoe / 4 - yoe / 100 + doy ))
    echo $(( (era * 146097 + doe - 719468) * 86400 + H * 3600 + M * 60 + S ))
}

# lib_findings_owed <session> <dir>: the step each misbehavior finding the
# session opened owes, read from the host repository's issues
# (scripts/misbehavior.sh read --owed, the opener being the first 16 hex of
# the sha256 of the session's name, as misbehavior.sh open records it). One
# bounded GitHub read: it is stopped at 20 seconds (reconcile-deps.sh
# rd_deadline, run in a subshell so its names stay out of the caller's), or at
# FINDINGS_READ_DEADLINE seconds when that is a whole number from 1 to 120. On 0
# <dir>/owed.txt holds read --owed's lines as it printed them, `#<n> <step>`
# and `skipped #<n> <status>`, and nothing else; on 2 the read failed, ran past
# its deadline or printed a line of another shape, and <dir>/owed.err holds
# the reason on one line. A failed read is never read as "none owed".
LIB_FINDINGS_SECS=${FINDINGS_READ_DEADLINE:-20}
[[ $LIB_FINDINGS_SECS =~ ^[1-9][0-9]*$ ]] && [ "$LIB_FINDINGS_SECS" -le 120 ] || LIB_FINDINGS_SECS=20
lib_findings_owed() {
    local s=$1 d=$2 ref rc
    rm -f "$d/owed.txt" "$d/owed.err"
    printf '%s' "$s" > "$d/owed.in"
    ref=$(lib_sha256 "$d/owed.in" | cut -c1-16)
    [[ $ref =~ ^[0-9a-f]{16}$ ]] || { echo "the session's name could not be hashed" > "$d/owed.err"; return 2; }
    mkdir -p "$d/owed.rd" || { echo "no directory for the read" > "$d/owed.err"; return 2; }
    (
        # shellcheck source=reconcile-deps.sh
        . "$HERE/reconcile-deps.sh" || exit 125
        rd_idle "$d/owed.rd" || exit 125
        rd_deadline "$LIB_FINDINGS_SECS" bash "$RD_MISBEHAVIOR" read --owed --opener "$ref" --repo "$REPO" --session "$s" < /dev/null
    ) > "$d/owed.txt" 2> "$d/owed.raw"
    rc=$?
    case $rc in
        0) if grep -Ev '^(#[1-9][0-9]* [a-z-]+|skipped #[1-9][0-9]* [a-z-]+)$' "$d/owed.txt" > /dev/null; then
               echo "misbehavior.sh read --owed printed a line of another shape" > "$d/owed.err"
           else
               return 0
           fi ;;
        124) echo "misbehavior.sh read --owed ran past its ${LIB_FINDINGS_SECS}-second deadline" > "$d/owed.err" ;;
        125) echo "misbehavior.sh read --owed could not be started" > "$d/owed.err" ;;
        *) printf 'misbehavior.sh read --owed exited %s: %s\n' "$rc" "$(tr '\n' ' ' < "$d/owed.raw" | lib_scrub)" > "$d/owed.err" ;;
    esac
    : > "$d/owed.txt"
    return 2
}

# The one reader of the record's state, whichever store the run is on
# (state-read.sh); every script that sources this file gets it.
[ -n "${RS_LOADED:-}" ] || . "$HERE/state-read.sh"
