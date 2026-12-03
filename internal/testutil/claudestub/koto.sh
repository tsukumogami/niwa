#!/bin/sh
# koto: the stand-in for koto that the copy-rule stub installs beside its
# `claude`, for tests only. It answers the two reads niwa retask makes before
# it wakes a worker, so a test never reads the host's koto store:
#
#   - `session list` lists an anchor, anchor-<id>, for every session the
#     claude stub holds, with no execution directory.
#   - `decisions open --at <position> ...` reports no open question.
#
# Anything else exits 2. stub.go documents both stubs.

LC_ALL=C
export LC_ALL

state="${FAKE_CLAUDE_STATE:?FAKE_CLAUDE_STATE is not set}"

case "$1 $2" in
"session list")
  printf '['
  sep=''
  for d in "$state"/sessions/*/; do
    [ -f "$d/sid" ] || continue
    printf '%s{"id":"anchor-%s","execution_dir":""}' "$sep" "$(cat "$d/sid")"
    sep=','
  done
  printf ']\n'
  ;;
"decisions open")
  printf '{"questions":[]}\n'
  ;;
*)
  printf 'koto stub: unsupported command: %s\n' "$*" >&2
  exit 2
  ;;
esac
