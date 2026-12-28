#!/usr/bin/env bash
# cli-shard.sh -- picks one part of internal/cli's tests, of three or of four.
#
# The macOS unit job splits them in four and runs each part in a shard of its
# own; on Linux scripts/ci/unit-suite.sh splits them in three and runs them all.
#
# Usage: scripts/ci/cli-shard.sh <index> <parts> <sorted-list> <pinned-file>
#
#   <index>        the part, from 0 (CLI_INDEX in .github/workflows/test.yml)
#   <parts>        how many parts there are: 3 or 4
#   <sorted-list>  internal/cli's top-level test names, one per line, sorted
#   <pinned-file>  "<index> <TestName>" lines
#                  (scripts/ci/cli-pinned-tests.txt); "#" starts a comment
#
# Prints the part's test names on stdout, in list order. A name in the pinned
# file goes to the part its line gives. Every other test goes by its name: the
# name is turned into a number, and that number modulo <parts> is its part. So
# does a test pinned to index 3 when there are three parts: that pin is for four.
# Nothing else in the list or the pinned file counts, so a test that's added,
# renamed or removed moves no other test. Together the parts hold every name in
# the list exactly once.
#
# Nothing in the pinned file stops the run. A pinned name that isn't in the
# list, a malformed line, a name pinned twice (the first line wins) and an
# unreadable pinned file (every test then goes by its name) each print a
# ::warning:: line on stderr. Exit 0 then too; exit 2 only for bad arguments.
#
# awk only: the macOS runner's /bin/bash is 3.2, without associative arrays, and
# a checksum program would have to start once for each of thousands of names.

set -euo pipefail

if [ "$#" -ne 4 ]; then
  echo "usage: cli-shard.sh <index> <parts> <sorted-list> <pinned-file>" >&2
  exit 2
fi
index=$1
parts=$2
list=$3
pinned=$4
case "$parts/$index" in
  3/[0-2] | 4/[0-3]) ;;
  *)
    echo "cli-shard.sh: parts must be 3 or 4 and index from 0 to one less, got [$index] of [$parts]" >&2
    exit 2
    ;;
esac
if [ ! -r "$list" ]; then
  echo "cli-shard.sh: cannot read the test list $list" >&2
  exit 2
fi
if [ ! -r "$pinned" ]; then
  echo "::warning::cli-shard.sh: cannot read the pinned list $pinned; every internal/cli test goes by its name" >&2
  pinned=/dev/null
fi

LC_ALL=C awk -v k="$index" -v parts="$parts" -v pinned="$pinned" '
function warn(msg) { print "::warning::cli-shard.sh: " msg > "/dev/stderr" }
# The number of a name: a polynomial in 31 over the places its characters have in
# the table, modulo the prime 1000003. It stays below 32 million on the way, so
# every awk computes it exactly. A character outside the table is passed over:
# one awk would see a letter there and another its bytes.
function number(name,   i, c, value) {
  value = 0
  for (i = 1; i <= length(name); i++) {
    c = substr(name, i, 1)
    if (c in place) value = (value * 31 + place[c]) % 1000003
  }
  return value
}
BEGIN {
  # awk has no function for the code of a character.
  letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_"
  for (i = 1; i <= length(letters); i++) place[substr(letters, i, 1)] = i
  n = 0
  lineno = 0
  while ((getline line < pinned) > 0) {
    lineno++
    sub(/#.*/, "", line)
    # Trim both ends: split would keep an empty field for blanks there.
    sub(/^[ \t]+/, "", line)
    sub(/[ \t]+$/, "", line)
    if (line == "") continue
    fields = split(line, f, /[ \t]+/)
    if (fields != 2 || f[1] !~ /^[0-3]$/ || f[2] !~ /^(Test|Example|Fuzz)[A-Za-z0-9_]*$/) {
      warn("line " lineno " of the pinned list is not \"<0|1|2|3> <TestName>\"; skipped")
      continue
    }
    if (f[2] in part) {
      warn(f[2] " is pinned twice; line " lineno " skipped")
      continue
    }
    part[f[2]] = f[1]
    order[++n] = f[2]
  }
  close(pinned)
}
NF == 0 { next }
{
  name = $1
  if (name in part) found[name] = 1
  if (name in part && part[name] < parts) mine = part[name]
  else mine = number(name) % parts
  if (mine == k) print name
}
END {
  for (i = 1; i <= n; i++)
    if (!(order[i] in found))
      warn("pinned test " order[i] " is not in internal/cli; skipped")
}
' "$list"
