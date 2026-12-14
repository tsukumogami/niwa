#!/usr/bin/env bash
# land-check.sh -- the check action of land: may the verified head be merged,
# now? Read-only on GitHub; the merge itself is land-merge.sh, run by the
# coordinator. docs/designs/current/DESIGN-coordinate-merge-policy.md.
#
# Usage: land-check.sh --session S [--pr N] [--repo R] [--no-seal]
#
# 1. The unit's verify capture: the latest VERIFIED capture (with --pr, the
#    latest naming #N), whose seal must check against verify_board at any
#    visit, and which must read `verified <pr> <sha>`. No such capture means
#    the run can't be at land: exit 2.
# 2. The head, re-read live: board-verdict.sh --head-only. A head other than
#    <sha> is `moved <pr> <sha> <new>`.
# 3. The merge state, body, title and base branch, in one read (gh pr view
#    --json mergeStateStatus,body,title,baseRefName,files): DIRTY is `dirty <pr>`.
# 3a. The record's pauses (board-lib.sh's bl_pauses_on, over the record read
#    live): a pause on `all`, or on the unit of the pull request's holding, in
#    force or unreadable and with no go-ahead on that unit, is
#    `paused <pr> <sha>`. It comes before the worker's evidence, so a paused
#    pull request isn't asked for a fix before its merge could happen anyway
#    (docs/designs/current/DESIGN-coordinate-paused-state.md, Decision 1).
# 4. The worker's review round (board-lib.sh's bl_review_evidence): the
#    review_round.json the worker recorded in its own run session, found
#    through the leg its holding returns on, else the round the worker's
#    report carried in its result block, read from this run's own log. The
#    body is never read for it: a Review panel table there is not a round.
#    No round in either, a malformed one, too few seats or any verdict but
#    pass is `unready <pr> <sha>`. The minimum is the round's level: a
#    document jury's round (`level: jury:<skill>`) needs its jury's size from
#    panel-evidence.sh's jury table (design 2, brief 1, PRD 3); every code
#    round, with a level or without, needs at least three seats. A jury's
#    round then lands only on a pull request whose every file is a document
#    of that skill's kind: a file GitHub lists as added or modified, whose
#    path folded to lower case matches the jury's documents, and which the
#    head's listing of its directory shows as a regular file. A code path, a
#    document of another kind, a symlink, a rename, a copy, a removal or a
#    mode change is `unready <pr> <sha>` with reason `level-mismatch`, the
#    file named in the detail's `level_mismatch`; a read that fails or can't
#    settle a file exits 2. The detail's `evidence.source` says which round
#    was read (`session`, `report` or `none`), and `evidence.level` its level.
# 5. The reviewed head against <sha> (board-lib.sh's bl_reviewed_fresh): a
#    head further from it than merge-ins of the base branch is `unready`.
# 6. The body's mechanical checks (shirabe validate --pr-body, with the
#    title), then the squash message (scripts/lib/squash-message.sh): a
#    failure of either is `unready`.
# 7. The record's holds on the pull request, each evaluated live
#    (board-lib.sh's bl_holds_eval, over the same read): any not met, or whose condition can't be
#    read, is `held <pr> <sha>`. A hold is reported held because this check
#    read it, never because someone remembers it.
# 7a. The alignment call, only when the Run `role` row reads `director`
#    (docs/designs/DESIGN-director-alignment-review.md, Decision 2): the latest
#    `alignment` entry on the pull request for <sha> must read `fits` or
#    `fits with follow-ups`; otherwise `uncalled <pr> <sha>`, the calls read
#    in the detail's `alignment`. A record with no `role` row, or one reading
#    `manager`, gets no gate; a row that can't be read, or reads anything
#    else, is `unready` with reason `role-unreadable`. It comes after the
#    holds, so a director's own `diverges` hold reads `held`, not `uncalled`.
# 8. The merge posture: the start's POSTURE capture narrowed by a fresh
#    posture-read.sh (board-lib.sh's bl_merge_posture): `permit <pr> <sha>`,
#    `deny <pr> <sha>` or `confirm <pr> <sha>`.
# 9. For those three, the tokens goal_fit reads: when the run is at roadmap
#    scope and the pull request's Holdings row names a unit by its roadmap
#    heading tag, the roadmap is read on the host's default branch, and on a
#    milestone roadmap (milestone.sh is-milestone: roadmap/v2 or roadmap/v3)
#    the detail gains `milestone: {tag, evidence: [clause, ...]}` (milestone.sh
#    evidence, which finds a unit held as `Feature N` under a v3 roadmap's
#    `### Milestone N:` heading; the clauses in the roadmap's order, numbered
#    from 1), so goal
#    fit can name the clauses the pull request advances
#    (docs/designs/DESIGN-milestone-verdicts.md, Decision 2). A version 1
#    roadmap, a discipline scope or no holding naming the pull request adds
#    nothing. A read that fails (a contents read with no content, as for a
#    file over 1 MB, included), or a unit that isn't a milestone with
#    Evidence, adds `milestone_error: <why>` instead and never changes the
#    token: the merge question is already answered.
# The token is sealed to the latest entry into land (captured as LAND). The
# detail goes to context key coord/land.json as data: the verdict and the
# pull request it is about; the pauses as read (pause-read.sh's JSON, with
# the unit and the pause that holds it); for `unready`, the reason (no-evidence,
# malformed:<rule>, too-few-seats, not-unanimous, level-mismatch, stale:<why>,
# role-unreadable,
# body-checks or message); the changed files, the evidence as parsed, the freshness result, the body checks' findings, the
# built message and the holds with their states, as far as the check got;
# and from step 9, `milestone` ({tag, evidence}) when the milestone's
# Evidence was read, or `milestone_error` (why it couldn't be) when it wasn't.
#
# The detail is written only by a run whose visit is still current. The run
# notes the latest entry into land, and the latest LAND capture after it, as
# it starts, and reads both again just before it writes coord/land.json:
# when a later entry into land exists, or another run's verdict was captured
# at this visit meanwhile, it writes no detail, seals nothing, says so on
# stderr with the seqs, and exits 2. A run koto timed out, or one run by hand,
# can't then replace the detail a later run's verdict was sealed with
# (shirabe#1263). A run by hand from surface, at the visit whose verdict koto
# captured, still writes: merge-order-entry.sh's refusals name it as the way
# back. The check is a read before the write, not a lock: a stale run that
# finishes after a later run wrote its detail but before koto captured that
# run's verdict still writes, a window of the later run's seal and exit. The
# moved and dirty tokens write no detail, so they seal without the check.
#
# The repository is the one the record's Holdings row for #<pr> links;
# --repo overrides it, for tests. --no-seal (tests) prints the bare token.
#
# Exit codes: 0 a token printed; 2 no valid verify capture, a read failed, or
# the run's visit was over before it wrote its detail; 64 usage.
set -uo pipefail

PROG=land-check
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/board-lib.sh"

usage() { sed -n '/^# Usage:/p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 64; }
SESSION= PR= REPO= NO_SEAL=0
while [ $# -gt 0 ]; do
    case "$1" in
        --session) [ $# -ge 2 ] || usage; SESSION=$2; shift 2 ;;
        --pr) [ $# -ge 2 ] || usage; PR=$2; shift 2 ;;
        --repo) [ $# -ge 2 ] || usage; REPO=$2; shift 2 ;;
        --no-seal) NO_SEAL=1; shift ;;
        *) usage ;;
    esac
done
bl_session_ok "$SESSION" || usage
[ -z "$PR" ] || bl_pr_ok "$PR" || usage
[ -z "$REPO" ] || bl_repo_ok "$REPO" || usage

# visit_mark: "<entry> <capture>", the seq of the latest entry into land and
# of the latest LAND capture after it (0 for none yet). Read once as the run
# starts and again in finish(), just before coord/land.json is written.
visit_mark() {
    local e c
    e=$(bash "$HERE/coord-log.sh" entry --session "$SESSION" --state land) || return 1
    e=${e%% *}
    c=$(bash "$HERE/coord-log.sh" captures --session "$SESSION" --name LAND --after "$e")
    case $? in
        0) c=$(printf '%s\n' "$c" | tail -1 | jq -r '.seq') || return 1 ;;
        1) c=0 ;;
        *) return 1 ;;
    esac
    printf '%s %s\n' "$e" "$c"
}
if [ "$NO_SEAL" = 0 ]; then
    MARK=$(visit_mark) || { echo "$PROG: the latest entry into land couldn't be read" >&2; exit 2; }
fi

if [ -n "$PR" ]; then
    CAP=$(bl_capture "$SESSION" VERIFIED verify_board --any-visit --for "$PR")
else
    CAP=$(bl_capture "$SESSION" VERIFIED verify_board --any-visit)
fi
[ $? -eq 0 ] || { echo "$PROG: no valid verify capture: this run can't be at land" >&2; exit 2; }
set -f; set -- $CAP; set +f
if [ $# -ne 3 ] || [ "$1" != verified ] || ! bl_pr_ok "$2" || ! bl_sha_ok "$3"; then
    echo "$PROG: the verify capture reads [$CAP], not a verified head" >&2
    exit 2
fi
PR=$2 SHA=$3

# One record read for the check: the holdings, pauses, holds and the human's
# reversals come from one read of those four sections (state-read.sh
# rs_once_begin; shirabe#1315), which the scripts run below inherit.
LC_FIELDS="holdings holds reversals standing"
ONCE=$(mktemp -d "${TMPDIR:-/tmp}/land-check-once.XXXXXX") || exit 2
trap 'rm -rf "$ONCE"' EXIT
rs_once_begin "$ONCE" "$LC_FIELDS" || exit 2
if [ -z "$REPO" ]; then
    REPO=$(bl_unit_repo "$SESSION" "$PR") || exit 2
fi

HO=$(bash "$HERE/board-verdict.sh" --repo "$REPO" --pr "$PR" --head-only) || { echo "$PROG: the head re-read failed" >&2; exit 2; }
V=$(printf '%s' "$HO" | jq -r '.verdict // ""')
NOW=$(printf '%s' "$HO" | jq -r '.head // ""')
case "$V" in
    head) ;;
    error:head-moved)
        # The ref moved while it was read: whichever of the two isn't the
        # verified head is the new one.
        [ "$NOW" = "$SHA" ] && NOW=$(printf '%s' "$HO" | jq -r '.ref // ""') ;;
    *) echo "$PROG: the head re-read ended in [$V]" >&2; exit 2 ;;
esac
bl_sha_ok "$NOW" || { echo "$PROG: the head re-read gave no sha" >&2; exit 2; }
if [ "$NOW" != "$SHA" ]; then
    bl_seal "$SESSION" land "moved $PR $SHA $NOW" "$NO_SEAL" || exit 2
    exit 0
fi

MS=$(mktemp "${TMPDIR:-/tmp}/land-check.XXXXXX") || exit 2
trap 'rm -rf "$MS" "$MS".* "$ONCE"' EXIT
bl_gh "$MS" pr view "$PR" --repo "$REPO" --json mergeStateStatus,body,title,baseRefName,files || { echo "$PROG: the pull request read failed" >&2; exit 2; }
STATE=$(jq -r '.mergeStateStatus // ""' "$MS")
[[ $STATE =~ ^[A-Z_]+$ ]] || { echo "$PROG: merge state [$STATE]" >&2; exit 2; }
if [ "$STATE" = DIRTY ]; then
    bl_seal "$SESSION" land "dirty $PR" "$NO_SEAL" || exit 2
    exit 0
fi
jq -r '.body // ""' "$MS" > "$MS.body" || exit 2
TITLE=$(jq -r '.title // ""' "$MS")
BASE=$(jq -r '.baseRefName // ""' "$MS")
bl_branch_ok "$BASE" || { echo "$PROG: base branch [$BASE]" >&2; exit 2; }

DETAIL=$(jq -c --arg pr "$PR" '{pr: $pr, files: [.files[]?.path]}' "$MS") || exit 2
# detail <jq filter> [jq args...]: add to the check's detail.
detail() {
    local f=$1
    shift
    DETAIL=$(printf '%s' "$DETAIL" | jq -c "$@" "$f") || { echo "$PROG: the detail couldn't be built" >&2; exit 2; }
}
# finish <token>: store the detail as coord/land.json (unless --no-seal) and
# print the sealed token. A run whose visit is over by now writes and seals
# nothing and exits 2: a later entry into land, or a LAND verdict captured at
# its own visit since it started (another run's, which the detail must stay
# with).
finish() {
    local now
    detail '.verdict = $v' --arg v "${1%% *}"
    if [ "$NO_SEAL" = 0 ]; then
        now=$(visit_mark) || { echo "$PROG: the latest entry into land couldn't be read" >&2; exit 2; }
        if [ "${now% *}" != "${MARK% *}" ]; then
            echo "$PROG: this run checked the land visit at seq ${MARK% *}, but the latest entry into land is seq ${now% *}: it writes no coord/land.json and seals nothing" >&2
            exit 2
        fi
        if [ "${now#* }" != "${MARK#* }" ]; then
            echo "$PROG: another run at this land visit (seq ${MARK% *}) had its verdict captured at seq ${now#* } while this one ran: it writes no coord/land.json and seals nothing" >&2
            exit 2
        fi
        printf '%s\n' "$DETAIL" > "$MS.detail"
        "$KOTO" context add "$SESSION" coord/land.json --from-file "$MS.detail" >/dev/null || {
            echo "$PROG: could not write coord/land.json" >&2; exit 2; }
    fi
    bl_seal "$SESSION" land "$1" "$NO_SEAL" || exit 2
    exit 0
}
# unready <reason>: what's missing is the worker's to fix.
unready() {
    detail '.reason = $r' --arg r "$1"
    echo "$PROG: unready: $1" >&2
    finish "unready $PR $SHA"
}

# The record, read once for the pauses and the holds.
rs_record_api "$MS.rec" "$SESSION" "$LC_FIELDS" || { echo "$PROG: the record couldn't be read for its pauses and holds" >&2; exit 2; }
PAUSES=$(bl_pauses_on "$MS.rec" "$REPO" "$PR" "$SESSION") || { echo "$PROG: the record's pauses couldn't be read" >&2; exit 2; }
detail '.pauses = $p' --argjson p "$PAUSES"
PAUSED=$(printf '%s' "$PAUSES" | jq -r '.paused // empty')
if [ -n "$PAUSED" ]; then
    echo "$PROG: paused: $(printf '%s' "$PAUSES" | jq -r --arg s "$PAUSED" '.pauses[] | select(.standing == $s) | "\(.standing) (on \(.on), until \(.until), \(.state))"')" >&2
    finish "paused $PR $SHA"
fi

# jury_documents <regex>: a document jury's round lands only on a pull
# request whose every file is a document of the jury's kind: a file GitHub
# lists as added or modified (a rename, copy, removal or mode change is not
# one), whose path folded to lower case matches <regex>, and which the
# listing of its directory at the head shows as a regular file, not a
# symlink. Any other file is `level-mismatch`. A read that fails, or that
# can't settle a file (a list at GitHub's 3000-file cap, a directory listing
# that doesn't hold the file), exits 2.
jury_documents() {
    local re=$1 n path dir
    bl_gh "$MS.prfiles" api --method GET "repos/$REPO/pulls/$PR/files?per_page=100" --paginate \
        || { echo "$PROG: the pull request's files couldn't be read" >&2; exit 2; }
    jq -sc 'if all(.[]; type == "array") then add // [] else error("not a list") end
        | map({filename, status})' "$MS.prfiles" > "$MS.docs" 2>/dev/null \
        || { echo "$PROG: the pull request's files read as no list" >&2; exit 2; }
    n=$(jq length "$MS.docs")
    [ "$n" -lt 3000 ] || { echo "$PROG: the pull request lists $n files, at GitHub's cap: the jury's documents can't be settled" >&2; exit 2; }
    [ "$n" -gt 0 ] || unready level-mismatch
    path=$(jq -r --arg re "$re" 'map(select((.filename | type) != "string"
            or (.status | IN("added", "modified") | not)
            or (.filename | ascii_downcase | test($re) | not)))
        | first | if . == null then "" else "\(.filename) (\(.status))" end' "$MS.docs") \
        || { echo "$PROG: the pull request's files couldn't be judged" >&2; exit 2; }
    if [ -n "$path" ]; then
        echo "$PROG: $path is not a document of the $LEVEL jury's kind" >&2
        detail ".level_mismatch = \$m" --arg m "$path"; unready level-mismatch
    fi
    # Each directory once. The regex has held every path to one directory of
    # letters, so it needs no escaping in the URL.
    for dir in $(jq -r '.[].filename | split("/") | .[:-1] | join("/")' "$MS.docs" | sort -u); do
        bl_gh "$MS.dir" api --method GET "repos/$REPO/contents/$dir?ref=$SHA" \
            || { echo "$PROG: $dir couldn't be listed at $SHA" >&2; exit 2; }
        path=$(jq -r --arg d "$dir" --slurpfile f "$MS.docs" '
            if type != "array" then error("not a listing") else . end
            | . as $ls
            | [$f[0][] | select(.filename | split("/") | .[:-1] | join("/") == $d) | .filename as $p
               | ($ls | map(select(.path == $p)) | first) as $e
               | if $e == null then error("\($p) is not in the listing")
                 elif $e.type != "file" then "\($p) (\($e.type))" else empty end]
            | first // ""' "$MS.dir" 2> "$MS.dir.err") \
            || { echo "$PROG: $dir at $SHA can't settle the jury's documents: $(head -c 200 "$MS.dir.err")" >&2; exit 2; }
        if [ -n "$path" ]; then
            echo "$PROG: $path is not a regular file" >&2
            detail ".level_mismatch = \$m" --arg m "$path"; unready level-mismatch
        fi
    done
}

EV=$(bl_review_evidence "$SESSION" "$REPO" "$PR") || { echo "$PROG: the evidence couldn't be read" >&2; exit 2; }
detail '.evidence = $e' --argjson e "$EV"
case "$(printf '%s' "$EV" | jq -r .status)" in
    ok) ;;
    absent) unready no-evidence ;;
    *) unready "malformed:$(printf '%s' "$EV" | jq -r .reason)" ;;
esac
LEVEL=$(printf '%s' "$EV" | jq -r '.level // ""')
JURY=
case "$LEVEL" in
    jury:*)
        JURY=$(bash "$HERE/panel-evidence.sh" --jury "$LEVEL") || unready "malformed:level"
        MIN=$(printf '%s' "$JURY" | jq .size) ;;
    # Every code round, with a level or without one, needs three seats until
    # the level-based minimum replaces this line.
    *) MIN=3 ;;
esac
[ "$(printf '%s' "$EV" | jq .count)" -ge "$MIN" ] || unready too-few-seats
[ "$(printf '%s' "$EV" | jq '.passes == .count')" = true ] || unready not-unanimous
[ -z "$JURY" ] || jury_documents "$(printf '%s' "$JURY" | jq -r .documents)"

REVIEWED=$(printf '%s' "$EV" | jq -r .reviewed_head)
FRESH=$(bl_reviewed_fresh "$REPO" "$BASE" "$REVIEWED" "$SHA") || { echo "$PROG: the reviewed head's comparison failed" >&2; exit 2; }
detail '.freshness = $f' --arg f "$FRESH"
case "$FRESH" in
    fresh) ;;
    stale\ *) unready "stale:${FRESH#stale }" ;;
    *) echo "$PROG: freshness [$FRESH]" >&2; exit 2 ;;
esac

shirabe validate --pr-body "$MS.body" --pr-title "$TITLE" --format json > "$MS.pb" 2> "$MS.pb.err"
case "$(jq -r '.outcome // ""' "$MS.pb")" in
    clean) ;;
    violations)
        detail '.body_checks = $f' --argjson f "$(jq -c '[.findings[]?.message]' "$MS.pb")"
        unready body-checks ;;
    *) sed 's/^/  /' "$MS.pb.err" | head -n 3 >&2
       echo "$PROG: the PR-body check gave no outcome (its stderr above)" >&2; exit 2 ;;
esac
MSG=$(bash "$HERE/../../../scripts/lib/squash-message.sh" --title "$TITLE" "$MS.body" 2> "$MS.msg.err")
case $? in
    0) detail '.message = $m' --arg m "$MSG" ;;
    1) detail '.message_refusal = $m' --arg m "$(head -1 "$MS.msg.err")"
       unready message ;;
    *) echo "$PROG: the message couldn't be built" >&2; exit 2 ;;
esac

HOLDS=$(bl_holds_eval "$MS.rec" "$REPO" "$PR") || { echo "$PROG: the record's holds couldn't be read" >&2; exit 2; }
detail '.holds = $h' --argjson h "$HOLDS"
if [ "$(printf '%s' "$HOLDS" | jq 'any(.[]; .state != "met")')" = true ]; then
    echo "$PROG: held: $(printf '%s' "$HOLDS" | jq -r '[.[] | select(.state != "met") | "\(.hold) (\(.until), \(.state))"] | join(", ")')" >&2
    finish "held $PR $SHA"
fi

# run_role: the Run `role` row's value, the one read of the row this check
# makes (coordinate-template-structure_engine_test.sh allows it here alone),
# through state-read.sh --run, which reads record/run only when the session
# holds it. Prints the latest row's value, empty when there is none; fails
# (pipefail) when the section can't be read.
run_role() {
    bash "$HERE/state-read.sh" --session "$SESSION" --run 2> /dev/null \
        | jq -r '[.[] | select(.key == "role") | .value] | last // ""' 2> /dev/null
}
# 7a. The alignment call (docs/designs/DESIGN-director-alignment-review.md,
# Decision 2): when the Run `role` row reads `director`, the pinned head needs a
# standing call, the latest `alignment` entry on the pull request for that
# head, that reads `fits` or `fits with follow-ups`. None, a `diverges` call,
# or a call only for another head is `uncalled <pr> <sha>`. No row, or one
# reading `manager`, adds no gate; a row that can't be read, or reads
# anything else, is `unready` with reason `role-unreadable`. Read-only: the
# director records the refusal at align_call.
if ! ROLE=$(run_role); then
    detail '.role = $r' --arg r unreadable
    unready role-unreadable
fi
case "$ROLE" in
    ""|manager) ;;
    director)
        detail '.role = $r' --arg r director
        bash "$HERE/state-entry.sh" --session "$SESSION" --list > "$MS.entries" 2> "$MS.entries.err" \
            || { echo "$PROG: the record's entries couldn't be listed for its alignment calls: $(head -1 "$MS.entries.err")" >&2; exit 2; }
        CALL=$(jq -c --arg on "$(printf '%s#%s' "$REPO" "$PR" | tr 'A-Z' 'a-z')" --arg h "$SHA" '
            [.[] | select(.kind == "alignment") | .id as $n
             | (.text | split("\n")[0] | capture("^Alignment: (?<pr>[^ ]+) at (?<head>[0-9a-f]{40}) -- (?<call>.+)$")?)
             | select((.pr | ascii_downcase) == $on) | {n: $n, head, call}]
            | {on: $on, calls: length, standing: ([.[] | select(.head == $h)] | max_by(.n))}' "$MS.entries") \
            || { echo "$PROG: the record's entries are not JSON" >&2; exit 2; }
        detail '.alignment = $a' --argjson a "$CALL"
        case "$(printf '%s' "$CALL" | jq -r '.standing.call // ""')" in
            fits|"fits with follow-ups") ;;
            *)
                echo "$PROG: uncalled: no standing fits call on $REPO#$PR at $SHA ($(printf '%s' "$CALL" | jq -r 'if .standing == null then "\(.calls) call(s), none for this head" else "the standing call is \(.standing.call), entry \(.standing.n)" end'))" >&2
                finish "uncalled $PR $SHA" ;;
        esac ;;
    *)
        detail '.role = $r' --arg r unreadable
        echo "$PROG: the Run role row reads [$ROLE], neither manager nor director" >&2
        unready role-unreadable ;;
esac

# bl_merge_posture reads the fresh detail's merge source itself (a grant
# reading stands over a start confirm); the copy in $MS.posture is for the
# lookup note below.
P=$(bl_merge_posture "$SESSION" "$MS.posture") || exit 2
# A merge the posture keeps from this coordinator, read while the grant lookup
# didn't run (niwa present), says so in the detail: merge-order-entry.sh words
# it for the person, who can then tell a reservation from a missing lookup.
# niwa absent means no grant to miss: posture-read.sh marks it `niwa: absent`,
# and a posture from an older reader has only its "no niwa ..." why, so both
# are read (the need check reads it the same way).
case "$P" in
    confirm|deny)
        LK=$(jq -r 'if (.grant_check | type) == "object" and .grant_check.niwa != "absent" and (((.grant_check.why // "") | tostring | startswith("no niwa")) | not)
                    then (.grant_check.lookup // "" | strings) else "" end' "$MS.posture" 2>/dev/null)
        case "$LK" in skipped|failed) detail '.posture_lookup = $l' --arg l "$LK" ;; esac ;;
esac

# milestone_evidence: step 9. Prints the milestone detail as JSON, nothing
# when there is none to add; returns 1 with the reason on stdout when the
# read failed.
milestone_evidence() {
    local vars scope roadmap host unit db ms re='^docs/roadmaps/([A-Za-z0-9._-]+/)*ROADMAP-[A-Za-z0-9._-]+\.md$'
    local tagre='^(Feature [0-9]+|Milestone [0-9]+|[A-Za-z]+[0-9]+[a-z]?)$'
    vars=$(bash "$HERE/coord-log.sh" vars --session "$SESSION") || { echo "the session's variables couldn't be read"; return 1; }
    scope=$(printf '%s' "$vars" | jq -r '.SCOPE // ""')
    roadmap=$(printf '%s' "$vars" | jq -r '.ROADMAP // ""')
    host=$(printf '%s' "$vars" | jq -r '.HOST_REPO // ""')
    [ "$scope" = roadmap ] || return 0
    # The unit of the Holdings row that links this pull request, as
    # bl_pauses_on finds it.
    unit=$(jq -r --arg r "$REPO" --arg n "$PR" \
        '[.holdings[] | select(.pull_request | test("^\\[#" + $n + "\\]\\(https://github\\.com/" + ($r | gsub("\\."; "\\.")) + "/pull/" + $n + "\\)$"; "i")) | .unit][0] // ""' "$MS.rec") \
        || { echo "the record's holdings couldn't be read"; return 1; }
    # Only a roadmap heading's tag can name a milestone; work a person assigned
    # outside the roadmap holds a unit of another shape and gets nothing.
    [[ $unit =~ $tagre ]] || return 0
    bl_repo_ok "$host" || { echo "the host [$host] is not owner/repo"; return 1; }
    if ! [[ $roadmap =~ $re ]] || case "$roadmap" in *..*) true ;; *) false ;; esac; then
        echo "the roadmap path [$roadmap] is not docs/roadmaps/.../ROADMAP-<name>.md"; return 1
    fi
    # Read without --jq, and parsed here, as every other read in this check.
    bl_gh "$MS.host" api --method GET "repos/$host" || { echo "$host couldn't be read for its default branch"; return 1; }
    db=$(jq -r '.default_branch // ""' "$MS.host")
    bl_branch_ok "$db" || { echo "$host's default branch [$db] isn't a branch name"; return 1; }
    bl_gh "$MS.rm" api --method GET "repos/$host/contents/$roadmap?ref=$db" || { echo "$roadmap couldn't be read on $db"; return 1; }
    jq -r '.content // empty' "$MS.rm" > "$MS.rm.b64" && [ -s "$MS.rm.b64" ] && lib_b64d "$MS.rm.b64" "$MS.roadmap" \
        || { echo "$roadmap on $db couldn't be decoded"; return 1; }
    bash "$HERE/milestone.sh" is-milestone "$MS.roadmap" 2>/dev/null || return 0
    ms=$(bash "$HERE/milestone.sh" evidence "$MS.roadmap" "$unit" 2> "$MS.ms.err") \
        || { echo "$unit has no Evidence on $db: $(head -1 "$MS.ms.err" | sed 's/^milestone: //')"; return 1; }
    printf '%s' "$ms" | jq -c '{tag, evidence}'
}
if M=$(milestone_evidence); then
    [ -z "$M" ] || detail '.milestone = $m' --argjson m "$M"
else
    echo "$PROG: the milestone's Evidence wasn't read: $M" >&2
    detail '.milestone_error = $e' --arg e "$M"
fi
finish "$P $PR $SHA"
