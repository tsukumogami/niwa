#!/usr/bin/env bash
# macos-packages.sh -- picks the packages a macOS unit job runs, apart from
# internal/cli.
#
# Usage: scripts/ci/macos-packages.sh beside <index> <beside-file>
#        scripts/ci/macos-packages.sh own <beside-file>
#        scripts/ci/macos-packages.sh alone <package-list> <beside-file>
#        scripts/ci/macos-packages.sh other <package-list> <beside-file>
#
#   <index>         the internal/cli part the job runs, 0 to 3 (CLI_INDEX in
#                   .github/workflows/test.yml)
#   <package-list>  every package but internal/cli, one import path per line
#   <beside-file>   "<index> <import path>", "own <import path>",
#                   "alone <import path>" and "first <import path>" lines
#                   (scripts/ci/macos-beside-packages.txt); "#" starts a comment
#
# "beside" prints the packages that run beside that part, or nothing when it
# has none. "own" prints the package that has a job to itself. The other two are
# for the job "other packages": "alone" prints the ones it runs first, with
# nothing beside them, and "other" the ones it runs after that: those on "first"
# lines, then the packages of the list that the file doesn't name. go test starts
# packages in the order it's given them.
#
# This doesn't check that the jobs hold every package once. unit-suite.sh does,
# on Linux and before any test, with this script and the same file. So a name
# is printed as the file gives it, and it fails there when that leaves a package
# in no run or in two, or names one that doesn't exist.
#
# Exit 2 for bad arguments, a file that can't be read, a line that isn't two
# words, and a <beside-file> that names nothing.
#
# awk only: the macOS runner's /bin/bash is 3.2, without associative arrays.

set -euo pipefail

usage() {
  echo "usage: macos-packages.sh beside <index> <beside-file> | own <beside-file> | alone|other <package-list> <beside-file>" >&2
  exit 2
}

case "$#:${1:-}" in 2:own | 3:beside | 3:alone | 3:other) ;; *) usage ;; esac
what=$1
index=""
list=/dev/null
beside=${!#}
case "$what" in
  beside)
    index=$2
    case "$index" in [0-3]) ;; *) usage ;; esac
    ;;
  own)
    index=own
    ;;
  alone)
    index=alone
    list=$2
    ;;
  other)
    index=first
    list=$2
    ;;
esac
for f in "$list" "$beside"; do
  if [ ! -r "$f" ]; then
    echo "::error::macos-packages.sh: cannot read $f" >&2
    exit 2
  fi
done

awk -v what="$what" -v k="$index" -v beside="$beside" '
BEGIN {
  while ((getline line < beside) > 0) {
    lineno++
    sub(/#.*/, "", line)
    # Trim both ends: split would keep an empty field for blanks there.
    sub(/^[ \t]+/, "", line)
    sub(/[ \t]+$/, "", line)
    if (line == "") continue
    if (split(line, f, /[ \t]+/) != 2) {
      print "::error::macos-packages.sh: line " lineno " of " beside " is not \"<index> <import path>\", \"own <import path>\", \"alone <import path>\" or \"first <import path>\"" > "/dev/stderr"
      bad = 1
      exit 2
    }
    named[f[2]] = 1
    names++
    if (f[1] == k) print f[2]
  }
  close(beside)
  if (!names) {
    print "::error::macos-packages.sh: " beside " names no package" > "/dev/stderr"
    bad = 1
    exit 2
  }
}
what == "other" && NF && !($1 in named) { print $1 }
END { if (bad) exit 2 }
' "$list"
