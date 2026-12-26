#!/usr/bin/env bash
# macos-packages.sh -- picks the packages a macOS unit job runs, apart from
# internal/cli.
#
# Usage: scripts/ci/macos-packages.sh beside <index> <beside-file>
#        scripts/ci/macos-packages.sh other <package-list> <beside-file>
#
#   <index>         the internal/cli part the job runs: 0, 1 or 2 (CLI_INDEX in
#                   .github/workflows/test.yml)
#   <package-list>  every package but internal/cli, one import path per line
#   <beside-file>   "<index> <import path>" lines
#                   (scripts/ci/macos-beside-packages.txt); "#" starts a comment
#
# "beside" prints the packages that run beside that part, or nothing when it
# has none. "other" prints the packages of the list that the file doesn't name.
#
# This doesn't check that the jobs hold every package once. unit-suite.sh does,
# on Linux and before any test, with this script and the same file. So a name
# is printed as the file gives it, and it fails there when that leaves a package
# in no job or in two, or names one that doesn't exist.
#
# Exit 2 for bad arguments, a file that can't be read, a line that isn't two
# words, and a <beside-file> that names nothing.
#
# awk only: the macOS runner's /bin/bash is 3.2, without associative arrays.

set -euo pipefail

usage() {
  echo "usage: macos-packages.sh beside <index> <beside-file> | other <package-list> <beside-file>" >&2
  exit 2
}

[ "$#" -eq 3 ] || usage
what=$1
index=""
list=/dev/null
beside=$3
case "$what" in
  beside)
    index=$2
    case "$index" in [012]) ;; *) usage ;; esac
    ;;
  other) list=$2 ;;
  *) usage ;;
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
      print "::error::macos-packages.sh: line " lineno " of " beside " is not \"<index> <import path>\"" > "/dev/stderr"
      bad = 1
      exit 2
    }
    named[f[2]] = 1
    names++
    if (what == "beside" && f[1] == k) print f[2]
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
