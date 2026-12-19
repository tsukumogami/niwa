---
schema: design/v1
status: Planned
problem: |
  The observer classes a stopped dispatched session from the listing, the
  job record, the transcript tail and the daemon log, and records whether
  acting work would bring it back, but it can't tell a usage limit's reset
  time, a retryable failed request from one only a person can fix, or a
  host restart from a crash, and nothing acts on its verdict. Bringing a
  session back means choosing between retask's wake in place and resume's
  relaunch, keeping the session's options and id, and sharing the
  dialog-unstick work's gate, limits and record.
decision: |
  Widen the observer's structured readers to keep the transcript's error
  kind and reset time, the job record's queued count and the host's boot
  time, and give `niwa stop`'s note a `by` field. A pure cause function
  turns those and the observer's per-session store into one cause word,
  checking a deliberate `niwa stop` before anything else, and a pure
  decision function runs the ordered table, recording on every host and
  build. On a host the shared marker arms, the dialog work's actor calls
  `Config.BringBack`, which wakes the session in place through retask's
  core or, when its entry is gone, relaunches it through a resume core
  extracted from `niwa resume`, always with the recorded options. State
  rides the dialog work's store under a per-session lock, start-at-login
  is a user service or launch agent written by `niwa observe at-login`,
  and recorded stops are captured from the observer's own record and
  replayed through the production code.
rationale: |
  Each reader already exists and stays structured, so no text is read and
  an unreadable value simply leaves the session alone. Letting retask
  refuse before resume runs keeps one owner for the "is the entry still
  listed" question and rules out copies. Sharing the dialog work's store,
  actor, gate and decision line keeps one switch and one count for both
  features. Writing login items as files avoids exec and works headless.
  Capturing from `Sources` gives fixtures that hold no text by
  construction. The cost is a dependency on the dialog work and on the
  unit-lifecycle over mark before any host can act.
upstream: docs/prds/PRD-session-resume-stopped.md
decision_provenance: inline-resolved
---

# DESIGN: session-resume-stopped

## Status

Planned

## Context and Problem Statement

The observer (`niwa observe run`, package `internal/observe`) runs a pass
every 120 seconds over the sessions that hold a marker in
`~/.niwa/observer/watched/`. For a session with no live process,
`stopped()` in `internal/observe/classify.go` reads, in a fixed order, the
listing row, removal's liveness verdict, the daemon log's last `bg` event
for the job, the transcript tail's turn end, and the row's `state`, and
returns one of the stopped classes: usage limit (`rate-limit-line`),
failed request (`request-error-line`), process died (`settled-crashed`,
`pid-gone`), retired by the runner (`retired-then-done`), stopped on
purpose (`stopped-killed`), or can't tell. Three of those carry
`would: bring-back`, and nothing acts on any of them.

The PRD asks the observer to decide, for each stopped dispatched session on
every pass, whether to bring it back and when, through a fixed ordered
table, and to bring it back only as the same session with the options it
was dispatched with. Several pieces of that are missing today:

- **Cause evidence.** The transcript reader decodes only `type`,
  `isSidechain`, `isApiErrorMessage`, `error` and `message.stop_reason`,
  and folds `server_error`, `invalid_request` and `authentication_failed`
  into one request-error value. The PRD needs those told apart: only a
  server or connection error is retried with a 5, 15, then 45 minute
  backoff; an authentication failure, a refused or rejected request, or an
  unknown error kind is `needs-person` and never brought back. It needs a
  usage limit's reset time, which the runner writes as a structured epoch
  value beside the error and which nothing reads today; the session comes
  back 2 minutes after it, and only when it lies after first seen and no
  more than 8 days out. It needs a host restart told from a crash: a stop
  whose boot time is later than the last pass that saw the session
  live, with that pass's class deciding the cause. And it needs a session
  retired while standing on a dialog kept as waiting on a person, though the classifier sets the dialog flag only
  for live rows.
- **Who acts and how.** Two existing paths bring a session back, and each
  refuses the other's case. A session whose job entry the runner still
  lists is `niwa retask`'s: its core wakes a `stoppedWithEntry` worker in
  place with a flagless `claude --bg --resume <id> -- <task>`, and the
  runner re-applies the options it saved for the job. A session whose
  entry or instance is gone is `niwa resume`'s, which relaunches with the
  launch record's flags and may move the session to a new id. Retask
  accepts only the CLI and `niwa watch` callers today; the dialog-unstick
  design adds an `observe` caller. Resume has no in-process caller, and
  when it re-keys a session the observer's marker keeps the old id.
- **Shared gate, limits and record.** The dialog-unstick work defines the
  per-host arm marker, the record-only path (`Config.Unstick` nil), the
  `decision` line kind, the per-session and host stores, and the 3
  attempts, 6 delivered wakes a day and 12 acts an hour limits. The PRD
  requires this feature to use the same switch, line kind and limits, with
  the daily and host limits counting both features' wakes.
- **Facts the unit-lifecycle work will own.** The over mark and the
  handoff record don't exist yet. Until they do, the over fact is
  unreadable, which blocks every act (`over-unreadable`), and a stop on
  purpose with no `niwa stop` record is `cause-unknown`.
- **Start at login.** niwa installs nothing that runs at login today, and
  the session-watcher PRD said so on purpose. The PRD adds an opt-in
  `[global] start_observer_at_login` setting, off by default, that installs
  a per-user login item; with it off, every niwa command's existing
  restart check starts the observer after a reboot.
- **Acceptance without live causes.** A usage limit, a failed request, a
  full context and a host restart can't be produced on demand, so the PRD
  asks for recorded stops: captured structured inputs, with message text
  removed, replayed through the same classification and decision code at a
  clock the replay sets, never counted toward a host's accuracy record.

The observer's import guard forbids `internal/observe` from importing
`internal/cli`, `internal/workspace` or `internal/watch`, and its runner may
exec only the listing and `claude --version`. Every act therefore has to
reach retask and resume through a function the CLI layer puts in
`observe.Config`, the way the dialog-unstick design's `Config.Unstick`
does.

## Decision Drivers

- **Never act on a guess.** An unreadable fact, unreadable cause evidence,
  or a cause the observer can't establish gives `cant-tell` and no act
  (PRD R2, R12). The design must make "unreadable" a value every reader
  returns, not a zero value that reads as "not held" or "not over".
- **Same session, same options, no copy.** A bring-back continues the
  session through retask's wake in place or resume's relaunch, never
  `--fork-session`, and never with an option that differs from the launch
  record (PRD R13). A drift or a copy is a `cant-tell` outcome, not a
  retry.
- **One gate, one record, shared limits with the dialog work.** The
  switch, the `decision` line kind, the act queue and the daily and host
  counters must be the same objects the dialog-unstick design builds, so
  that "6 wakes a day" and "12 acts an hour" hold across both features
  (PRD R5 orders 7 and 8, R18, R21).
- **Record-only before acting.** Every commit before the acting step
  leaves a build that records and can't wake or resume anything (PRD R19).
- **Restart-safe waits.** Backoffs, reset waits, attempt counts and the
  last recorded decision survive the observer's own restarts, and a
  restart can only lengthen a wait (PRD R3).
- **No text read or written.** Causes come from structured fields only; no
  line carries message text, error text or model-written text (PRD R6,
  R23).
- **Observer boundaries hold.** No new import of `internal/cli` from
  `internal/observe`, no new exec in the observer, and a pass cost of at
  most 50 ms for 50 sessions with nothing to act on (PRD R30).
- **Testable without real limits or reboots.** The fake runner, a test
  boot time and recorded stops cover every cause, and the replay path is
  the production path, not a copy of it (PRD R26).
- **Low cost to reach the dialog work's state.** The dialog-unstick work
  isn't merged yet. This design should extend its objects where they
  exist and name the minimum it needs from them where they don't, so the
  two can land in either order.

## Considered Options

### Decision 1: Where each cause's evidence comes from

Resolved inline.

The table needs to tell apart causes the observer's classes lump together
or don't see: a retryable failed request from one only a person can fix, a
usage limit with a reset time from one without, a host restart from a
crash, a retirement while on a dialog from an idle one, a deliberate stop
from a handover or a kill nobody recorded, and an idle-retired session
with work waiting from one without. The PRD allows only structured fields:
no message text, error text or model-written text.

Key assumptions:

- The runner keeps writing a usage limit's reset time as a numeric epoch
  value on the error line of the transcript.
- The runner's job record counts work it holds for a retired job in
  `inFlight.queued`. No recorded host has yet shown it above 0.

#### Chosen: Extend the observer's existing structured readers

Each cause comes from a reader the observer already has, widened to keep
one more structured value, or from state the observer keeps itself:

- **Error kind.** `sources.ReadTurnEnd` keeps the transcript error line's
  `error` value as a closed word: `rate_limit`, `server_error`,
  `authentication_failed`, `invalid_request`, or `other`. An
  `apiError` of `usage_limit_reached` also reads as `rate_limit`. Today
  three of these fold into one request-error value; the class stays the
  same, and the word rides beside it.
- **Reset time.** On the same error line the reader decodes only the
  numeric `resetsAt` under `apiErrorParams.rate_limit_info` and under
  `quotaLimits`. When both are present it takes the later one. A missing
  or non-numeric value is unreadable.
- **Host restart.** The host's boot time, read without exec: the `btime`
  line of `/proc/stat` on Linux, `kern.boottime` through
  `golang.org/x/sys/unix` (already a dependency) on macOS. The observer's
  per-session store keeps the session's last live class and the time it
  was first seen in it.
- **Retired on a dialog, idle at a restart.** The same stored last live
  class says whether the session stood on a dialog or had ended its turn
  before it stopped.
- **Deliberate stop.** `niwa stop` already writes a stop note
  (`niwa.stop-note/v1`), but so does retask before its own stop, so the
  note alone means only "niwa stopped it at some point". The note gains a
  `by` field, `stop` or `retask`. A note by `stop` written at or after
  the session's last live class's start time marks the stop deliberate,
  whatever class the stop has, and is checked before every other cause.
  A note written before the field existed has no `by` and reads as `stop`,
  so an old note never lets a session come back.
- **Handover.** Read through an interface the unit-lifecycle work fills.
  Until it does, the answer is "no handoff record", never "unreadable".
- **Queued work.** The job record's `inFlight.queued`, which the observer
  already reads job records for live rows to get; it now reads it for an
  idle-retired row too.

#### Alternatives Considered

**Corroborate a restart with the daemon log's adopt line.** The daemon
writes `bg adopt: adopted=N respawned=N dead=N` after it restarts, and
`dead` above 0 follows a reboot. It would need a second parser for a
signal the boot time already decides, and the line also appears after a
runner upgrade. Kept as a possible later check, not part of the rule.

**Read the job's detail text.** The runner writes a free-text detail that
sometimes names a context limit. The PRD forbids reading text a model
wrote, and its wording isn't stable.

**Treat any stop note as deliberate.** Retask writes a stop note before it
stops a live worker, so a session retask woke and that later crashed
would read as stopped on purpose and never come back.

### Decision 2: How the observer brings a session back

Resolved inline.

Retask and resume each own one case and refuse the other's: a session whose
job entry the runner still lists is woken in place by retask's core, and
resume refuses it because a resume would start a copy; a session whose
entry or instance is gone is resume's, and retask refuses it with
`job-entry-gone` or `instance-gone`. The observer package can't import the
CLI and can't exec anything but the listing and `claude --version`.

Key assumptions:

- The dialog-unstick work's `observe` retask caller, which accepts a
  `stoppedWithEntry` worker, and its `PreDeliver` hook land first.

#### Chosen: One `Config.BringBack` that tries retask's core and falls back to an extracted resume core

The CLI layer fills `observe.Config.BringBack`. It runs retask's core with
the `observe` caller and the fixed message. On a retask refusal of
`job-entry-gone` or `instance-gone`, and only then, it runs `resumeCore`,
extracted from `runResume`, with an `observe` caller that:

- refuses with `policy-tightened` where a hand-run resume would downgrade
  to the stricter permission mode a policy now forces, so the session
  never comes back with options that differ from its launch record;
- passes the fixed message as the prompt and appends ledger kind
  `observe` instead of `resume`;
- refuses a held session with `held-for-person`, as retask does.

Every resume, by hand or from the observer, that moves a session to a new
id now also moves the observer's marker and its store entry to the new id,
next to the session-state and hold moves resume already makes. That closes
a gap that exists today: a hand-run resume leaves the marker on the old id.

#### Alternatives Considered

**The observer picks the path from the listing row.** It already has the
row. But that copies retask's worker classification and can disagree with
it under a race; letting retask refuse keeps one owner for the decision.

**Exec `niwa resume` as a child process.** The observer's exec guard
forbids it, and a child's exit code loses the typed state word the record
needs.

**Always resume.** Resume refuses a listed entry because a resume would
start a copy, and the PRD forbids copies.

### Decision 3: Where state lives and how it's shared with the dialog work

Resolved inline.

The daily limit counts a session's delivered wakes from both features, and
the host limit counts both features' acts. The dialog-unstick design keeps
`wakes` in `~/.niwa/observer/unstick/<session>.json` and `acts` in
`~/.niwa/observer/unstick/host.json`, each written with an atomic rename,
and runs one actor goroutine with one queue slot per session. The
due-question-wake work (niwa#822) adds a second writer: its scheduled due
pass appends to the same `acts` list from outside the observer, so no
file here can assume the pass is its only writer.

Key assumptions:

- Readers of the dialog work's files ignore fields they don't know, so the
  schemas stay at v1 with fields added.

#### Chosen: Extend the dialog work's files with a stop block; reuse its actor, arm marker and decision line

The per-session file gains a `stop` object: `cause`, `first_seen`,
`passes_seen`, `reset_at`, `attempts` (a count per cause word),
`last_attempt`, `last_decision`, `last_reason`, `in_flight`, and
`last_live` (`class`, `since`, `seen`). `host.json` gains `boot_time`.
Wakes this feature delivers are appended to the same `wakes` list, and
acts it begins to the same `acts` list, so both limits count both features
without a second reader. The actor, its one-act-per-session rule, the arm
marker and the `decision` line kind are used unchanged.

Every write to a session's file runs under a per-session lock,
`unstick/<session>.lock` (an advisory `flock`), and every write to
`host.json` runs under `unstick/host.lock`. Both locks are taken by
callers in the CLI and the observer, never inside the retask core or
`resumeCore`: the due-question-wake work's `observerDueWake` already
holds the session lock around its core call, and a second `flock` on a
new descriptor inside the core would block on that hold. The holders
are:

- **The observer pass** takes each session's lock once per pass with a
  try-lock, and reuses that one hold for every write it makes to the
  session's state that pass (the drained outcome, the stop block,
  `startAct`'s `in_flight` write, the finished-marker drop), never a
  second descriptor or a lock per write. A session whose lock is held,
  by a hand-run command or by a due act's retask run, is skipped for the
  pass rather than waited on: the pass decides nothing for it, writes no
  stop line and no stop-block update, and puts a drained outcome back
  for the next pass, so its stop-block updates carry over to the first
  pass that holds the lock. The one line the skip writes, `leave` with
  `act-pending`, comes with the lock helper and is shared with the
  due-question-wake work, not a second stop line. `startAct` takes
  `host.lock` under the session's hold (session lock, then host lock,
  the one order everywhere) and releases both before it enqueues the
  act.
- **The actor's `BringBack`** (in `internal/cli`) takes the session lock
  with a try-lock before calling the retask core or `resumeCore`, and
  holds it for the whole call. A lock taken in between, by a hand-run
  command, ends the act with `leave` `act-pending`: nothing is woken and
  no attempt is counted.
- **A hand-run `niwa resume` or `niwa retask`** takes the session lock in
  its CLI command, blocking, and holds it for its whole run, so it waits
  out an observer act or a due act on the same session rather than
  interleaving with it.
- **Start-up recovery** takes each session's lock with the same try-lock
  and leaves a held session's `in_flight` entry for the first pass that
  holds the lock.

Every `host.json` write, `boot_time` included, re-reads the file and
writes it under `unstick/host.lock`, so the observer can't overwrite an
`acts` entry the scheduled due pass appended between its read and its
rename.

So a move never lands between a pass's read and its rename, two resumes
of one gone entry can't both start a session, and the observer never
stalls a pass waiting on another act.

This bring-back's own act in flight (`stop.in_flight`, set by
`startAct` and cleared by the drain or by start-up recovery) counts as
"another act in flight" for the due-question-wake work's `act-pending`
check; that needs nothing beyond keeping `in_flight` set for as long as
the act runs.

The lock helper lives in `internal/observe`, exported for the
`internal/cli` callers, and takes `unstick/<session>.lock` and
`unstick/host.lock`. Whichever of this build and niwa#822's lock issue
lands first adds it, with this path and these semantics (a try-lock for
the observer, one hold per session per pass), along with
`unstick/host.lock`, the observer's skip and its `act-pending` reason
row; the other uses what landed and adds no second copy.

#### Alternatives Considered

**A separate `resume/<session>.json`.** Two files would hold one counter,
and the pass would have to read both and keep them in step.

**A second arm marker.** The PRD requires one switch for both features.

### Decision 4: How start-at-login is installed

Resolved inline.

The PRD's setting is `[global] start_observer_at_login`, off by default.
Turning it on installs a per-user login item that starts the observer;
turning it off removes it.

Key assumptions:

- A user systemd instance starts at login on the Linux hosts in scope.
  Where none runs, the item does nothing and the next-command restart
  still applies.

#### Chosen: Write a systemd user unit or a LaunchAgent as files, from `niwa observe at-login on|off`

`niwa observe at-login on` sets the key to `true` and writes the item;
`off` sets it to `false` and removes the item; `niwa observe at-login`
prints the key, the item's path and whether the two agree. On Linux the
item is `~/.config/systemd/user/niwa-observer.service` plus its link in
`default.target.wants/`. On macOS it's
`~/Library/LaunchAgents/dev.tsuku.niwa.observer.plist` with `RunAtLoad`.
Each runs the absolute path of the niwa binary that wrote it, with
`observe run`. Writing the files needs no `systemctl` or `launchctl`
call, and both take effect at the next login. The files are written to
a temporary name and renamed into place, refusing a symlink at the
target, with the binary path quoted for the unit or escaped for the plist.
Every niwa command's restart check already reads the global config. It
compares the key with the item (one stat): with the key off it removes an
item niwa wrote; with the key on and the item missing, or naming a binary
that no longer exists, it prints one notice naming `niwa observe at-login
on`. Only that command writes the item, so running a development build
never repoints it.

#### Alternatives Considered

**An XDG autostart desktop file.** It runs for graphical logins only, so a
headless host gets nothing.

**A cron `@reboot` entry.** It runs before login, outside the user's
session environment, and needs a `crontab` exec to install.

**The key alone, with no command.** A hand edit would install nothing
until some command noticed it, and the person gets no result to read.

### Decision 5: What a recorded stop is

Resolved inline.

A usage limit, a failed request, a full context and a host restart can't be
produced on demand. The PRD asks for stops captured from a real host, with
ids replaced and message text removed, replayed through the same
classification and decision code a live stop takes, and never counted
toward a host's accuracy record.

Key assumptions:

- Every input that decides a class is a field of the session line's
  `Sources`. The existing `TestClassifyKeepsTheDecisiveSources` holds
  that.

#### Chosen: The observer's own record is the capture

The session line's `Sources` already holds every structured input the
classifier reads, as words with no free text. This design adds the new
readings to it (`error_kind`, `resets_at`, `queued`, `stop_by`) and adds
`boot_time` to the pass line. `niwa observe capture <session> [--from
<time>] [--to <time>]` writes a `niwa.observe.recorded-stop/v1` file from
the record: the session's lines' `Sources` and times, the pass lines'
boot times, and the store's `stop` block before the stop. The session and
instance ids are replaced with fixed stand-ins. The stopped branch of the
classifier is refactored to take the `Sources` it already builds, so a
replay test feeds each fixture's `Sources` and a list of clock times
through the same classifier and the same decision function and writes
to a test record, never to the host's.

#### Alternatives Considered

**Capture raw transcript tails and daemon log lines.** They carry message
text that must be scrubbed, and a scrubber is one more thing that can let
text through.

**Hand-written fixtures only.** Nothing would tie them to what a real
host wrote. Hand-written fixtures are still used for causes nobody has
captured yet, and are marked as such.

## Decision Outcome

The observer gains one more decision function beside the dialog work's.
On each pass, for each watched session classed as stopped (but not
finished or gone), it works out the cause from the class, the widened
`Sources` and its own store (Decision 1). It then runs the PRD's ordered
table over the cause and the session's facts, and writes a `decision`
line when the decision or reason changes. All of that happens on every
build and every host, and acts on nothing.

On a host the shared marker arms, in a build where `Config.BringBack` is
set, an `act` decision goes to the dialog work's actor. The actor calls
`BringBack`, which wakes the session in place through retask's core or,
when its entry is gone, relaunches it through the extracted resume core,
with the same options either way (Decision 2). The per-session and host
files the dialog work keeps hold this feature's state too, so the daily
and host limits count both features (Decision 3).

Two smaller pieces sit beside the decision. Start-at-login is a pair of
files written by one command and kept in line with its key by the restart
check every command already runs (Decision 4). Recorded stops come from
the observer's own record and replay through the production classifier
and decision function (Decision 5).

The pieces fit because each reads only structured words: the cause comes
from `Sources` words and store fields, the decision from cause and facts,
the record line from the decision, and the replay from recorded
`Sources`. Nothing in the chain reads text.

## Solution Architecture

### Overview

The work sits in three places. `internal/observe` gets the cause, the
decision for stopped sessions, the store fields and the replay.
`internal/observe/sources` gets the widened readers. `internal/cli` gets
`BringBack`, the resume core, the marker move, `niwa stop`'s note field,
`niwa observe capture` and `niwa observe at-login`. No package gains an
import it is forbidden today.

### The cause table

The cause is decided in this order, first match wins. `last_live` is the
stored last live class with two times: `since`, the first pass that saw
the session in that class, and `seen`, the last pass that saw it live at
all, updated on every live pass. A session that kept running across a
reboot has a `seen` after the boot time, so it never reads as stopped by
it. `boot` is the host's boot time. The `Reading` the table takes is the
classifier's existing per-session result: class, reason and `Sources`.

| Check | Cause | Brought back | When |
|-------|-------|--------------|------|
| stop note unreadable | `cause-unknown` | no (`cant-tell`) | |
| a stop note `by: stop` written at or after `last_live.since`, whatever the class | `stopped-on-purpose` | no | |
| boot readable, `last_live` readable, `last_live.seen` < `boot` < this stop's `first_seen`, and the class is process died, retired or can't tell | from `last_live.class`: working gives `host-restarted`; a dialog class gives `waiting-on-person`; a turn-ended class gives `idle-retired` (brought back only once `queued` > 0, as below) | `host-restarted` yes | first pass that sees it |
| class usage limit, `resets_at` readable, after first seen, no later than 8 days after it | `usage-limit` | yes | `resets_at` + 2 minutes (`before-reset` until then) |
| class usage limit, otherwise | `reset-unknown` | no (`cant-tell`) | |
| class failed request, `error_kind` `server_error` | `request-failed` | yes | first seen + 5, 15 or 45 minutes by attempt count (`backing-off`) |
| class failed request, `error_kind` `authentication_failed`, `invalid_request` or `other` | `needs-person` | no | |
| class failed request, `error_kind` unreadable | `cause-unknown` | no (`cant-tell`) | |
| class process died | `process-died` | yes | `passes_seen` 2 (`too-soon` on the first) |
| class retired, `last_live.class` a dialog class | `waiting-on-person` | no | |
| class retired, otherwise | `idle-retired` | when `queued` > 0 (`no-work`; `queue-unreadable` when unreadable) | |
| class stopped on purpose, handover fact true | `handover` | no | |
| class stopped on purpose, otherwise | `cause-unknown` | no (`cant-tell`) | |
| class can't tell | `cause-unknown` | no (`cant-tell`) | |

A full-context row is added only when a captured sample names a structured
field for it (PRD R11). Until then such a stop takes the row its class
gives.

### Components

- **`internal/observe/sources/transcript.go`.** `TurnEnd` keeps its
  values. A new `ErrorReading{Kind string; ResetsAt int64; ResetOK bool}`
  comes back beside it from the same 64 KiB tail read, decoding only
  `error`, `apiError` and the two numeric `resetsAt` paths.
- **`internal/observe/sources/jobstate.go`.** The job record reader returns
  `Queued Fact[int]` from `inFlight.queued`, for stopped rows as well as
  live ones.
- **`internal/observe/sources/boot.go`.** `BootTime() (time.Time, bool)`,
  build-tagged per OS. Read once per pass.
- **`internal/observe/classify.go`.** `Sources` gains `ErrorKind`,
  `ResetsAt`, `Queued` and `StopBy`. The stopped branch becomes a function
  of `Sources` alone, which the live path builds and the replay loads.
- **`internal/observe/cause.go`.** `Cause(reading Reading, st StopState,
  boot Fact[time.Time], now time.Time) CauseResult`, the table above, with
  the cause word, whether it's ever brought back, the wait word, and the
  time the wait ends.
- **`internal/observe/decide_stop.go`.** The PRD's ordered table as a pure
  function over the cause result, `SessionFacts`, `StopState`, the shared
  wake and act lists, `now` and `canAct`. Its constants (3 attempts, 6
  wakes, 12 acts, 30 minutes, the backoffs, 2 minutes, 8 days) are held
  against the guide by a test.
- **`internal/observe/unstick_store.go`** (the dialog work's). Gains the
  `stop` block and `boot_time`, the per-session and host locks (the
  lock helper, unless niwa#822 has already added it), and
  `MoveSession(old, new)`, which refuses a new id that doesn't match the
  session-id grammar the marker store already checks.
- **`internal/observe/recover.go`.** At observer start, before the first
  pass decides anything, reads every `stop.in_flight` left by an act whose
  outcome was never drained and settles it as the data flow's step 0 says.
- **`internal/observe/marker.go`.** Gains `MoveMarker(home, old, new)`.
- **`internal/observe/replay.go`.** Loads a `niwa.observe.recorded-stop/v1`
  file and runs it through the stopped classifier and `decide_stop` at
  each listed clock time, into a record directory the caller names. It
  refuses a directory under the host's `~/.niwa/observer/`.
- **`internal/cli/observe_bringback.go`.** `BringBack`: retask's core with
  the `observe` caller, falling back to `resumeCore` on `job-entry-gone`
  or `instance-gone`. It takes the session lock with a try-lock before the
  core call and holds it for the whole call; neither core takes an
  `unstick/` lock.
- **`internal/cli/resume.go`.** `runResume` splits into argument handling
  and `resumeCore(ctx, rec, resumeCaller)`. The hand-run caller keeps
  today's behavior; the `observe` caller refuses `policy-tightened` and
  `held-for-person` and writes ledger kind `observe`. The re-key step calls
  `observe.MoveMarker` and the store move. A hand-run `niwa resume` takes
  the session lock, blocking, in `runResume`, not in `resumeCore`.
- **`internal/cli/stop.go` and `retask.go`.** Write the stop note's `by`.
  A hand-run `niwa retask` takes the session lock, blocking, in its
  command, never inside the retask core.
- **`internal/cli/observe_capture.go`.** `niwa observe capture`. It
  copies fields by an allowlist of the recorded-stop schema, never by
  copying a decoded object whole.
- **`internal/cli/observe_login.go`.** `niwa observe at-login [on|off]`
  and the restart check's reconcile step, with the two item writers
  build-tagged per OS.
- **`docs/guides/ephemeral-session-instances.md`.** Its list of places to
  deny an agent writes to gains `~/.config/systemd/user/` and
  `~/Library/LaunchAgents/`.

### Key Interfaces

```go
// Facts the stop decision reads beyond the dialog work's SessionFacts.
type StopFacts struct {
    Over     Fact[bool]      // unit marked over; OK=false until the unit-lifecycle interface exists
    Handover Fact[bool]      // a handoff record names this stop; absent reads Value=false, OK=true
    StopNote Fact[StopNote]  // the newest niwa stop note for the session
}

type StopNote struct {
    By        string    // "stop" or "retask"
    WrittenAt time.Time
}

type BringBackRequest struct {
    Cause     string    // cause word, also used in the fixed message
    FirstSeen time.Time
}

type BringBackResult struct {
    State        string // "delivered" or retask's/resume's state word
    Path         string // "retask" or "resume"
    NewSessionID string // set when resume moved the session
}

// observe.Config additions
StopFacts func(Marker) StopFacts
BootTime  func() (time.Time, bool)
BringBack func(ctx context.Context, m Marker, r BringBackRequest) BringBackResult // nil: record-only
```

The fixed message is a constant in `internal/cli`, checked by the same
prompt check retask applies to any task.

### Data Flow

0. At observer start, for each session with a `stop.in_flight` entry:
   a session still stopped has the entry cleared and is decided again on
   the first pass with no attempt counted; a running one (under its old
   id, or the new id its launch record names after a resume) is recorded
   as `cant-tell` with `outcome-lost`, counting no attempt. Either way the
   act stays in `acts`, so the host limit still counts it. Recovery takes
   each session's lock with a try-lock and leaves a held session's entry
   for the first pass that holds the lock.
1. The pass classifies each session as today and builds its `Sources`,
   now with the error kind, reset time and queued count where they apply.
   It writes `boot_time` to `host.json` by re-reading the file under
   `unstick/host.lock`. Before deciding, it takes each session's lock once
   with a try-lock and keeps the hold for every write below; a session
   whose lock is held is skipped for the pass (`leave` `act-pending`), its
   drained outcome put back and its stop block left for the next pass.
2. For a live class, it sets `stop.last_live.seen` to this pass, sets
   `class` and `since` when the class changed, and resets attempt counts
   on a turn-ended class.
3. For a stopped class (not finished or gone), it loads `StopState`,
   reads `StopFacts` and the dialog work's `SessionFacts`, works out the
   cause, and runs `decide_stop`. A decision or reason that differs from
   `stop.last_decision`/`last_reason` writes a `decision` line and updates
   the store.
4. An `act` decision on an armed host has `startAct` write
   `stop.in_flight` under the pass's hold and append to `acts` under
   `unstick/host.lock`, releasing both before it enqueues; it then goes
   to the shared actor, which reads every fact again, runs the table again, and calls `BringBack`
   only if it still gives `act`.
5. The next pass drains the outcome under its hold of the session's lock:
   `delivered` writes an `act` line, counts an attempt, appends to
   `wakes` (the act entered `acts` when it began), and, when resume moved
   the session, finds the marker and store already moved. Any other state
   writes a `cant-tell` line with that state word.

## Implementation Approach

The build lands in one pull request after the dialog-unstick work, in six
steps. Steps 1 to 4 leave a build that records and can't bring anything
back.

### Phase 1: Cause readings

Widen the transcript and job-record readers, add the boot time reader,
add the stop note's `by`, and carry the new values in `Sources` and the
pass line. Nothing decides yet. The session-watcher guide lists the new
`Sources` fields.

### Phase 2: Decide and record for stopped sessions

Add `cause.go`, `decide_stop.go`, the `stop` block and `boot_time` in the
store, and the decision lines, with `canAct` false. The guide lists every
cause, decision and reason word, held by a test. `niwa observe summary`
counts stay the same.

### Phase 3: Recorded stops

Refactor the stopped classifier onto `Sources`, add `replay.go`, `niwa
observe capture`, and the replay test over hand-written fixtures for each
cause until real captures replace them.

### Phase 4: Resume core and marker move

Extract `resumeCore`, add the `observe` resume caller, move the marker and
store on re-key for every resume, and add `BringBack` without wiring it
into the observer.

### Phase 5: Acting

Set `Config.BringBack` in the CLI's observer config, so an armed host
brings sessions back. The functional tests' fake runner logs wakes and
resumes; the import guard proves `BringBack` is the only route from the
observer to retask or resume.

### Phase 6: Start at login

Add `niwa observe at-login`, the two item writers and the restart check's
reconcile step, with per-OS tests of the files written and removed.

## Security Considerations

**Files other programs write.** The observer reads transcript error lines,
the runner's job record, the daemon log, `/proc/stat`, and niwa's own stop
notes. A value in any of them could steer a decision, such as a crafted
reset time or a queued count. Anything that can write those files already
runs as the user, so the risk is low. The readers decode only named
numeric fields and closed words. Any other shape is unreadable, and an
unreadable value never leads to an act. A reset time more than 8 days out
is ignored, and no free text is decoded. `niwa observe capture` writes
recorded-stop files and the replay tests read them; the live pass never
reads one, and replay refuses to write under the host's observer
directory. A boot time misread near a stop (a clock step, or `btime`
moving by a second) can only turn a crash into a restart, both of which
come back; it can't turn a deliberate stop into either, because the stop
note is checked first.

**Putting a turn into an unwatched session.** Acting wakes or relaunches a
session that may run with `bypassPermissions`, and gives it a turn nobody
watches. Nothing acts on an unarmed host, in a record-only build, or for a
session that is interactive, held, or in a unit marked over. A `niwa stop`
note newer than the session's last live class is checked before every
cause, so a session a person stopped never comes back whatever its stop
looks like afterwards, and a note that can't be read stops every act for
that session. A session never comes back with
options that differ from its launch record: where a hand-run resume would
downgrade to a stricter permission mode, the observer refuses instead.
The wake message approves and answers nothing, and the 3-attempt,
6-wakes-a-day and 12-acts-an-hour limits bound a loop. Attempt counts
reset when a session ends a turn, so a wake-then-crash loop that gets one
turn done each time is bounded by the daily and hourly limits alone.
After a reboot every working session reads `host-restarted` on the same
pass; the 12-acts-an-hour limit spreads those wakes, and the rest are
recorded as `host-limit` and taken in later hours. The per-session lock
held by the actor and by hand-run `niwa resume` and `niwa retask` (each
taking it in its CLI command) means
two resumes of one gone entry can't both start a session, and a new
session id is checked against the session-id grammar before it names a
marker or store file. The remaining risk
is a wrong cause. A session a person stopped with the runner's own stop
command, rather than with `niwa stop`, is `cause-unknown` and left alone,
so a wrong cause can bring back only a stop the observer read as a limit,
a failed request, a crash or a restart.

**The login item.** Start-at-login writes a user service file on Linux or
a launch agent on macOS. It needs no root and no `systemctl` or
`launchctl` call. The item runs the absolute niwa path recorded when it
was written. Only `niwa observe at-login on` writes it, atomically,
refusing a symlink at the target, with the path quoted or escaped; the
restart check only removes it or prints a notice, so a development build
never repoints it. `niwa observe at-login off` removes it. A dispatched
agent that could write the systemd user or LaunchAgents directory would
get a command run at the next login, so both join the guide's list of
places to deny an agent writes to. The remaining risk is that a different
binary placed at the recorded path runs at login, the same exposure as a
command in a shell profile. The setting is off by default.

**Data in the record.** Decision lines and recorded stops hold only closed
words, numbers and times. `niwa observe capture` copies fields by an
allowlist of its schema, since captured stops are committed to a public
repo as fixtures, and replaces session and instance ids with stand-ins. A test puts a marker string in every text
field of a recorded stop and checks that no line written for it contains
the marker. The login item holds no secret and no environment beyond the
binary path.

**Dependencies.** None are added: `golang.org/x/sys` is already a
dependency, and nothing is downloaded or run beyond the runner commands
niwa already runs.

## Consequences

### Positive

- Sessions stopped by a limit, a dropped request, a crash or a restart
  come back without a person, through the paths a person would use, with
  the same options.
- The record names a cause for every stop, including the ones left alone,
  so a person reads one line instead of a transcript.
- A hand-run `niwa resume` stops leaving the observer watching a dead id.
- Recorded stops give every cause a regression test, including causes
  that can't be produced on demand.

### Negative

- The feature can't act on any host until the unit-lifecycle over mark
  exists, because an unreadable over mark blocks every act.
- It depends on the dialog work's store, actor, gate and retask caller,
  so it can't land first.
- An idle-retired session comes back only if the runner's queued count
  moves, which nobody has seen happen.
- Start-at-login installs files that run at login, which niwa has avoided
  until now.

### Mitigations

- Steps 1 to 4 are useful before acting is possible: the record gains
  causes and would-act lines, and hosts can collect evidence for the
  accuracy check in the meantime.
- The design names the minimum it needs from the dialog work (store
  fields, actor, arm marker, `observe` retask caller) so a change there
  shows up as a compile error here.
- `niwa retask` still wakes an idle-retired session when a person or
  coordinator hands it work.
- Start-at-login is off by default, written by one command, removed by
  the same command, and kept in line with its key by every niwa command.
