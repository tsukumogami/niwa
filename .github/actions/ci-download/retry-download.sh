#!/usr/bin/env bash
# retry-download.sh -- run a tool download, retrying it when it fails.
#
# A download that fails once (a release asset that returns an error, a rate
# limited API listing) should not fail the job, and one that keeps failing
# should fail it with a message that names the download, not a test.
#
# Executed:
#   retry-download.sh --tool <name> --version <version|latest>
#     [--pauses "<s> <s> ..."] [--attempt-limit <s>] [--short-on <regex>]
#     -- <command> [args...]
# Sourced:
#   . retry-download.sh
#   retry_download <tool> <version> <command> [args...]
# The sourced form takes a shell function name as the command, so several
# commands can run as one attempt. The command runs as an `if` condition, so
# `set -e` doesn't stop such a function at a failing line: end each step it
# must not pass with `|| return 1`.
#
# Up to 3 attempts, pausing 10 seconds before the second and 50 before the
# third. That is the minute of waiting CI's requirements allow for one
# download. When each attempt fails at once, the last one starts 60 seconds
# after the first failed, so an outage shorter than that doesn't fail the job.
# The tsuku install in action.yml can't use this helper and carries a pause of
# its own, as long as the last one here; scripts/ci/retry-download_test.sh
# fails when the two differ. RETRY_DOWNLOAD_PAUSES (space-separated seconds)
# overrides the pauses; it exists for the tests, and no workflow sets it.
#
# Three flags change one call and nothing else. They are for the download that
# has to come before a long job, where a longer wait costs minutes and saves
# the job: the Infisical CLI in .github/workflows/test.yml, the one exception
# to the minute that CI's requirements name.
#   --pauses "<s> <s> ..."  this call's pauses, whole seconds, in place of 10
#                           and 50, and of RETRY_DOWNLOAD_PAUSES when that is
#                           set. There is one attempt more than pauses.
#   --attempt-limit <s>     stop an attempt that is still running after this
#                           many seconds; it counts as failed. One that
#                           ignores the signal is killed 10 seconds later. The
#                           call then takes at most its pauses plus this limit
#                           and 10 seconds for each attempt. (Not so, with
#                           --short-on, for a command that leaves a child
#                           behind which ignores the signal and holds the
#                           output open; tsuku is a single process.) Needs GNU
#                           timeout, which the Linux runners have.
#   --short-on <regex>      a failed attempt whose output has a line matching
#                           this extended regular expression can't be helped by
#                           waiting (a wrong checksum, say), so no retry
#                           follows it once the usual 3 attempts are made. Any
#                           failure it doesn't match counts as an outage and
#                           gets every attempt: a message nobody foresaw then
#                           costs minutes, where the other way round it would
#                           fail a job that waiting could have saved. The
#                           command's error output goes to standard output.
#
# Exit status: 0 when an attempt succeeds; otherwise the last attempt's
# non-zero status, after the ::error line; 64 on a usage error.
#
# Output: the command's own output, plus at most these lines, and nothing on
# the happy path:
#   download: injected failure for <tool> <version> on attempt 1 of 3
#   ::warning title=download::<tool> <version>: attempt <n> of 3 failed; retrying in <s>s
#   ::error title=download::downloading <tool> <version> failed after 3 attempts
# With --pauses the 3 is that call's number of attempts; the error line always
# has the number of attempts made.
# The tool and version are escaped (% CR LF) so a value can't start another
# workflow command. The helper never prints the command, its arguments or an
# environment value.
#
# CI_INJECT_DOWNLOAD_FAILURE=true (exactly) makes attempt 1 fail without
# running the command, so a hand-triggered run can show the retry working.
# Workflows set it only on a workflow_dispatch that asks for it.

# Set by the flags of the executed form, for that one call. Assigned here so
# that nothing in the environment can set them.
_retry_download_pauses=""
_retry_download_limit=""
_retry_download_short_on=""
_retry_download_short=0

_retry_download_escape() {
  local s=$1
  s=${s//%/%25}
  s=${s//$'\r'/%0D}
  s=${s//$'\n'/%0A}
  printf '%s' "$s"
}

retry_download() {
  if [ "$#" -lt 3 ] || [ -z "$1" ] || [ -z "$2" ]; then
    echo "usage: retry_download <tool> <version> <command> [args...]" >&2
    return 64
  fi
  local usual_attempts=3
  local tool version max_attempts=$usual_attempts attempt=1 status=0 pause
  local -a pauses
  tool=$(_retry_download_escape "$1")
  version=$(_retry_download_escape "$2")
  shift 2
  if [ -n "$_retry_download_pauses" ]; then
    read -r -a pauses <<< "$_retry_download_pauses"
    max_attempts=$((${#pauses[@]} + 1))
  else
    read -r -a pauses <<< "${RETRY_DOWNLOAD_PAUSES:-10 50}"
  fi

  while :; do
    _retry_download_short=0
    if [ "$attempt" -eq 1 ] && [ "${CI_INJECT_DOWNLOAD_FAILURE:-}" = "true" ]; then
      echo "download: injected failure for ${tool} ${version} on attempt 1 of ${max_attempts}"
      status=1
    elif "$@"; then
      return 0
    else
      status=$?
    fi
    if [ "$attempt" -ge "$max_attempts" ] || { [ "$_retry_download_short" -eq 1 ] && [ "$attempt" -ge "$usual_attempts" ]; }; then
      echo "::error title=download::downloading ${tool} ${version} failed after ${attempt} attempts"
      return "$status"
    fi
    pause=${pauses[$((attempt - 1))]:-${pauses[${#pauses[@]} - 1]:-50}}
    echo "::warning title=download::${tool} ${version}: attempt ${attempt} of ${max_attempts} failed; retrying in ${pause}s"
    sleep "$pause"
    attempt=$((attempt + 1))
  done
}

# One attempt of a call that has --attempt-limit or --short-on. With
# --short-on the output is held in a variable, never in a file, and printed
# when the attempt ends.
_retry_download_attempt() {
  local out status=0
  if [ -n "$_retry_download_limit" ]; then
    set -- timeout -k 10 "$_retry_download_limit" "$@"
  fi
  if [ -z "$_retry_download_short_on" ]; then
    "$@"
    return
  fi
  out=$("$@" 2>&1) || status=$?
  [ -z "$out" ] || printf '%s\n' "$out"
  if [ "$status" -ne 0 ] && grep -qE -- "$_retry_download_short_on" <<< "$out"; then
    _retry_download_short=1
  fi
  return "$status"
}

_retry_download_main() {
  local tool="" version="" have_sep=0
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --tool)
        [ "$#" -ge 2 ] || break
        tool=$2
        shift 2
        ;;
      --version)
        [ "$#" -ge 2 ] || break
        version=$2
        shift 2
        ;;
      --pauses)
        [ "$#" -ge 2 ] && [[ "$2" =~ ^[0-9]+(\ [0-9]+)*$ ]] || break
        _retry_download_pauses=$2
        shift 2
        ;;
      --attempt-limit)
        [ "$#" -ge 2 ] && [[ "$2" =~ ^[1-9][0-9]*$ ]] || break
        _retry_download_limit=$2
        shift 2
        ;;
      --short-on)
        [ "$#" -ge 2 ] && [ -n "$2" ] || break
        _retry_download_short_on=$2
        shift 2
        ;;
      --)
        have_sep=1
        shift
        break
        ;;
      *)
        break
        ;;
    esac
  done
  if [ -z "$tool" ] || [ -z "$version" ] || [ "$have_sep" -ne 1 ] || [ "$#" -lt 1 ]; then
    echo "usage: retry-download.sh --tool <name> --version <version|latest> [--pauses \"<s> <s> ...\"] [--attempt-limit <s>] [--short-on <regex>] -- <command> [args...]" >&2
    return 64
  fi
  if [ -n "$_retry_download_limit$_retry_download_short_on" ]; then
    set -- _retry_download_attempt "$@"
  fi
  retry_download "$tool" "$version" "$@"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  _retry_download_main "$@"
  exit $?
fi
