#!/usr/bin/env bash
# retry-download_test.sh -- checks .github/actions/ci-download/retry-download.sh.
#
# Sources the helper, stubs the command and `sleep`, and checks attempt
# counts, the pauses, the three message forms, exit status, the happy path's
# silence, injection, escaping, and that a command argument never reaches the
# helper's own output. The stub `sleep` moves a clock, so the default pauses
# are also held to the outage they are meant to outlast, up to a minute, and
# to a minute in all, without the test waiting for any of it. Also runs the
# executed form for exit status and usage.
#
# Then holds the tsuku install in .github/actions/ci-download/action.yml to
# the helper. It can't use it, so it carries a pause of its own, which has to
# be as long as the helper's last. The pause step is cut out of the action and
# run.
#
# Last, the flags that change one call: --pauses, --attempt-limit and
# --short-on. The script of the step "Install Infisical CLI" is cut out of
# .github/workflows/test.yml and run with a stand-in for tsuku, so its real
# attempts and pauses are what is checked, and no other step may use the flags.
#
# Usage: scripts/ci/retry-download_test.sh   (exit 0 when every case passes)

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
helper="$root/.github/actions/ci-download/retry-download.sh"
action="$root/.github/actions/ci-download/action.yml"
workflow="$root/.github/workflows/test.yml"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# shellcheck source=SCRIPTDIR/../../.github/actions/ci-download/retry-download.sh
. "$helper"

failures=0
fail() {
  echo "FAIL: $1"
  failures=$((failures + 1))
}
pass() {
  echo "PASS: $1"
}

# The stubs. `sleep` records its argument and moves the clock on by it instead
# of sleeping. `flaky` fails until its call count reaches SUCCEED_ON (0:
# never), exiting with FAIL_STATUS, and prints nothing. `outage` fails while
# the clock is short of OUTAGE_SECS, as a download does while its server is
# down. The counts are in files, since the helper runs in a subshell.
sleep() {
  echo "$1" >> "$work/sleeps"
  echo "$(($(cat "$work/clock") + $1))" > "$work/clock"
}
outage() {
  [ "$(cat "$work/clock")" -ge "$OUTAGE_SECS" ]
}
flaky() {
  local n
  n=$(($(cat "$work/calls") + 1))
  echo "$n" > "$work/calls"
  if [ "${SUCCEED_ON:-0}" -ne 0 ] && [ "$n" -ge "$SUCCEED_ON" ]; then
    return 0
  fi
  return "${FAIL_STATUS:-1}"
}

# run_case <succeed_on> [args to retry_download after the command]...
# Sets: out (the helper's output), status, calls, sleeps (space-joined).
run_case() {
  SUCCEED_ON=$1
  shift
  echo 0 > "$work/calls"
  echo 0 > "$work/clock"
  : > "$work/sleeps"
  status=0
  out=$(retry_download "$@") || status=$?
  calls=$(cat "$work/calls")
  sleeps=$(paste -s -d ' ' "$work/sleeps")
}

expect_eq() {
  if [ "$2" = "$3" ]; then
    pass "$1"
  else
    fail "$1: got [$2], want [$3]"
  fi
}

unset CI_INJECT_DOWNLOAD_FAILURE RETRY_DOWNLOAD_PAUSES

# Success on the first attempt: one call, no pause, no output.
run_case 1 tool 1.0 flaky
expect_eq "success-on-1 status" "$status" 0
expect_eq "success-on-1 calls" "$calls" 1
expect_eq "success-on-1 pauses" "$sleeps" ""
expect_eq "success-on-1 is silent" "$out" ""

# Success on the second attempt.
run_case 2 tool 1.0 flaky
expect_eq "success-on-2 status" "$status" 0
expect_eq "success-on-2 calls" "$calls" 2
expect_eq "success-on-2 pauses" "$sleeps" "10"
expect_eq "success-on-2 output" "$out" "::warning title=download::tool 1.0: attempt 1 of 3 failed; retrying in 10s"

# Success on the third attempt.
run_case 3 tool 1.0 flaky
expect_eq "success-on-3 status" "$status" 0
expect_eq "success-on-3 calls" "$calls" 3
expect_eq "success-on-3 pauses" "$sleeps" "10 50"
expect_eq "success-on-3 output" "$out" "::warning title=download::tool 1.0: attempt 1 of 3 failed; retrying in 10s
::warning title=download::tool 1.0: attempt 2 of 3 failed; retrying in 50s"

# Every attempt fails: three calls, the last status, the error line.
FAIL_STATUS=7
run_case 0 tool 1.0 flaky
unset FAIL_STATUS
expect_eq "fail-all status is the last attempt's" "$status" 7
expect_eq "fail-all calls" "$calls" 3
expect_eq "fail-all pauses" "$sleeps" "10 50"
expect_eq "fail-all output" "$out" "::warning title=download::tool 1.0: attempt 1 of 3 failed; retrying in 10s
::warning title=download::tool 1.0: attempt 2 of 3 failed; retrying in 50s
::error title=download::downloading tool 1.0 failed after 3 attempts"

last_pause=${sleeps##* }

# CI's requirements allow a minute of waiting for one download, so that one
# that never recovers still fails soon.
total=$(cat "$work/clock")
if [ "$total" -le 60 ]; then
  pass "the default pauses add up to at most 60 seconds"
else
  fail "the default pauses add up to $total seconds, more than 60"
fi

# The outage the default pauses are for: the last attempt starts a minute after
# the first failed. The attempts themselves take no time here, which is the
# hard case: on a runner they only add to the wait.
OUTAGE_SECS=59
run_case 0 tool 1.0 outage
if [ "$status" -eq 0 ]; then
  pass "a download gets past a short outage of $OUTAGE_SECS seconds"
else
  fail "a download gave up during a short outage of $OUTAGE_SECS seconds: $out"
fi

# Injection: only the exact value `true` skips attempt 1.
export CI_INJECT_DOWNLOAD_FAILURE=true
run_case 1 tool 1.0 flaky
expect_eq "injection status" "$status" 0
expect_eq "injection skips attempt 1's command" "$calls" 1
expect_eq "injection pauses" "$sleeps" "10"
expect_eq "injection output" "$out" "download: injected failure for tool 1.0 on attempt 1 of 3
::warning title=download::tool 1.0: attempt 1 of 3 failed; retrying in 10s"
for value in false TRUE 1 "" " true"; do
  export CI_INJECT_DOWNLOAD_FAILURE="$value"
  run_case 1 tool 1.0 flaky
  expect_eq "no injection for [$value]" "$calls/$out" "1/"
done
unset CI_INJECT_DOWNLOAD_FAILURE

# Escaping of %, CR and LF in the tool and version.
run_case 0 'to%ol' $'1.0\r\n::error::forged' flaky
expect_eq "escaping" "$(printf '%s\n' "$out" | tail -n 1)" "::error title=download::downloading to%25ol 1.0%0D%0A::error::forged failed after 3 attempts"
if printf '%s\n' "$out" | grep -q '^::error::forged'; then
  fail "a version with a newline started a second workflow command"
else
  pass "a version with a newline starts no second workflow command"
fi

# A distinctive argument never appears in the helper's own output.
secret_arg="arg-$RANDOM-do-not-print"
quiet_fail() { return 1; }
echo 0 > "$work/calls"
out=$(retry_download tool 1.0 quiet_fail "$secret_arg") || true
case "$out" in
  *"$secret_arg"*) fail "the command's argument appeared in the helper's output" ;;
  *) pass "the command's argument never appears in the helper's output" ;;
esac

# The pause override, for tests only.
RETRY_DOWNLOAD_PAUSES="0 0" run_case 0 tool 1.0 flaky
expect_eq "RETRY_DOWNLOAD_PAUSES overrides the pauses" "$sleeps" "0 0"

# Sourced usage error.
status=0
retry_download tool 1.0 2>/dev/null || status=$?
expect_eq "sourced usage error" "$status" 64

# The executed form. A real sleep would make this slow, so the pauses are 0.
status=0
RETRY_DOWNLOAD_PAUSES="0 0" bash "$helper" --tool t --version v -- true >/dev/null 2>&1 || status=$?
expect_eq "executed success" "$status" 0
status=0
RETRY_DOWNLOAD_PAUSES="0 0" bash "$helper" --tool t --version v -- sh -c 'exit 3' >/dev/null 2>&1 || status=$?
expect_eq "executed failure returns the last status" "$status" 3
for args in "--version v -- true" "--tool t -- true" "--tool t --version v true" "--tool t --version v --"; do
  status=0
  # shellcheck disable=SC2086 # the cases are word lists on purpose
  bash "$helper" $args >/dev/null 2>&1 || status=$?
  expect_eq "executed usage error for [$args]" "$status" 64
done

# The tsuku install's own pause. The step is found by its name; when it isn't
# there, nothing is cut out and the counts below fail.
step="Pause before the second tsuku attempt"
awk -v name="    - name: $step" '
  /^    - / { in_step = ($0 == name); in_run = 0 }
  in_step && $0 == "      run: |" { in_run = 1; next }
  in_run && $0 != "" && substr($0, 1, 8) != "        " { in_run = 0 }
  in_run { print substr($0, 9) }
' "$action" > "$work/pause-step.sh"
expect_eq "steps named [$step]" "$(grep -cFx -- "    - name: $step" "$action" || true)" 1
: > "$work/sleeps"
echo 0 > "$work/clock"
# shellcheck source=/dev/null
out=$(. "$work/pause-step.sh")
tsuku_pause=$(paste -s -d ' ' "$work/sleeps")
expect_eq "the tsuku pause" "$tsuku_pause" "50"
expect_eq "the tsuku pause is the helper's last" "$tsuku_pause" "$last_pause"
case "$out" in
  "::warning title=download::tsuku "*": attempt 1 of 2 failed; retrying in ${tsuku_pause}s") pass "the tsuku warning names the pause it takes" ;;
  *) fail "the tsuku warning doesn't name the pause it takes, [$tsuku_pause]: got [$out]" ;;
esac
# A second pause, under another name, would escape the checks above.
expect_eq "pauses in the ci-download action" "$(grep -cE '(^|[^[:alnum:]_-])sleep +[0-9$"]' "$action" || true)" 1

# The flags. These cases run the executed form, so the stand-ins are programs
# on a PATH of their own: `sleep` records its argument, and `tsuku` fails with
# the text in $work/says until its call count reaches SUCCEED_ON (0: never),
# then installs an infisical that reports SHIPS.
mkdir -p "$work/bin" "$work/runner"
cat > "$work/bin/sleep" <<'EOS'
#!/usr/bin/env bash
echo "$1" >> "$WORK/sleeps"
EOS
cat > "$work/bin/tsuku" <<'EOS'
#!/usr/bin/env bash
n=$(($(cat "$WORK/calls") + 1))
echo "$n" > "$WORK/calls"
echo "$TSUKU_HOME|$*" > "$WORK/called-with"
if [ "$SUCCEED_ON" -eq 0 ] || [ "$n" -lt "$SUCCEED_ON" ]; then
  cat "$WORK/says" >&2
  exit 6
fi
mkdir -p "$TSUKU_HOME/tools/current"
printf '#!/bin/sh\necho "infisical version %s"\n' "$SHIPS" > "$TSUKU_HOME/tools/current/infisical"
chmod +x "$TSUKU_HOME/tools/current/infisical"
EOS
chmod +x "$work/bin/sleep" "$work/bin/tsuku"

# run_program <command>...: like run_case, for a program.
run_program() {
  echo 0 > "$work/calls"
  : > "$work/sleeps"
  status=0
  out=$(WORK="$work" PATH="$work/bin:$PATH" "$@" 2>&1) || status=$?
  calls=$(cat "$work/calls")
  sleeps=$(paste -s -d ' ' "$work/sleeps")
}

# The Infisical step's script, and the version it pins.
step="Install Infisical CLI"
awk -v name="      - name: $step" '
  /^      - / { in_step = ($0 == name); in_run = 0 }
  in_step && $0 == "        run: |" { in_run = 1; next }
  in_run && $0 != "" && substr($0, 1, 10) != "          " { in_run = 0 }
  in_run { print substr($0, 11) }
' "$workflow" > "$work/infisical-step.sh"
expect_eq "steps named [$step]" "$(grep -cFx -- "      - name: $step" "$workflow" || true)" 1
pinned=$(sed -n 's/^          INFISICAL_CLI_VERSION: //p' "$workflow")

# run_step <succeed_on> <what a failed attempt says> [version it installs]
run_step() {
  rm -rf "$work/runner/infisical-tsuku"
  printf '%s\n' "$2" > "$work/says"
  run_program env SUCCEED_ON="$1" SHIPS="${3:-$pinned}" RUNNER_TEMP="$work/runner" \
    GITHUB_WORKSPACE="$root" INFISICAL_CLI_VERSION="$pinned" bash "$work/infisical-step.sh"
}

run_step 1 ""
expect_eq "infisical: success-on-1" "$status/$calls/$sleeps" "0/1/"
expect_eq "infisical: success-on-1 output" "$out" "infisical version $pinned"
expect_eq "infisical: tsuku's home and arguments" "$(cat "$work/called-with")" "$work/runner/infisical-tsuku|install infisical@$pinned"

# A failure --short-on doesn't know counts as an outage.
run_step 4 "a message nobody foresaw"
expect_eq "infisical: fails a few times, then works" "$status/$calls/$sleeps" "0/4/10 50 60"
run_step 0 "a message nobody foresaw"
expect_eq "infisical: never works" "$status/$calls/$sleeps" "6/6/10 50 60 60 120"
expect_eq "infisical: the error names the download" "$(printf '%s\n' "$out" | tail -n 1)" \
  "::error title=download::downloading infisical $pinned failed after 6 attempts"
total=0
for pause in $sleeps; do total=$((total + pause)); done
if [ "$total" -gt 60 ] && [ "$total" -le 300 ]; then
  pass "infisical: the pauses add up to $total seconds, at most 300"
else
  fail "infisical: the pauses add up to $total seconds, want more than 60 and at most 300"
fi

# What waiting can't mend gets the usual attempts and pauses.
for says in "upstream checksum mismatch for cli.tar.gz:" \
  "installation verification failed: pattern not found" \
  "version 9.9.9 not found for Infisical/cli"; do
  run_step 0 "$says"
  expect_eq "infisical: [$says] stops after 3" "$status/$calls/$sleeps" "6/3/10 50"
  expect_eq "infisical: [$says] error line" "$(printf '%s\n' "$out" | tail -n 1)" \
    "::error title=download::downloading infisical $pinned failed after 3 attempts"
done

# Another version than the pinned one is refused at once.
run_step 1 "" 0.0.1
expect_eq "infisical: a wrong version isn't retried" "$status/$calls/$sleeps" "1/1/"
expect_eq "infisical: a wrong version's error" "$(printf '%s\n' "$out" | tail -n 1)" \
  "::error::expected infisical $pinned, got: infisical version 0.0.1"

# --attempt-limit ends an attempt that hangs. The real timeout runs here.
if command -v timeout >/dev/null 2>&1; then
  start=$SECONDS
  run_program bash "$helper" --tool t --version v --pauses "1 2 3" --attempt-limit 1 --short-on x -- tail -f /dev/null
  expect_eq "a hanging attempt is stopped and retried" "$status/$sleeps" "124/1 2 3"
  expect_eq "a hanging attempt's error" "$(printf '%s\n' "$out" | tail -n 1)" "::error title=download::downloading t v failed after 4 attempts"
  run_program bash "$helper" --tool t --version v --attempt-limit 1 -- tail -f /dev/null
  expect_eq "--attempt-limit alone keeps the usual attempts and pauses" "$status/$sleeps" "124/10 50"
  if [ $((SECONDS - start)) -lt 30 ]; then
    pass "seven hanging attempts end soon"
  else
    fail "seven hanging attempts took $((SECONDS - start)) seconds"
  fi
else
  echo "SKIP: --attempt-limit needs GNU timeout, which isn't here"
fi

# --pauses wins over the variable the other cases shorten the pauses with.
run_program env RETRY_DOWNLOAD_PAUSES="7 7" bash "$helper" --tool t --version v --pauses "1 2 3" -- false
expect_eq "--pauses wins over RETRY_DOWNLOAD_PAUSES" "$status/$sleeps" "1/1 2 3"

# The environment can't set what the flags set, and without them the executed
# form keeps today's attempts and pauses.
run_program env _retry_download_pauses="1 1 1 1" _retry_download_limit=1 _retry_download_short_on=. \
  bash "$helper" --tool t --version v -- false
expect_eq "no flags: the usual attempts and pauses" "$status/$sleeps" "1/10 50"
for flags in "--pauses|" "--pauses|a b" "--pauses|1  2" "--attempt-limit|0" "--attempt-limit|x" "--short-on|"; do
  run_program bash "$helper" --tool t --version v "${flags%%|*}" "${flags#*|}" -- true
  expect_eq "usage error for [$flags]" "$status" 64
done

# One exception, for one download: only that step may use the flags.
users=$(grep -rnE --include='*.yml' --include='*.yaml' -e '--(pauses|attempt-limit|short-on)' \
  "$root/.github/workflows" "$root/.github/actions" | grep -vE '^[^:]+:[0-9]+: *#' || true)
expect_eq "calls that use the flags" "$(printf '%s\n' "$users" | grep -c .)" 1
case "$users" in
  "$workflow":*"--tool infisical "*) pass "the one call with the flags is infisical's" ;;
  *) fail "the flags are used outside the infisical install: $users" ;;
esac

if [ "$failures" -ne 0 ]; then
  echo "retry-download_test: $failures case(s) failed"
  exit 1
fi
echo "retry-download_test: all cases passed"
