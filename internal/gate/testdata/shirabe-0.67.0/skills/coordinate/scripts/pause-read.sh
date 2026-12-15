#!/usr/bin/env bash
# pause-read.sh -- which of the record's pauses are in force, and which units
# each covers. Read-only; the one evaluator pick, the dispatch check, the land
# check, the merge, the leg pick and the quiet check share
# (docs/designs/current/DESIGN-coordinate-paused-state.md, Decision 1).
#
# Usage:
#   pause-read.sh --standing FILE [--units FILE] [--session S]
#
# FILE is JSON holding a `standing` array of Standing rows, as a record's state
# and state-stored-set.sh --list print them. --units names a JSON array of unit
# strings (a feature's tag, `<tag>: <title>`, `#<n>` or `<owner/repo>#<n>`, as
# a Holdings row's Unit cell or pick's unit carries them) to say coverage for.
#
# Prints one JSON object:
#   {pauses:    [<pause row> + {state}],   every pause row, with its state:
#                                          in-force (its condition unmet),
#                                          met, or unreadable (a condition
#                                          that couldn't be read holds, as an
#                                          unreadable hold does)
#    go_aheads: [<go-ahead row>],          every go-ahead naming a unit
#    all:       "<id>" | null,             the first in-force or unreadable
#                                          pause on `all`
#    covers:    {"<unit>": "<id>" | null}, for each --units entry, the pause
#                                          that holds it, or null
#    through:   {"<unit>": "<id>"},      for each --units entry a go-ahead
#                                          names, that go-ahead's id: the one
#                                          match readers print, never their own
#    unread:    [<cited row> + {why}]}    printed only when a cited row's
#                                          decision couldn't be read (below)
# A unit is covered by the first in-force or unreadable pause on `all` or on
# that unit, unless a go-ahead names it: a go-ahead lets its unit through any
# pause, `all` or its own. A pause's On, and a go-ahead's, matches a unit
# when they are equal or share a tag key (state-common.sh tag_key), when the
# unit is `<tag>: <title>` and its tag matches the On either way, or when one
# is `#<n>` and the other `<owner/repo>#<n>`. The key makes `Feature 3` and
# `Milestone 3` one unit, so a pause written before a roadmap moved to
# roadmap/v3 still holds its milestone, while `Feature 2` never matches
# `Milestone 12`.
#
# Conditions are read live through board-lib.sh's bl_condition_state, under
# its deadline. BL_NOW (YYYY-MM-DDTHH:MMZ) stands in for the clock in tests.
#
# A cited row, a pause or a go-ahead with an On whose Source is `decision
# <session> <id>` (docs/plans/PLAN-coordinator-standing-rule-provenance.md,
# step 12), is read through its decision's facts, after every condition is
# read as above. standing-provenance.sh's one-decision mode reads each
# distinct decision once, under its own 5-second deadline, with `--writer S`
# when --session names the record's session; rows citing one decision share
# its facts. Decisions are read in the record order of the rows that cite
# them, at most 16 of them, and none starts once 20 seconds have passed since
# this read began, so a call stays inside koto's 30-second action limit. A
# decision past either bound reads unreadable, its why naming the bound.
#   A pause whose decision koto reads reversed by a reversal standing
#   `verified` (superseded) is left out of `pauses`, so it holds nothing and
#   no reader needs a new state. A pause whose decision reads unreadable
#   holds as `unreadable` unless its condition is met, since only a reversal
#   ends a pause through its citation. Any other cited pause, an `asserted`
#   reversal's included, holds by its condition exactly as an uncited one.
#   A cited go-ahead lets its unit through only when rule_class
#   (state-schema.jq) reads it owner-said or dispatcher-said and koto reads
#   its decision in effect: an inferred, unreadable, superseded or
#   asserted-reversal one is left out of `go_aheads`, as if it were absent.
#   A session's decision is tested against the record's session, so without
#   --session a go-ahead citing one grants nothing.
#   Every cited row whose decision reads unreadable is listed in `unread`,
#   its Standing row plus `why`, so a person can act on the session its
#   Source names. With no such row the key isn't printed, and a record with
#   no cited row makes no read and prints what it printed before.
# koto is ${KOTO_BIN:-koto}, as the helper reads it.
#
# Exit codes: 0 printed; 2 a file couldn't be read, or a condition's read ran
# out of time; 64 usage. A decision that can't be read is never an error.
#
# GitHub reads: gh pr view <n> --repo R --json state (a `merged` condition);
# gh api --method GET repos/R/git/ref/tags/T (a `tag` condition).
set -uo pipefail

PROG=pause-read
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/board-lib.sh"

START=$(date +%s)
usage() { sed -n '/^# Usage:/,/^# FILE is/p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 64; }
STANDING='' UNITS='' SESSION=''
while [ $# -gt 0 ]; do
    case "$1" in
        --standing) [ $# -ge 2 ] || usage; STANDING=$2; shift 2 ;;
        --units) [ $# -ge 2 ] || usage; UNITS=$2; shift 2 ;;
        --session) [ $# -ge 2 ] || usage; SESSION=$2; shift 2
            [[ $SESSION =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || usage ;;
        *) usage ;;
    esac
done
[ -n "$STANDING" ] || usage
CITE_MAX=16 CITE_SECONDS=20

D=$(mktemp -d "${TMPDIR:-/tmp}/pause-read.XXXXXX") || exit 2
trap 'rm -rf "$D"' EXIT
jq -c '[(.standing // [])[] | select(.kind == "pause")]' "$STANDING" > "$D/pauses" 2> /dev/null \
    || { echo "$PROG: $STANDING holds no Standing rows it can read" >&2; exit 2; }
if [ -n "$UNITS" ]; then
    jq -e 'type == "array" and all(.[]; type == "string")' "$UNITS" > /dev/null 2>&1 \
        || { echo "$PROG: $UNITS is not a JSON array of units" >&2; exit 2; }
    cp "$UNITS" "$D/units"
else
    echo '[]' > "$D/units"
fi

n=$(jq length "$D/pauses")
: > "$D/states"
i=0
while [ "$i" -lt "$n" ]; do
    until=$(jq -r --argjson i "$i" '.[$i].until // ""' "$D/pauses")
    case "$until" in
        lifted|time\ *|merged\ *|tag\ *)
            st=$(bl_condition_state "$until" "$D") || { echo "$PROG: a condition's read ran out of time" >&2; exit 2; } ;;
        *) st=unreadable ;;
    esac
    case "$st" in unmet) st=in-force ;; esac
    printf '%s\n' "$st" >> "$D/states"
    i=$((i + 1))
done

jq -R -s 'split("\n") | map(select(. != ""))' "$D/states" > "$D/states.json" || exit 2

# The cited rows, in record order, and what their decisions say. Each
# distinct decision is read once, in the order its first row comes.
jq -c '[(.standing // [])[] | select(.kind == "pause" or (.kind == "go-ahead" and (.on // "") != ""))
        | select(((.source // "") | split(" ") | .[0]) == "decision")]' "$STANDING" > "$D/cited" || exit 2
echo '{"drop": [], "unreadable": [], "cited_go": [], "grant": [], "unread": []}' > "$D/cite.json"
if [ "$(jq length "$D/cited")" -gt 0 ]; then
    WRITER=()
    [ -z "$SESSION" ] || WRITER=(--writer "$SESSION")
    jq -r 'reduce (.[] | .source | split(" ") | select(length == 3) | "\(.[1]) \(.[2])") as $k
             ([]; if any(.[]; . == $k) then . else . + [$k] end) | .[]' "$D/cited" > "$D/keys" || exit 2
    : > "$D/facts"
    nread=0
    while read -r cs ci; do
        if [ "$nread" -ge "$CITE_MAX" ]; then
            why="past the pause read's bound of $CITE_MAX decisions read in one call"
        elif [ $(($(date +%s) - START)) -ge "$CITE_SECONDS" ]; then
            why="past the pause read's time budget: no decision read starts once $CITE_SECONDS seconds have passed"
        else
            nread=$((nread + 1))
            bash "$HERE/standing-provenance.sh" ${WRITER[@]+"${WRITER[@]}"} "$cs" "$ci" < /dev/null > "$D/one" 2> /dev/null
            if jq -ce --arg s "$cs" --arg i "$ci" 'select(type == "object" and .session == $s and .id == $i and (.status | type) == "string")' \
                    "$D/one" > "$D/one.ok" 2> /dev/null && [ "$(wc -l < "$D/one.ok" | tr -d ' ')" = 1 ]; then
                jq -c --arg k "$cs $ci" '{key: $k, value: .}' "$D/one.ok" >> "$D/facts" || exit 2
                continue
            fi
            why="standing-provenance.sh printed no answer for this decision"
        fi
        jq -nc --arg k "$cs $ci" --arg s "$cs" --arg i "$ci" --arg w "$why" \
            '{key: $k, value: {session: $s, id: $i, status: "unreadable", why: $w}}' >> "$D/facts" || exit 2
    done < "$D/keys"
    jq -s 'from_entries' "$D/facts" > "$D/facts.json" || exit 2
    jq -c -L "$HERE" --slurpfile f "$D/facts.json" 'include "state-schema";
        [.[] | ((.source // "") | split(" ")) as $p
         | . + {cited: (if ($p | length) == 3 then $f[0]["\($p[1]) \($p[2])"]
                        else {status: "unreadable", why: "its Source is not `decision <session> <id>`"} end)}] as $rows
        | {drop: [$rows[] | select(.kind == "pause" and .cited.status == "reversed"
                                   and (.cited.reversal.standing // null) == "verified") | .standing],
           unreadable: [$rows[] | select(.kind == "pause" and .cited.status == "unreadable") | .standing],
           cited_go: [$rows[] | select(.kind == "go-ahead") | .standing],
           grant: [$rows[] | select(.kind == "go-ahead" and .cited.status == "in-effect"
                                    and (rule_class as $c | $c == "owner-said" or $c == "dispatcher-said")) | .standing],
           unread: [$rows[] | select(.cited.status == "unreadable") | (.cited.why // "koto gave no reason") as $w
                    | del(.cited) + {why: $w}]}' "$D/cited" > "$D/cite.json" || exit 2
fi

jq -c -n --slurpfile p "$D/pauses" --slurpfile s "$D/states.json" --slurpfile u "$D/units" --slurpfile all "$STANDING" \
    --slurpfile c "$D/cite.json" "$JQ_TAG_KEY"'
    def matches($on; $u):
        $on == $u or ($u | startswith($on + ": "))
        or ($on | tag_key) == ($u | tag_key)
        or ($u | index(": ") as $i | $i != null and (.[0:$i] | tag_key) == ($on | tag_key))
        or (($on | startswith("#")) and ($u | test("^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+" + $on + "$")))
        or (($u | startswith("#")) and ($on | test("^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+" + $u + "$")));
    def among($ids): .standing as $id | any($ids[]; . == $id);
    $c[0] as $cite
    | ($p[0] | to_entries | map(.value + {state: $s[0][.key]})
       | map(if among($cite.unreadable) and .state != "met" then .state = "unreadable" else . end)
       | map(select(among($cite.drop) | not))) as $pauses
    | [($all[0].standing // [])[] | select(.kind == "go-ahead" and (.on // "") != "")
       | select((among($cite.cited_go) | not) or among($cite.grant))] as $go
    | [$pauses[] | select(.state != "met")] as $holding
    | {pauses: $pauses,
       go_aheads: $go,
       all: ([$holding[] | select(.on == "all") | .standing][0] // null),
       covers: (reduce $u[0][] as $unit ({};
           .[$unit] = (if any($go[]; matches(.on; $unit)) then null
                       else ([$holding[] | select(.on == "all" or matches(.on; $unit)) | .standing][0] // null) end))),
       through: (reduce $u[0][] as $unit ({};
           ([$go[] | select(matches(.on; $unit)) | .standing][0] // null) as $g
           | if $g == null then . else .[$unit] = $g end))}
    | if ($cite.unread | length) > 0 then . + {unread: $cite.unread} else . end'
