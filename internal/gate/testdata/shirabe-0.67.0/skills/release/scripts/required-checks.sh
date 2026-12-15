#!/usr/bin/env bash
# required-checks.sh -- are a release's required checks green on the exact
# commit being released?
#
# A release ships one commit, so the question is about that commit alone: for
# each check the repository requires, the newest result recorded on it. A
# newer run replaces an older one, so an older green run never hides a newer
# red one (a scheduled run that failed after the push run passed), and a
# re-run still in progress hides the green run before it. A result recorded
# on another commit never counts, whatever it tested.
#
# The read is scripts/signoff-read.sh, the shared reader of the newest result
# per name across commit statuses and check runs. A check passes only when its
# newest result is a check run that concluded success. Anything else refuses:
#
#   pass: <name>                         newest is a check run, success
#   missing: <name> (no result on <sha>) the commit has no result under it
#   pending: <name> (<status>)           newest is a check run not finished
#   failed: <name> (<conclusion>)        newest is a check run that concluded
#                                        anything but success: failure,
#                                        cancelled, skipped, timed_out,
#                                        neutral, action_required, stale ...
#   failed: <name> (commit status <state>, not a check run)
#                                        newest under the name is a commit
#                                        status; a status anyone with write
#                                        access can post never stands in for a
#                                        check run
#
# then one summary line:
#
#   required-checks: <sha>: <n> required, <p> passed, <r> refused
#
# It only reads. It never waits for a pending check, re-runs a failed one or
# dispatches anything. The release workflow calls it through
# required-checks-run.sh, which does those things for a check the commit
# lacks and then asks this gate again; this gate's last answer decides.
# required-checks-run.sh parses the pass/missing/pending/failed lines above,
# so a change to their wording must change it too (its tests run this gate).
#
# Usage: required-checks.sh <owner/repo> <full sha>
#   The required names arrive on stdin, one per line, as a YAML block scalar
#   gives them: surrounding spaces are trimmed and blank lines skipped. Bare
#   names only: required-checks-run.sh strips a caller's "test.yml: " prefix
#   before it calls this gate, so a list with prefixes goes through it.
#
# Environment:
#   SIGNOFF_READ   the reader; default scripts/signoff-read.sh of the
#                  repository this script sits in (three levels up), else
#                  signoff-read.sh beside this script, where the release
#                  workflow puts both
#
# Exit codes:
#   0  every required check passed
#   1  at least one required check is missing, pending or failed
#   2  usage: not an owner/repo, not a 40-hex sha, no names, no reader
#   3  the read failed; never read it as green
#
# gh takes its token from GH_TOKEN or its own login; this script never reads
# or prints one. Bash 3.2: no associative arrays, no mapfile.

set -uo pipefail

usage() {
    echo "usage: required-checks.sh <owner/repo> <full sha>  (required check names on stdin, one per line)" >&2
    exit 2
}

[ "$#" -eq 2 ] || usage
REPO=$1
SHA=$2
case "$REPO" in
    */*/*|/*|*/) usage ;;
    *[!A-Za-z0-9_./-]*) usage ;;
    */*) ;;
    *) usage ;;
esac
case "$SHA" in *[!0-9a-f]*|"") usage ;; esac
[ "${#SHA}" -eq 40 ] || usage

HERE=$(CDPATH='' cd "$(dirname "$0")" && pwd)
READER=${SIGNOFF_READ:-}
if [ -z "$READER" ]; then
    if [ -f "$HERE/../../../scripts/signoff-read.sh" ]; then
        READER="$HERE/../../../scripts/signoff-read.sh"
    else
        READER="$HERE/signoff-read.sh"
    fi
fi
[ -f "$READER" ] || { echo "required-checks: the reader $READER does not exist" >&2; exit 2; }

# The names, trimmed, blank lines dropped, in the order given.
NAMES=()
while IFS= read -r line || [ -n "$line" ]; do
    line=$(printf '%s' "$line" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')
    [ -n "$line" ] || continue
    NAMES+=("$line")
done
[ "${#NAMES[@]}" -gt 0 ] || { echo "required-checks: no required check names on stdin" >&2; exit 2; }

if ! RESULTS=$(bash "$READER" "$REPO" "$SHA" "${NAMES[@]}"); then
    echo "required-checks: the results of $SHA could not be read; nothing passes on a failed read" >&2
    exit 3
fi

TAB=$(printf '\t')
passed=0
refused=0
seen=0
while IFS="$TAB" read -r name kind state _login _type _at _desc; do
    [ -n "$name" ] || continue
    seen=$((seen + 1))
    case "$kind" in
        none)
            echo "missing: $name (no result on $SHA)"
            refused=$((refused + 1)) ;;
        status)
            echo "failed: $name (commit status $state, not a check run)"
            refused=$((refused + 1)) ;;
        check-run)
            case "$state" in
                success)
                    echo "pass: $name"
                    passed=$((passed + 1)) ;;
                queued|in_progress|waiting|requested|pending)
                    echo "pending: $name ($state)"
                    refused=$((refused + 1)) ;;
                *)
                    echo "failed: $name ($state)"
                    refused=$((refused + 1)) ;;
            esac ;;
        *)
            echo "required-checks: the reader returned an unknown kind for $name: $kind" >&2
            exit 3 ;;
    esac
done <<EOF
$RESULTS
EOF

# The reader prints one line per name; fewer means a line went missing.
if [ "$seen" -ne "${#NAMES[@]}" ]; then
    echo "required-checks: the reader answered $seen of ${#NAMES[@]} names" >&2
    exit 3
fi

echo "required-checks: $SHA: ${#NAMES[@]} required, $passed passed, $refused refused"
[ "$refused" -eq 0 ] || exit 1
exit 0
