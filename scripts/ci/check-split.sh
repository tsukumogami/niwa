#!/usr/bin/env bash
# check-split.sh -- checks that a list was split into parts with nothing lost.
#
# Usage: scripts/ci/check-split.sh <what> <full-list> <part>...
#
#   <what>       what the names are, for the messages ("internal/cli tests")
#   <full-list>  every name, one per line, in any order
#   <part>       the names one part takes, one per line
#
# Together the parts have to hold every name of the full list exactly once.
# Prints an ::error:: line per fault, with the names, and exits 1 when
#   - the full list or a part is empty,
#   - the full list has a name twice,
#   - no part has a name of the full list,
#   - the parts have a name more than once, in one part or in two,
#   - a part has a name the full list lacks.
# Exits 0 with one line of counts when there is none, and 2 for bad arguments.

set -euo pipefail

if [ "$#" -lt 3 ]; then
  echo "usage: check-split.sh <what> <full-list> <part>..." >&2
  exit 2
fi
what=$1
full=$2
shift 2
for f in "$full" "$@"; do
  if [ ! -r "$f" ]; then
    echo "check-split.sh: cannot read $f" >&2
    exit 2
  fi
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

faults=0
# fault <message> [<file of names>]
fault() {
  echo "::error::check-split.sh: $what: $1"
  if [ "$#" -eq 2 ]; then
    sed 's/^/  /' "$2"
  fi
  faults=$((faults + 1))
}

[ -s "$full" ] || fault "the full list is empty"
counts=""
for part in "$@"; do
  [ -s "$part" ] || fault "the part $(basename "$part") is empty"
  counts="$counts + $(wc -l < "$part" | tr -d ' ')"
done

export LC_ALL=C
sort "$full" > "$work/full"
cat "$@" | sort > "$work/parts"

uniq -d "$work/full" > "$work/names"
[ ! -s "$work/names" ] || fault "the full list has these more than once:" "$work/names"
comm -23 <(uniq "$work/full") <(uniq "$work/parts") > "$work/names"
[ ! -s "$work/names" ] || fault "no part has these:" "$work/names"
uniq -d "$work/parts" > "$work/names"
[ ! -s "$work/names" ] || fault "the parts have these more than once:" "$work/names"
comm -13 <(uniq "$work/full") <(uniq "$work/parts") > "$work/names"
[ ! -s "$work/names" ] || fault "the full list lacks these:" "$work/names"

[ "$faults" -eq 0 ] || exit 1
echo "$what: ${counts# + } = $(wc -l < "$work/full" | tr -d ' '), each in exactly one part"
