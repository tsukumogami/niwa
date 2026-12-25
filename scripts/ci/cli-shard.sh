#!/usr/bin/env bash
# cli-shard.sh -- picks one part of internal/cli's tests, of two or of three.
#
# The macOS unit job runs two halves, each in a shard of its own; on Linux
# scripts/ci/unit-suite.sh runs three thirds.
#
# Usage: scripts/ci/cli-shard.sh <index> <sorted-list> <pinned-file> [<parts>]
#
#   <index>        the part, from 0 (CLI_INDEX in .github/workflows/test.yml)
#   <sorted-list>  internal/cli's top-level test names, one per line, sorted
#   <pinned-file>  "<half> <third> <TestName>" lines
#                  (scripts/ci/cli-pinned-tests.txt); "#" starts a comment
#   <parts>        2 or 3; 2 when it isn't given
#
# Prints the part's test names on stdout, in list order. A name in the pinned
# file goes to the half its line gives, or with 3 parts to the third. Every
# other name, and one with "-" there, goes by its index modulo the number of
# parts over the list with the pinned names removed. Together the parts hold
# every name in the list exactly once.
#
# Nothing in the pinned file stops the run. A pinned name that isn't in the
# list, a malformed line, a name pinned twice (the first line wins) and an
# unreadable pinned file (every name then goes by its index) each print a
# ::warning:: line on stderr. Exit 0 then too; exit 2 only for bad arguments.
#
# awk only: the macOS runner's /bin/bash is 3.2, without associative arrays.

set -euo pipefail

if [ "$#" -ne 3 ] && [ "$#" -ne 4 ]; then
  echo "usage: cli-shard.sh <index> <sorted-list> <pinned-file> [<parts>]" >&2
  exit 2
fi
index=$1
list=$2
pinned=$3
parts=${4-2}
case "$parts" in
  2 | 3) ;;
  *)
    echo "cli-shard.sh: the number of parts must be 2 or 3, got [$parts]" >&2
    exit 2
    ;;
esac
case "$parts:$index" in
  2:[01] | 3:[012]) ;;
  *)
    echo "cli-shard.sh: index must be from 0 to $((parts - 1)), got [$index]" >&2
    exit 2
    ;;
esac
if [ ! -r "$list" ]; then
  echo "cli-shard.sh: cannot read the test list $list" >&2
  exit 2
fi
if [ ! -r "$pinned" ]; then
  echo "::warning::cli-shard.sh: cannot read the pinned list $pinned; every internal/cli test goes by index modulo $parts" >&2
  pinned=/dev/null
fi

awk -v k="$index" -v parts="$parts" -v pinned="$pinned" '
function warn(msg) { print "::warning::cli-shard.sh: " msg > "/dev/stderr" }
BEGIN {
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
    if (fields != 3 || f[1] !~ /^[01-]$/ || f[2] !~ /^[012-]$/ || f[3] !~ /^(Test|Example|Fuzz)[A-Za-z0-9_]*$/) {
      warn("line " lineno " of the pinned list is not \"<0|1|-> <0|1|2|-> <TestName>\"; skipped")
      continue
    }
    if (f[3] in part) {
      warn(f[3] " is pinned twice; line " lineno " skipped")
      continue
    }
    part[f[3]] = f[parts - 1]
    order[++n] = f[3]
  }
  close(pinned)
  rest = 0
}
NF == 0 { next }
{
  name = $1
  if (name in part) found[name] = 1
  if (name in part && part[name] != "-") {
    if (part[name] == k) print name
  } else {
    if (rest % parts == k) print name
    rest++
  }
}
END {
  for (i = 1; i <= n; i++)
    if (!(order[i] in found))
      warn("pinned test " order[i] " is not in internal/cli; skipped")
}
' "$list"
