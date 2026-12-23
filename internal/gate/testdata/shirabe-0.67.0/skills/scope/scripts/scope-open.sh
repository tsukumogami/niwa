#!/usr/bin/env bash
# scope-open.sh -- /scope's entry into koto: the invocation's raw tokens in,
# one `koto init` through the shared scripts/koto-open.sh, one result out.
#
# Phase 0 no longer validates /scope's arguments in prose. The agent tokenizes
# $ARGUMENTS, writes the raw tokens to an args file outside the work tree, and
# calls this script. It maps every flag occurrence to one ["NAME", "VALUE"]
# pair with jq and hands the pairs to koto, and koto refuses anything the
# variables in skills/scope/koto-templates/scope.md do not admit -- a bad or
# repeated --intent, a malformed topic, --auto with --interactive -- with exit
# 2 and no session. Under --koto-leg koto records the refusal on the leg, so a
# coordinator waiting on it reads the refusal instead of waiting.
#
# This script therefore never refuses on its own for a check a koto variable
# can express. It computes a value and lets koto refuse it:
#
#   INTENT_FLAG            the caller's --intent token, unmodified
#   PLUGIN_ROOT_PLACEMENT  `outside`, or `inside-worktree` when the plugin
#                          root lies in the work tree (symlinks resolved);
#                          the template admits only `outside`
#
# Its own refusals are the cases where no koto call can be built at all: an
# args file it cannot read, a malformed or repeated --koto-leg, a missing jq,
# and -- through koto-open.sh -- an args file inside the work tree or a
# missing koto binary.
#
# Usage:
#   scope-open.sh [--plugin-root <path>] <args-file>
#
#   <args-file>     a JSON array of strings: the invocation's raw tokens in
#                   order, the positional topic included, e.g.
#                   ["my-topic","--intent=continue","--upstream",
#                    "docs/roadmaps/ROADMAP-x.md"]. Written by the agent to
#                   the koto session directory or a private `mktemp -d`
#                   directory (`scripts/koto-open.sh --alloc-dir` makes one),
#                   never into the work tree. REMOVED on every exit path
#                   unless git tracks it.
#   --plugin-root   the shirabe plugin root, passed as PLUGIN_ROOT. Defaults
#                   to the tree this script ships in.
#
# Token mapping (every occurrence is its own pair, so a repeat is a duplicate
# koto refuses as duplicate_var):
#
#   --intent=<v>        INTENT_FLAG=<v>. A lone, explicitly empty `--intent=`
#                       is omitted, exactly like a missing flag. When --intent
#                       occurs more than once, every occurrence is written,
#                       an empty one included.
#   --intent            INTENT_FLAG=--intent, which the pattern rejects
#   --auto              EXEC_MODE=auto
#   --interactive       EXEC_MODE=interactive
#   --max-rounds=<n>    MAX_ROUNDS=<n>   (bare --max-rounds: the literal token)
#   --coordinated       COORDINATION=coordinated
#   --no-coordinated    COORDINATION=no-coordinated
#   --upstream <path>   UPSTREAM=<path>, also --upstream=<path>. With no value
#                       (last token, or the next token starts with `--`):
#                       the literal token --upstream, which the pattern rejects
#   --koto-leg <id>:<leg>, --koto-leg=<id>:<leg>
#                       not a variable: passed to koto-open.sh as --koto-leg.
#                       The request id must match koto's grammar and the leg
#                       must be `scope`.
#   anything else       the positional residue; joined with single spaces it
#                       is TOPIC, so a second word or an unknown flag fails
#                       the topic pattern at koto
#
# PLUGIN_ROOT and PLUGIN_ROOT_PLACEMENT are always passed. The session is
# `scope-<topic>` when the topic has the slug shape, and `scope-invalid-topic`
# otherwise: koto refuses the TOPIC value before any session is looked at, so
# the placeholder only has to be a name koto-open.sh accepts.
#
# Every call passes --attach-live and --replace-terminal: a live session with
# the same template, origin, and fixed variables is joined, and its rebind
# variables (PLUGIN_ROOT, PLUGIN_ROOT_PLACEMENT, EXEC_MODE, MAX_ROUNDS) take
# this invocation's values; a session that already reached a terminal is
# replaced by a fresh one (koto-open.sh prints opened=replaced and the old
# run's result), so a second /scope <topic> after a finished run starts over at
# intake rather than ticking the finished session.
#
# A finished session koto keeps for its hierarchy (a dispatcher or parent still
# live, a chain/parent link, a session that names it) is moved aside rather
# than removed: koto-open.sh's moved_to= and moved_reason= lines pass through
# after opened=replaced, the old run stays readable under that name, and the
# fresh run still gets the old result below. When it can't be moved, koto
# refuses the replace and nothing changes: replace_held_live (exit 75, its
# live subtree on a live= line) or replace_failed (exit 74).
#
# After a replace (opened=replaced), the replaced run's result is parsed with
# jq and its closed-set values (outcome, exit, intent, and step when it is
# scope:push or scope:pr-create) are written as key work/prior-run.md of the
# new session, before the run identity or anything else. That key is how a
# finished run's intent, exit and failed publish step reach this run; see
# resume-probe.sh and resolve-intent.sh. A failed write prints a warning and
# the run goes on without it. When the replaced run was an abandonment-forced
# exit whose publish failed, its result's forced_artifact (one of the four
# upstream document paths for this topic) is also written as the new session's
# forced_artifact key, since the retry skips the step that records it.
#
# The replaced run's review round is carried too. Before the open, when a
# session named scope-<topic> holds review_round.json (review-round.sh writes
# it there, and coordinate's land step reads it there), the key is read into a
# file beside the vars file; nothing is written to that session. After
# opened=replaced, and never after opened=new or opened=attached, the file is
# written unchanged as the new session's review_round.json, when it is one
# JSON object. It keeps its reviewed_head, so the land step still refuses a
# round whose head has moved. A read or a write that fails prints a warning
# naming the session and saying the round has to be recorded again with
# review-round.sh, and the run goes on without it. The round is the one
# per-run record a coordinator reads from this session; nothing else of the
# finished session is carried beyond the keys named here.
#
# Output. stdout carries koto-open.sh's machine-readable lines, then:
#
#   session=scope-<topic>            on success
#   outcome=error                    on every refusal or failure, followed by
#   step=scope:refused
#
# For a session at done_waiting (continue_waiting, below), before any of
# those: `waiting=<identity>` and `session=<name>` while its question is open
# (exit 3, nothing opened), `continued=waiting` once it is closed and the
# session rewound, or `failed=waiting` (exit 70, nothing opened). A session
# koto reports as held under another directory (`session_unlocated`, reason
# `no_local_copy`) is `failed=waiting` too, with stderr saying so.
#
# `refused` is never printed after `outcome=`; it is only ever a value in a
# result payload. The human-readable message goes to stderr, rendered from
# scope-open.wording.tsv in /scope's refusal wording.
#
# Exit codes: koto-open.sh's, passed through (0 opened, 2 refused, 74
# replace_failed, 75 replace_held_live, 64 usage, 127 koto or jq missing,
# other koto failures); 64 for this script's own refusals; 3 a waiting run
# whose question is open; 70 a waiting run that could not be read or rewound.
#
# Requires: bash 3.2+, jq. No eval anywhere, and no token is ever expanded by
# a shell: the tokens reach koto only through the vars file.

set -uo pipefail

PROG=scope-open
HERE=$(cd "$(dirname "$0")" && pwd)
KOTO_OPEN="$HERE/../../../scripts/koto-open.sh"
WORDING="$HERE/scope-open.wording.tsv"

RE_TOPIC='^[a-z0-9][a-z0-9-]*$'
RE_LEG='^[a-z0-9_][a-z0-9_-]{0,63}:scope$'

ARGS_FILE=""
VARS_FILE=""
ROUND_FILE=""
# The --alloc-dir directory the round file was written into. koto-open.sh
# removes its marker but can't remove the directory while the round file is
# there, so cleanup removes it once it is empty.
ALLOC_DIR=""

# The work tree the run is scoped in, symlinks resolved. Empty outside one.
TOP=""
if [ "$(git rev-parse --is-inside-work-tree 2>&1)" = "true" ]; then
    TOP=$(git rev-parse --show-toplevel) || TOP=""
    [ -z "$TOP" ] || TOP=$(cd -P -- "$TOP" && pwd -P) || TOP=""
fi

# remove_if_untracked <file> -- remove a file this script owns, but never one
# git tracks: that is a caller passing the wrong path, and deleting it would be
# worse than the refusal already printed. Only a file inside the work tree can
# be tracked, so git is asked about nothing else.
remove_if_untracked() {
    local f="$1" dir phys
    [ -n "$f" ] || return 0
    [ -e "$f" ] || [ -L "$f" ] || return 0
    [ -d "$f" ] && [ ! -L "$f" ] && return 0
    if [ -n "$TOP" ]; then
        dir=$(cd -P -- "$(dirname -- "$f")" && pwd -P) || dir=""
        phys="$dir/$(basename -- "$f")"
        case "$phys" in
            "$TOP"/*)
                if [ -n "$(git -C "$TOP" ls-files -- "${phys#"$TOP"/}")" ]; then
                    return 0
                fi
                ;;
        esac
    fi
    rm -f -- "$f"
}

cleanup() {
    local dir=""
    [ -n "$ARGS_FILE" ] && dir=$(dirname -- "$ARGS_FILE")
    remove_if_untracked "$ARGS_FILE"
    remove_if_untracked "$VARS_FILE"
    remove_if_untracked "$ROUND_FILE"
    # The private directory `koto-open.sh --alloc-dir` made, when koto-open.sh
    # never ran to remove it, or couldn't because the round file was there:
    # only the marker, or nothing, is left, so it goes too.
    if [ -n "$dir" ] && { [ "$dir" = "$ALLOC_DIR" ] \
        || { [ -f "$dir/.koto-open-alloc" ] && [ ! -L "$dir/.koto-open-alloc" ]; }; }; then
        if [ -z "$(ls -A -- "$dir" 2>/dev/null | grep -vx '.koto-open-alloc')" ]; then
            rm -f -- "$dir/.koto-open-alloc"
            rmdir -- "$dir" 2>/dev/null
        fi
    fi
    return 0
}
trap cleanup EXIT
trap 'cleanup; trap - EXIT; exit 130' INT
trap 'cleanup; trap - EXIT; exit 143' TERM

# own_refusal <result-line> <message> <exit>
own_refusal() {
    printf '%s\n' "$1"
    printf 'outcome=error\n'
    printf 'step=scope:refused\n'
    printf '/scope: %s\n' "$2" >&2
    exit "$3"
}

PLUGIN_ROOT=""
PLUGIN_ROOT_SEEN=0
POS=0
BAD=""

while [ "$#" -gt 0 ]; do
    case "$1" in
        --plugin-root)
            if [ "$#" -lt 2 ]; then BAD="--plugin-root needs a path"; shift; continue; fi
            PLUGIN_ROOT="$2"; PLUGIN_ROOT_SEEN=$((PLUGIN_ROOT_SEEN + 1)); shift ;;
        --plugin-root=*)
            PLUGIN_ROOT="${1#--plugin-root=}"; PLUGIN_ROOT_SEEN=$((PLUGIN_ROOT_SEEN + 1)) ;;
        *)
            POS=$((POS + 1))
            if [ "$POS" -eq 1 ]; then ARGS_FILE="$1"; else [ -n "$BAD" ] || BAD="unexpected argument: $1"; fi
            ;;
    esac
    shift
done

[ -z "$BAD" ] || own_refusal "error=usage" "$BAD" 64
[ "$POS" -eq 1 ] && [ -n "$ARGS_FILE" ] || own_refusal "error=usage" "expected one <args-file>" 64
[ "$PLUGIN_ROOT_SEEN" -le 1 ] || own_refusal "error=usage" "--plugin-root given more than once" 64
if [ "$PLUGIN_ROOT_SEEN" -eq 0 ]; then
    PLUGIN_ROOT=$(cd "$HERE/../../.." && pwd)
fi

if ! command -v jq >/dev/null 2>&1; then
    own_refusal "failed=jq_missing" "jq is not on PATH" 127
fi
[ -f "$ARGS_FILE" ] && [ -r "$ARGS_FILE" ] || own_refusal "error=usage" "the args file cannot be read: $ARGS_FILE" 64

# --- tokens to pairs, in jq ----------------------------------------------------

# One reduce over the tokens. `pending` holds a flag waiting for its value
# (--upstream, --koto-leg); a following token that starts with `--` is not
# that value, so the flag is flushed as valueless and the token is processed
# on its own.
MAP='
def step($t):
  if $t == "--intent" then .intents += ["--intent"]
  elif ($t | startswith("--intent=")) then .intents += [$t[9:]]
  elif $t == "--auto" then .pairs += [["EXEC_MODE", "auto"]]
  elif $t == "--interactive" then .pairs += [["EXEC_MODE", "interactive"]]
  elif $t == "--coordinated" then .pairs += [["COORDINATION", "coordinated"]]
  elif $t == "--no-coordinated" then .pairs += [["COORDINATION", "no-coordinated"]]
  elif $t == "--max-rounds" then .pairs += [["MAX_ROUNDS", "--max-rounds"]]
  elif ($t | startswith("--max-rounds=")) then .pairs += [["MAX_ROUNDS", $t[13:]]]
  elif $t == "--upstream" then .pending = "upstream"
  elif ($t | startswith("--upstream=")) then .pairs += [["UPSTREAM", $t[11:]]]
  elif $t == "--koto-leg" then .pending = "koto-leg"
  elif ($t | startswith("--koto-leg=")) then .legs += [$t[11:]]
  else .residue += [$t]
  end;
def flush:
  if .pending == "upstream" then .pairs += [["UPSTREAM", "--upstream"]] | .pending = null
  elif .pending == "koto-leg" then .legs += [""] | .pending = null
  else . end;
if (type != "array") or (map(type == "string") | all | not) then
  error("the args file must be a JSON array of strings")
else
  reduce .[] as $t ({pairs: [], residue: [], intents: [], legs: [], pending: null};
    if .pending != null and ($t | startswith("--") | not) then
      (if .pending == "upstream" then .pairs += [["UPSTREAM", $t]] else .legs += [$t] end)
      | .pending = null
    else flush | step($t) end)
  | flush
  | (.residue | join(" ")) as $topic
  | {
      topic: $topic,
      legs: .legs,
      vars: ([["TOPIC", $topic]] + .pairs
             + (if .intents == [""] then [] else [.intents[] | ["INTENT_FLAG", .]] end))
    }
end
'

MAPPED=$(jq -c "$MAP" <"$ARGS_FILE") \
    || own_refusal "error=usage" "the args file is not a JSON array of strings: $ARGS_FILE" 64

# The tokens are read; the file is not needed again.
remove_if_untracked "$ARGS_FILE"

TOPIC=$(printf '%s' "$MAPPED" | jq -j '.topic')
LEG_COUNT=$(printf '%s' "$MAPPED" | jq -r '.legs | length')
KOTO_LEG=""
if [ "$LEG_COUNT" -gt 1 ]; then
    own_refusal "error=usage" "--koto-leg may be given at most once" 64
fi
if [ "$LEG_COUNT" -eq 1 ]; then
    KOTO_LEG=$(printf '%s' "$MAPPED" | jq -j '.legs[0]')
    [[ "$KOTO_LEG" =~ $RE_LEG ]] \
        || own_refusal "error=usage" "--koto-leg must be <request-id>:scope, with a request id matching ^[a-z0-9_][a-z0-9_-]{0,63}\$" 64
fi

# --- computed variables -------------------------------------------------------------

PLACEMENT=outside
ROOT_PHYS="$PLUGIN_ROOT"
if [ -d "$PLUGIN_ROOT" ]; then
    ROOT_PHYS=$(cd -P -- "$PLUGIN_ROOT" 2>/dev/null && pwd -P) || ROOT_PHYS="$PLUGIN_ROOT"
fi
if [ -n "$TOP" ]; then
    case "$ROOT_PHYS" in
        "$TOP"|"$TOP"/*) PLACEMENT=inside-worktree ;;
    esac
fi

if [[ "$TOPIC" =~ $RE_TOPIC ]]; then
    SESSION="scope-$TOPIC"
else
    SESSION="scope-invalid-topic"
fi

# --- the vars file ------------------------------------------------------------------

# Written beside the args file, so it inherits that location: koto-open.sh
# refuses it (and removes it) when that location is inside the work tree, and
# removes the private directory with it when --alloc-dir made one.
VARS_FILE=$(mktemp "$(dirname -- "$ARGS_FILE")/scope-open-vars.XXXXXX") \
    || own_refusal "error=usage" "could not write the vars file beside $ARGS_FILE" 64
printf '%s' "$MAPPED" | jq -c --arg root "$PLUGIN_ROOT" --arg placement "$PLACEMENT" \
    '.vars + [["PLUGIN_ROOT", $root], ["PLUGIN_ROOT_PLACEMENT", $placement]]' >"$VARS_FILE" \
    || own_refusal "error=usage" "could not write the vars file $VARS_FILE" 64

# --- the finished run's facts ---------------------------------------------------------

# write_prior_run <session> <koto-open-output> -- after a replace, keep the
# closed-set values of the replaced session's result (koto prints it as
# {payload: {...}, status, summary}; outcome, exit, intent,
# and step when it is scope:push or scope:pr-create) as key work/prior-run.md
# of the new session, one `name: value` line each. Nothing else of the result
# is carried, so a hostile or odd value never reaches a script. When the
# result is missing, unparseable or holds none of those values, no key is
# written. When the write fails, the warning is all there is: the resume
# probe then finds no publish failure and falls through to the artifact rows.
write_prior_run() {
    local session="$1" out="$2" line result doc
    result=""
    while IFS= read -r line; do
        case "$line" in replaced_result=*) result="${line#replaced_result=}" ;; esac
    done <<EOF_OUT
$out
EOF_OUT
    if [ -z "$result" ]; then
        printf '%s: the replaced run left no result; %s gets no work/prior-run.md\n' "$PROG" "$session" >&2
        return 0
    fi
    # (re-ev[a]luation is spelled with a class so the suite's grep for the
    # shell builtin does not match the word.)
    doc=$(printf '%s' "$result" | jq -r '
        (if type == "object" and (.payload | type) == "object" then .payload else . end)
        | if type != "object" then empty else
        [ (.outcome | select(type == "string" and test("^[a-z][a-z-]*$")) | "outcome: " + .),
          (.exit    | select(type == "string" and test("^(full-run|re-ev[a]luation|abandonment-forced)$")) | "exit: " + .),
          (.intent  | select(type == "string" and test("^(continue|stop|none)$")) | "intent: " + .),
          (.step    | select(type == "string" and test("^scope:(push|pr-create)$")) | "step: " + .)
        ] | .[] end' 2>/dev/null) || doc=""
    if [ -z "$doc" ]; then
        printf '%s: the replaced result holds no value to carry; %s gets no work/prior-run.md\n' "$PROG" "$session" >&2
        return 0
    fi
    if ! printf '%s\n' "$doc" | "${KOTO_BIN:-koto}" context add "$session" work/prior-run.md >/dev/null 2>&1; then
        printf '%s: could not write work/prior-run.md in %s; a failed publish of the replaced run will not be retried\n' "$PROG" "$session" >&2
    fi
    write_forced_artifact "$session" "$result"
    return 0
}

# write_forced_artifact <session> <replaced-result> -- an abandonment-forced run
# whose publish failed is retried in a fresh session that routes straight to
# publish_abandonment, past the exit_abandonment step that records which
# document was force-materialized. So that document's path, the replaced
# result's forced_artifact, becomes the new session's forced_artifact key, and
# the retry's result and exit block still name it. Only on that retry (exit
# abandonment-forced with a failed publish step), and only a path of the four
# upstream documents for this topic; anything else is dropped. A failed write is
# a warning: the retry then prints artifact=none.
write_forced_artifact() {
    local session="$1" result="$2" forced
    forced=$(printf '%s' "$result" | jq -r --arg topic "$TOPIC" '
        (if type == "object" and (.payload | type) == "object" then .payload else . end)
        | if type == "object"
             and .exit == "abandonment-forced"
             and ((.step | type) == "string" and (.step | test("^scope:(push|pr-create)$")))
             and ((.forced_artifact | type) == "string")
             and (.forced_artifact | test("^docs/(briefs/BRIEF|prds/PRD|designs/DESIGN|designs/current/DESIGN)-" + $topic + "\\.md$"))
          then .forced_artifact else empty end' 2>/dev/null) || forced=""
    [ -n "$forced" ] || return 0
    if ! printf '%s' "$forced" | "${KOTO_BIN:-koto}" context add "$session" forced_artifact >/dev/null 2>&1; then
        printf '%s: could not write forced_artifact in %s; the retried abandonment will print artifact=none\n' "$PROG" "$session" >&2
    fi
    return 0
}

# --- the finished run's review round ----------------------------------------------------

# read_prior_round <session> -- before the open, copy <session>'s
# review_round.json, when it has one, into ROUND_FILE beside the vars file.
# A read only: nothing is written to <session>. ROUND_READ says what came of
# it: `none` (no such session or key), `read`, or `failed` (an `exists` that
# answered neither yes nor no, or a `get` that failed). Only a replace acts on
# it, so a failure here is reported by write_prior_round or not at all.
ROUND_READ=none
read_prior_round() {
    local session="$1" rc=0 dir
    "${KOTO_BIN:-koto}" context exists "$session" review_round.json </dev/null >/dev/null 2>&1 || rc=$?
    case "$rc" in
        0) ;;
        1) return 0 ;;
        *) ROUND_READ=failed; return 0 ;;
    esac
    dir=$(dirname -- "$VARS_FILE")
    if ! ROUND_FILE=$(mktemp "$dir/scope-open-round.XXXXXX"); then
        ROUND_FILE=""; ROUND_READ=failed; return 0
    fi
    if [ -f "$dir/.koto-open-alloc" ] && [ ! -L "$dir/.koto-open-alloc" ]; then
        ALLOC_DIR="$dir"
    fi
    if "${KOTO_BIN:-koto}" context get "$session" review_round.json </dev/null >"$ROUND_FILE" 2>/dev/null; then
        ROUND_READ=read
    else
        ROUND_READ=failed
    fi
    return 0
}

# write_prior_round <session> -- after a replace, write the round
# read_prior_round kept, byte for byte, as the new session's
# review_round.json. Only one JSON object is written. A failed read, anything
# else, or a failed write is a warning: the land step then finds no round in
# this run until the worker records it again.
write_prior_round() {
    local session="$1" why=""
    case "$ROUND_READ" in
        none) return 0 ;;
        failed) why="could not be read" ;;
        read)
            # jq's own parse error, for a value that isn't JSON at all, is
            # left on stderr above the warning.
            if ! jq -s -e 'length == 1 and (.[0] | type) == "object"' <"$ROUND_FILE" >/dev/null; then
                why="is not one JSON object"
            elif ! "${KOTO_BIN:-koto}" context add "$session" review_round.json <"$ROUND_FILE" >/dev/null 2>&1; then
                why="could not be written"
            fi
            ;;
    esac
    remove_if_untracked "$ROUND_FILE"
    ROUND_FILE=""
    [ -n "$why" ] || return 0
    printf '%s: the review round recorded in the finished run of %s %s, so the new run has none; record it again with review-round.sh\n' \
        "$PROG" "$session" "$why" >&2
    return 0
}

# --- a run waiting on its question ---------------------------------------------------

# A session at done_waiting is never replaced: --replace-terminal below would
# move it aside and start over at intake, losing the question the run waits
# on. While the question its result names is open, the open prints
# `waiting=<identity>` and `session=<name>` and exits 3, with no koto init.
# Once it is closed (answered or withdrawn), `koto rewind` takes the session
# back one transition, to waiting_record (koto rewinds one transition at a
# time; a second rewind would only return to done_waiting). The open then
# attaches to it as to any live session, without --replace-terminal, and
# prints `continued=waiting` first. On the next tick waiting_record reads the
# question as closed (decide-first-gate.sh --recorded exits 1) and goes to
# decide_first, which holds until an attempt citing the answer is recorded. A
# status koto answers with anything but a session or `not found`, a question
# that can't be read, and a rewind koto refuses are `failed=waiting`, exit 70:
# nothing is opened, so a session that might be waiting is never replaced on a
# failed read. With no koto to run, nothing here can be read, and koto-open.sh
# reports it (failed=koto_missing).
CONTINUED=0
continue_waiting() {
    local status rc=0 q h o
    command -v "${KOTO_BIN:-koto}" >/dev/null || return 0
    status=$("${KOTO_BIN:-koto}" status "$SESSION" </dev/null) || rc=$?
    if [ "$rc" -ne 0 ]; then
        # koto answers no_local_copy only when another directory's part of the
        # sync bucket holds a copy of the session (a session held nowhere is
        # `not found`, below). That copy may be waiting on a question, so the
        # open refuses as for any failed read, and says what koto found. The
        # code and reason come from koto's JSON fields, never from its message.
        if printf '%s' "$status" | jq -e 'type == "object" and .code == "session_unlocated" and .reason == "no_local_copy"' >/dev/null 2>&1; then
            printf 'failed=waiting\n'
            printf '%s: a copy of %s is held under another directory, not this one, and that run may be waiting on a question. Nothing was opened or replaced.\n' "$PROG" "$SESSION" >&2
            printf '%s: to read that copy without changing it, run `koto --workspace <the directory %s was started in> status %s`.\n' "$PROG" "$SESSION" "$SESSION" >&2
            printf '%s: whether to move that run into this directory is a person'"'"'s decision. To scope the topic here now without touching it, use a different topic name.\n' "$PROG" >&2
            exit 70
        fi
        case "$status" in
            *"not found"*) return 0 ;;
        esac
        printf 'failed=waiting\n'
        printf '%s: koto status %s failed (exit %s): %s\n' "$PROG" "$SESSION" "$rc" "$status" >&2
        exit 70
    fi
    if ! printf '%s' "$status" | jq -e 'type == "object" and has("current_state")' >/dev/null; then
        printf 'failed=waiting\n'
        printf '%s: koto status %s answered something other than a session status\n' "$PROG" "$SESSION" >&2
        exit 70
    fi
    printf '%s' "$status" | jq -e '.removed != true and .is_terminal == true and .current_state == "done_waiting"' >/dev/null \
        || return 0
    q=$(printf '%s' "$status" | jq -r '.result.payload.question // empty | strings')
    if [ -z "$q" ]; then
        printf 'failed=waiting\n'
        printf '%s: %s is at done_waiting with no question in its result\n' "$PROG" "$SESSION" >&2
        exit 70
    fi
    if ! h=$("${KOTO_BIN:-koto}" decisions history -- "$q" </dev/null); then
        printf 'failed=waiting\n'
        printf '%s: could not read the question %s\n' "$PROG" "$q" >&2
        exit 70
    fi
    o=$(printf '%s' "$h" | jq -r '.open')
    case "$o" in
        true)
            printf 'waiting=%s\n' "$q"
            printf 'session=%s\n' "$SESSION"
            printf '%s: %s is waiting on %s, still open\n' "$PROG" "$SESSION" "$q" >&2
            exit 3
            ;;
        false) ;;
        *)
            printf 'failed=waiting\n'
            printf '%s: the question %s reads neither open nor closed\n' "$PROG" "$q" >&2
            exit 70
            ;;
    esac
    if ! "${KOTO_BIN:-koto}" rewind "$SESSION" --rationale "the question the run waited on is closed" </dev/null >/dev/null; then
        printf 'failed=waiting\n'
        printf '%s: koto could not rewind %s from done_waiting\n' "$PROG" "$SESSION" >&2
        exit 70
    fi
    printf 'continued=waiting\n'
    CONTINUED=1
    return 0
}

# --- the one koto init ----------------------------------------------------------------

# --replace-terminal beside --attach-live: a scope-<topic> session that already
# reached a terminal is replaced by a fresh one, which walks intake and
# resume_route like any new run, instead of being ticked into nothing. A live
# session is never replaced; --attach-live joins it or koto refuses. A waiting
# one is continued or left as it is, first, and a continued one is attached
# without --replace-terminal, so it is never replaced.
continue_waiting
read_prior_round "$SESSION"
set -- "$SESSION" "$PLUGIN_ROOT/skills/scope/koto-templates/scope.md" "$VARS_FILE" --attach-live
[ "$CONTINUED" -eq 1 ] || set -- "$@" --replace-terminal
set -- "$@" --wording "$WORDING"
[ -n "$KOTO_LEG" ] && set -- "$@" --koto-leg "$KOTO_LEG"

OUT=$(bash "$KOTO_OPEN" "$@")
RC=$?
VARS_FILE=""   # koto-open.sh removed it on its own exit path

[ -n "$OUT" ] && printf '%s\n' "$OUT"
if [ "$RC" -eq 0 ]; then
    # A replaced finished run hands its facts to this one first of all.
    case "$OUT" in
        *opened=replaced*)
            write_prior_run "$SESSION" "$OUT"
            write_prior_round "$SESSION"
            ;;
    esac
    # The run identity every owned-PR lookup of this run carries: minted here,
    # where the session is born, and only read afterwards (run-id.sh get).
    bash "$HERE/../../execute/scripts/run-id.sh" mint "$SESSION" </dev/null >/dev/null \
        || printf '%s: could not record a run identity in %s; its PR lookups will fail until it has one\n' "$PROG" "$SESSION" >&2
    printf 'session=%s\n' "$SESSION"
else
    printf 'outcome=error\n'
    printf 'step=scope:refused\n'
fi
exit "$RC"
