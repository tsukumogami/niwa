#!/bin/sh
# claude: niwa's copy-rule stub of Claude Code, for tests only. stub.go in
# this directory documents what it models and the knobs it reads.
#
# Shell functions share one variable namespace, so each function below uses
# variable names of its own.

LC_ALL=C
export LC_ALL

state="${FAKE_CLAUDE_STATE:?FAKE_CLAUDE_STATE is not set}"
log="${FAKE_CLAUDE_LOG:?FAKE_CLAUDE_LOG is not set}"
sessions="$state/sessions"
jobs="$HOME/.claude/jobs"
mkdir -p "$sessions" "$jobs"
# Claude Code keeps its process records in a sessions folder beside its jobs;
# a file no-process-records in the state directory stands for one that doesn't.
[ -f "$state/no-process-records" ] || mkdir -p "$HOME/.claude/sessions"

# Every invocation is logged first: a record marker, then each argument, each
# terminated by a NUL byte.
{
  printf '\001CALL\000'
  for a in "$@"; do printf '%s\000' "$a"; done
} >> "$log"

# knob NAME prints a behavior knob: the file $state/knob-NAME when there is
# one, else $FAKE_CLAUDE_NAME. NAME is always one of the fixed names below.
knob() {
  if [ -f "$state/knob-$1" ]; then
    cat "$state/knob-$1"
    return
  fi
  eval "printf '%s' \"\${FAKE_CLAUDE_$1:-}\""
}

# json_str prints $1 escaped for a JSON string.
json_str() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/	/\\t/g' |
    awk 'BEGIN { ORS = "" } NR > 1 { print "\\n" } { print }'
}

# flags_json prints the arguments before a bare "--" as a JSON array.
flags_json() {
  fj_out='['
  fj_sep=''
  for fj_a in "$@"; do
    [ "$fj_a" = -- ] && break
    fj_out="$fj_out$fj_sep\"$(json_str "$fj_a")\""
    fj_sep=','
  done
  printf '%s]' "$fj_out"
}

# prompt_of prints the argument after the first bare "--".
prompt_of() {
  po_seen=0
  for po_a in "$@"; do
    if [ "$po_seen" = 1 ]; then
      printf '%s' "$po_a"
      return
    fi
    [ "$po_a" = -- ] && po_seen=1
  done
}

# ver_lt succeeds when version $1 is older than $2, or isn't a version.
ver_lt() {
  awk -v a="$1" -v b="$2" 'BEGIN {
    if (a !~ /^[0-9]+\.[0-9]+\.[0-9]+/) exit 0
    split(a, x, "."); split(b, y, ".")
    for (i = 1; i <= 3; i++) {
      if (x[i] + 0 < y[i] + 0) exit 0
      if (x[i] + 0 > y[i] + 0) exit 1
    }
    exit 1
  }'
}

# mint prints a fresh session id.
mint() {
  mn_n=$(cat "$state/counter" 2>/dev/null || echo 0)
  mn_n=$((mn_n + 1))
  printf '%s' "$mn_n" > "$state/counter"
  printf 'c0de%04x-%04x-4%03x-8%03x-%012x' "$mn_n" "$mn_n" "$mn_n" "$mn_n" "$mn_n"
}

# new_session SHORT SID CWD RESPAWN starts a live, idle session.
new_session() {
  ns_d="$sessions/$1"
  mkdir -p "$ns_d"
  printf '%s' "$2" > "$ns_d/sid"
  printf '%s' "$3" > "$ns_d/cwd"
  printf 1 > "$ns_d/alive"
  # A pid no system assigns (above any pid_max), so a check of the process
  # behind it finds none; PROCESS=real gives the session a real one instead.
  printf '%s' "$((2000000000 + $(cat "$state/counter" 2>/dev/null || echo 0)))" > "$ns_d/pid"
  [ "$(knob PROCESS)" = real ] && start_proc "$ns_d"
  printf idle > "$ns_d/status"
  printf 0 > "$ns_d/settle"
  printf done > "$ns_d/state"
  printf idle > "$ns_d/tempo"
  printf '%s' "$4" > "$ns_d/respawn"
  : > "$ns_d/extra"
  if [ "$(knob ARMED)" = 1 ]; then
    printf working > "$ns_d/state"
    printf '%s' '"inFlight":{"tasks":1,"kinds":["session_cron"]}' > "$ns_d/extra"
  fi
}

# write_job SHORT writes the session's job state.
write_job() {
  wj_d="$sessions/$1"
  wj_extra=$(cat "$wj_d/extra" 2>/dev/null)
  [ -n "$wj_extra" ] && wj_extra=",$wj_extra"
  wj_respawn=$(cat "$wj_d/respawn" 2>/dev/null)
  [ -n "$wj_respawn" ] || wj_respawn='[]'
  # A job resumed under a new id keeps the id it started under (job_sid) and
  # names the one it runs under, which the row lists, as its resume id.
  wj_sid=$(cat "$wj_d/sid")
  if [ -s "$wj_d/job_sid" ]; then
    wj_extra=",\"resumeSessionId\":\"$(json_str "$wj_sid")\"$wj_extra"
    wj_sid=$(cat "$wj_d/job_sid")
  fi
  mkdir -p "$jobs/$1"
  printf '{"sessionId":"%s","template":"bg","cwd":"%s","state":"%s","tempo":"%s","respawnFlags":%s%s}\n' \
    "$(json_str "$wj_sid")" "$(json_str "$(cat "$wj_d/cwd")")" \
    "$(cat "$wj_d/state")" "$(cat "$wj_d/tempo")" "$wj_respawn" "$wj_extra" > "$jobs/$1/state.json"
}

# transcript CWD SID PROMPT appends the prompt, as one line, to the session's
# transcript, under CLAUDE_CONFIG_DIR when it is set, as Claude Code writes it.
transcript() {
  tr_enc=$(printf '%s' "$1" | sed 's/[^A-Za-z0-9]/-/g')
  tr_dir="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$tr_enc"
  mkdir -p "$tr_dir"
  printf '{"type":"user","prompt":"%s"}\n' "$(json_str "$3")" >> "$tr_dir/$2.jsonl"
}

# shows_process DIR succeeds while the session's row still shows a pid and a
# status.
shows_process() {
  sp_settle=$(cat "$1/settle" 2>/dev/null)
  [ "$(cat "$1/alive")" = 1 ] || [ "${sp_settle:-0}" -gt 0 ]
}

# start_proc DIR gives the session a real worker process: one that runs while
# DIR/hold exists (for at most a minute), whose pid the listing shows.
# start_proc DIR starts the session's real worker process. It runs the same
# loop as stub.go's holdLoop; keep the two in step.
start_proc() {
  : > "$1/hold"
  : > "$1/real"
  (
    sp_i=0
    while [ -e "$1/hold" ] && [ "$sp_i" -lt 1200 ]; do
      sleep 0.05
      sp_i=$((sp_i + 1))
    done
  ) < /dev/null > /dev/null 2>&1 &
  printf '%s' "$!" > "$1/pid"
  # The hold file names the process it holds, so an end_proc timer left from
  # an earlier process can't end this one.
  printf '%s' "$!" > "$1/hold"
}

# proc_running DIR succeeds while the session's real worker process runs. Like
# niwa's own liveness check, it counts a zombie as running: the loop is
# orphaned when this script exits, so these tests need an init that reaps
# orphans (any host or CI runner does; a container needs --init).
proc_running() {
  [ -f "$1/real" ] || return 1
  pr_pid=$(cat "$1/pid")
  case $pr_pid in '' | *[!0-9]*) return 1 ;; esac
  kill -0 "$pr_pid" 2> /dev/null
}

# end_proc DIR ends the session's real worker process after LINGER seconds
# (at once when unset), the way Claude Code's worker outlives a stop while it
# writes its exit hand-off.
end_proc() {
  [ -f "$1/real" ] || return 0
  ep_linger=$(knob LINGER)
  if [ -z "$ep_linger" ] || [ "$ep_linger" = 0 ]; then
    rm -f "$1/hold"
    return 0
  fi
  ep_token=$(cat "$1/hold" 2> /dev/null || true)
  (
    sleep "$ep_linger"
    [ "$(cat "$1/hold" 2> /dev/null || true)" = "$ep_token" ] && rm -f "$1/hold"
  ) < /dev/null > /dev/null 2>&1 &
}

list() {
  printf '['
  ls_sep=''
  for ls_d in "$sessions"/*; do
    [ -d "$ls_d" ] || continue
    [ -f "$ls_d/hidden" ] && continue
    ls_live=''
    ls_show=0
    if [ "$(cat "$ls_d/alive")" = 1 ]; then
      ls_show=1
    else
      ls_settle=$(cat "$ls_d/settle" 2>/dev/null)
      if [ "${ls_settle:-0}" -gt 0 ]; then
        ls_show=1
        printf '%s' "$((ls_settle - 1))" > "$ls_d/settle"
      fi
    fi
    if [ "$ls_show" = 1 ]; then
      ls_live=",\"pid\":$(cat "$ls_d/pid")"
      ls_st=$(cat "$ls_d/status")
      [ -n "$ls_st" ] && ls_live="$ls_live,\"status\":\"$(json_str "$ls_st")\""
      ls_wf=$(cat "$ls_d/waiting_for" 2>/dev/null)
      [ -n "$ls_wf" ] && ls_live="$ls_live,\"waitingFor\":\"$(json_str "$ls_wf")\""
    fi
    ls_sid=$(cat "$ls_d/sid")
    ls_other=$(cat "$ls_d/other_id" 2>/dev/null)
    if [ "${ls_other:-0}" -gt 0 ]; then
      # stub.go's TemporaryID gives the same id.
      ls_sid="0ddba11e-0000-4000-8000-0000$(basename "$ls_d")"
      # Renamed into place, so a listing run at the same time reads a count.
      printf '%s' "$((ls_other - 1))" > "$ls_d/other_id.$$" && mv "$ls_d/other_id.$$" "$ls_d/other_id"
    fi
    printf '%s{"id":"%s","sessionId":"%s","cwd":"%s"%s}' "$ls_sep" \
      "$(json_str "$(basename "$ls_d")")" "$(json_str "$ls_sid")" \
      "$(json_str "$(cat "$ls_d/cwd")")" "$ls_live"
    ls_sep=','
  done
  printf ']\n'
}

launch() {
  la_prompt=$(prompt_of "$@")
  la_sid=$(mint)
  la_short=$(printf '%s' "$la_sid" | cut -c1-8)
  la_cwd=$(pwd -P)
  new_session "$la_short" "$la_sid" "$la_cwd" "$(flags_json "$@")"
  write_job "$la_short"
  transcript "$la_cwd" "$la_sid" "$la_prompt"
  printf 'backgrounded · %s\n' "$la_short"
}

wake() {
  wk_sid="$1"
  shift
  printf '%s' "$(pwd -P)" > "$state/last-wake-cwd"
  wk_prompt=$(prompt_of "$@")
  printf '%s' "${ANTHROPIC_MODEL-}" > "$state/last-wake-model"
  wk_short=''
  for wk_d in "$sessions"/*; do
    [ -d "$wk_d" ] || continue
    [ "$(cat "$wk_d/sid")" = "$wk_sid" ] && wk_short=$(basename "$wk_d")
  done

  if [ -z "$wk_short" ]; then
    # No job entry: Claude Code starts a worker on the conversation, under
    # its own id, with the options this resume passed.
    wk_short=$(printf '%s' "$wk_sid" | cut -c1-8)
    new_session "$wk_short" "$wk_sid" "$(pwd -P)" "$(flags_json "$@")"
    write_job "$wk_short"
    transcript "$(pwd -P)" "$wk_sid" "$wk_prompt"
    printf 'backgrounded · %s\n' "$wk_short"
    return 0
  fi

  wk_dir="$sessions/$wk_short"
  wk_copy=0
  if [ "$#" -ne 2 ] || [ "$1" != -- ]; then wk_copy=1; fi
  wk_ver=$(knob VERSION)
  ver_lt "${wk_ver:-2.1.314}" 2.1.314 && wk_copy=1
  [ "$(knob ALWAYS_COPY)" = 1 ] && wk_copy=1
  wk_why="could not be continued"
  shows_process "$wk_dir" && wk_copy=1 && wk_why="is already running in the background"
  # Claude Code's daemon counts the session as running until the worker's
  # process exits, whatever the listing shows.
  proc_running "$wk_dir" && wk_copy=1 && wk_why="is already running in the background"
  wk_cwd=$(cat "$wk_dir/cwd")

  if [ "$wk_copy" = 1 ]; then
    wk_nsid=$(mint)
    wk_nshort=$(printf '%s' "$wk_nsid" | cut -c1-8)
    [ "$(knob COPY_SHORT)" = same ] && wk_nshort=$wk_short
    # A copy keeps only the flags on its command line, and takes its model from
    # ANTHROPIC_MODEL, else the machine default.
    wk_flags=$(flags_json "$@")
    wk_model="\"--model\",\"$(json_str "${ANTHROPIC_MODEL:-host-default}")\""
    if [ "$wk_flags" = '[]' ]; then
      wk_flags="[$wk_model]"
    else
      wk_flags="${wk_flags%]},$wk_model]"
    fi
    new_session "$wk_nshort" "$wk_nsid" "$wk_cwd" "$wk_flags"
    write_job "$wk_nshort"
    transcript "$wk_cwd" "$wk_nsid" "$wk_prompt"
    # Claude Code 2.1.337 prints the new handle on standard output and its
    # note on why it started a copy on standard error.
    printf 'backgrounded · %s\n' "$wk_nshort"
    printf 'note: session %s %s, so this started a copy as %s. `claude attach %s` opens the original.\n' "$wk_short" "$wk_why" "$wk_nshort" "$wk_short" >&2
    return 0
  fi

  if [ "$(knob WAKE)" = untrusted ]; then
    # What Claude Code 2.1.353 prints where it doesn't trust the directory.
    printf 'Workspace not trusted. Run `claude` in %s once and accept the trust prompt, then retry. Your message is saved and will be delivered when session %s next starts.\n' "$(pwd -P)" "$wk_short" >&2
    exit 1
  fi

  # The continued session's transcript is in the folder of the directory the
  # wake ran from, which is the only one Claude Code looks in.
  transcript "$(pwd -P)" "$wk_sid" "$wk_prompt"
  case "$(knob WAKE)" in
    dead) ;;
    vanish) : > "$wk_dir/hidden" ;;
    *)
      printf 1 > "$wk_dir/alive"
      printf idle > "$wk_dir/status"
      rm -f "$wk_dir/waiting_for"
      [ -f "$wk_dir/real" ] && start_proc "$wk_dir"
      ;;
  esac
  wk_other=$(knob WAKE_OTHER_ID)
  [ -n "$wk_other" ] && printf '%s' "$wk_other" > "$wk_dir/other_id"
  printf idle > "$wk_dir/tempo"
  if [ -s "$wk_dir/extra" ]; then printf working > "$wk_dir/state"; else printf done > "$wk_dir/state"; fi
  wk_rs=$(knob WAKE_RESPAWN)
  if [ -n "$wk_rs" ]; then printf '%s' "$wk_rs" > "$wk_dir/respawn"; fi
  write_job "$wk_short"
  printf 'backgrounded · %s\n' "$wk_short"
  wk_note=$(knob WAKE_NOTE)
  [ -z "$wk_note" ] || printf 'note: woke session %s with its saved options (%s)\n' "$wk_short" "$wk_note" >&2
}

# check_short refuses an id that can't name a session directory.
check_short() {
  case "$1" in
    '' | */* | .* | -*)
      echo "stub claude: bad id" >&2
      exit 1
      ;;
  esac
}

case "${1:-}" in
  --version)
    ve=$(knob VERSION)
    printf '%s (Claude Code)\n' "${ve:-2.1.314}"
    ;;
  agents)
    list
    ;;
  stop)
    check_short "${2:-}"
    if [ "$(knob STOP_FAIL)" = 1 ]; then
      echo "stub claude: stop failed" >&2
      exit 1
    fi
    st_d="$sessions/$2"
    if [ ! -d "$st_d" ]; then
      echo "No job matching $2" >&2
      exit 1
    fi
    if [ "$(cat "$st_d/alive")" = 1 ]; then
      printf 0 > "$st_d/alive"
      rm -f "$st_d/waiting_for"
      end_proc "$st_d"
      st_n=$(knob SETTLE_LISTINGS)
      printf '%s' "${st_n:-2}" > "$st_d/settle"
      # A job whose turn had ended (done) keeps its state: claude stop leaves
      # it alone. One stopped mid-turn reads stopped once the process is gone,
      # unless STOP_KEEPS_STATE=1 holds it where it was.
      st_state=$(sed -n 's/.*"state":"\([^"]*\)".*/\1/p' "$jobs/$2/state.json" 2>/dev/null)
      [ -n "$st_state" ] || st_state=$(cat "$st_d/state")
      if [ "$st_state" != done ] && [ "$(knob STOP_KEEPS_STATE)" != 1 ]; then
        printf stopped > "$st_d/state"
        printf idle > "$st_d/tempo"
        write_job "$2"
      fi
    fi
    echo "stopped $2"
    ;;
  rm)
    check_short "${2:-}"
    if [ "$(knob RM_FAIL)" = 1 ]; then
      echo "stub claude: rm failed" >&2
      exit 1
    fi
    rm_d="$sessions/$2"
    if [ ! -d "$rm_d" ]; then
      echo "No job matching $2" >&2
      exit 1
    fi
    if shows_process "$rm_d"; then
      echo "stub claude: session $2 is running; stop it first" >&2
      exit 1
    fi
    rm -rf "$rm_d" "$jobs/$2"
    echo "removed $2"
    ;;
  attach | logs)
    ;;
  --bg)
    shift
    # One line per launch or wake: the two wake variables it ran with, each
    # "unset" when it had none.
    printf '%s %s\n' "${KOTO_WAKE_WATCHER-unset}" "${KOTO_WAKE_WATCHER_ON-unset}" >> "$state/launch-wake-vars"
    if [ "${1:-}" = --resume ]; then
      wk_arg="${2:-}"
      shift 2
      wake "$wk_arg" "$@"
    else
      launch "$@"
    fi
    ;;
  *)
    echo "stub claude: unsupported invocation" >&2
    exit 1
    ;;
esac
