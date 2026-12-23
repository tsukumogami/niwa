---
schema: design/v1
status: Planned
problem: |
  The observer classes a stopped dispatched session and records whether
  acting work would bring it back, and nothing acts on that. The pieces a
  bring-back needs have since landed beside it: an act path that clears
  dialogs through retask's core, a per-host arm marker, a stop note that
  names who stopped a session, an over mark, an instance lock that
  serialises resume, retask and the wake pass, a wake pass with a count of
  its own, and a resume that follows a session whose id or transcript
  folder changed. What's missing is the cause of each stop and stall read
  from structured fields, a decision per session, a second act that goes
  through those same paths, and a way to start the observer at login.
decision: |
  Take each session's class from the observer's record, including the
  stall classes and the restart-death class separate work adds, and add
  three small structured readings: the usage-limit line's reset time and
  limit type, the failed request's error kind, and the job record's queued
  count. A pure cause function turns the class, those readings, the stop
  note as main writes it and the over mark as the wake pass reads it into
  one cause word, and a pure decision function runs the ordered table on
  every host. On a host whose arm marker covers bring-backs, the pass
  calls `Config.BringBack`, which goes through retask's core with the
  `observe` caller, or through a resume core extracted from `niwa resume`
  when the job entry is gone. Acts serialise on the instance lock, count
  on the observer's own counters, and yield to the wake pass. A holder
  read supplied by a separate design gates every act, and start-at-login
  is a second job kind in `internal/watch/scheduler`.
rationale: |
  Everything a bring-back touches already has one owner on main, so the
  design adds readers and callers and no second copy of anything: no new
  lock, no new counter store, no second installer, no second launcher.
  Reading the stop note and the over mark with the functions the wake
  pass uses means the two programs can't disagree about one session.
  Keeping cause and decision pure lets recorded stops replay through
  production code, which is the only way to test a usage limit. The cost
  is three outside dependencies before any host brings a session back:
  the stall classes, the holder read, and a person arming again.
upstream: docs/prds/PRD-session-resume-stopped.md
decision_provenance: inline-resolved
---

# DESIGN: session-resume-stopped

## Status

Planned

## Context and Problem Statement

The observer (`niwa observe run`, `internal/observe`) makes a pass every
120 seconds over the dispatched sessions it holds markers for. It classes
each one, writes a session line when the class changes, and for three
stopped classes records `would: bring-back`. The PRD asks for the next
step: decide per session, by cause, whether and when to bring it back,
and on an armed host do it.

Since this design was first written, most of what it planned to build or
wait for has landed on main in another shape. The design is therefore
written against these, and repeats none of them:

- **The act path.** The dialog work is on main. The pass calls
  `Config.Unstick`, which the CLI wires to retask's core with the caller
  kind `observe`. Its per-session state is `UnstickState` in
  `~/.niwa/observer/unstick/<session>.json`, its host counts are in
  `unstick/host.json`, both written by atomic rename, and the pass is
  their only writer under the observer's lifetime lock. Its limits are 3
  attempts, 6 wakes a session in 24 hours, 12 acts a host in an hour, and
  a 30-minute person window.
- **The arm marker.** `niwa observe arm` writes `~/.niwa/observer/armed`
  after the accuracy check passes; the daily re-check removes it.
- **The stop note.** `niwa.stop-note/v1` under the instance root's
  `.niwa-launch/stop-notes/`. Its `by` is `niwa stop` or the retask
  caller kind (`cli`, `watch`, `observe`, `authority-change`, `wake`,
  `review-followup`). `StoppedOnPurpose()` is true only for `niwa stop`.
  A note with no `by`, from an older niwa, is not a person's stop. The
  wake pass also requires the note to be newer than the transcript's last
  turn. A delivered retask removes the note. The observer doesn't read
  the note today.
- **The over mark.** `<instance>/.niwa/retired.json`, written by
  removal's over seam when the workspace's `[session.over]` command says
  the unit is over, or by `niwa retire`. `removal.ReadMark` returns none,
  valid or voided, and counts a mark only when niwa's ledger vouches for
  it. The wake pass's `unit-over` hold is that read.
- **The instance lock.** `~/.niwa/locks/i-<hash>.lock`, taken with one
  non-blocking try by `niwa resume`, retask's core for every caller kind,
  `niwa stop`, `niwa retire`, reap and the wake pass's settles. A held
  lock gives the `concurrency` refusal.
- **The wake pass.** `niwa wake run` wakes a session whose koto wait has
  a met item. It has its own switch, its own record under
  `~/.niwa/wake/sessions/`, and its own limit of 10 wakes, reset only by
  a person's turn. It shares no counter with the observer.
- **Resume and retask.** A session can run under an id other than the
  one niwa recorded (`resumedRunningID` reads the runner's job record),
  and its transcript's folder can move (`sessiontranscript.Find`).
  Refusals now include `transcript-dir-gone`, `hooks-missing` and
  `dir-not-trusted`. `niwa resume` is still one cobra function with no
  core a second caller could use, and when policy forces a stricter
  permission mode it downgrades and rewrites the launch record.
- **The scheduler.** `internal/watch/scheduler` installs, inspects and
  removes an OS timer (a systemd user service and timer, a launch agent,
  or a marked crontab block) for `niwa watch --once --scheduled`. Its
  `Spec` has no field for another command.
- **The restart check.** Every niwa command starts a missing observer
  (`restartWatcher`, `ensureWatcher`). Nothing runs at login.

Three things are not on main and are not this design's to build. Each is
a named dependency:

- **The stall classes and the restart-death class.** A session whose
  process is alive and idle after a usage-limit error or a failed request
  is recorded today as a turn that ended normally, because the pass reads
  how the last turn ended only for a session with no live process.
  Separate work changes the classing, recording only. This design needs
  from it two classes for a live idle session, one for a last turn that is
  the runner's usage-limit error and one for a last turn that is a failed
  request, each counted as a stop by `niwa observe summary`, and a class
  for a session that died at a host restart. It reads them by the names
  that work gives them.
- **The handoff record.** Nothing in niwa writes a record that a stop was
  a handover to a successor.
- **The holder read.** niwa has no general way to tell that another
  program holds a session. The wake pass checks for an attached terminal,
  and the observer checks who owns a permission prompt; neither answers
  the question for an app or another viewer.

What stays to be designed here: where each cause's evidence comes from;
how a bring-back is delivered and with which options; what serialises it
against the commands a person runs; which counters it uses and who owns a
session the wake pass could also wake; what arming covers; how the
observer keeps watching a session whose id changed; how start-at-login is
installed; and what a recorded stop is.

One case is deliberately not designed. A session left idle because
`niwa dispatch` refused it a worker under the free-disk launch floor
(niwa#963) is out: the refused dispatch created no session, and the one
sitting idle is the caller, whose turn ended normally. Admission gates
new launches only, and a bring-back isn't one.

## Decision Drivers

- **One owner for each thing.** Retask's core owns waking a listed
  session, resume owns relaunching one, the instance lock owns
  serialising, the scheduler owns OS timers, the classing owns classes.
  A second copy of any of these drifts.
- **Structured fields only.** No message text, error text or model text
  is read or recorded. An unreadable value leaves the session alone.
- **Agreement with the wake pass.** Two programs that can both wake a
  session must read the stop note and the over mark the same way and
  never both act.
- **Record-only is the default.** A host that isn't armed for
  bring-backs, and a build with no act path wired, must still record
  every decision, since that record is what a person reviews before
  arming.
- **Testable without the cause.** A usage limit can't be produced on
  demand, so cause and decision must run on captured inputs through the
  production code.
- **A failure leaves the session no worse.** No copy, no changed
  options, no approved call.
- **Public repository.** Nothing host-specific is written here.

## Considered Options

### Decision 1: Where each cause's evidence comes from

Resolved inline. The cause of a stop or stall has to come from somewhere the observer can
read without parsing text. The question is how much of that this design
builds and how much it takes from the record.

**Chosen: classes from the record, plus three structured readings.** The
class is the observer's, including the stall and restart-death classes
from the separate classing work. On top of it the pass reads:

- From the transcript's last main-chain line, when the class is a
  usage-limit class: `apiErrorParams.rate_limit_info.resetsAt` and
  `quotaLimits.resetsAt`, both whole numbers of seconds since the epoch,
  the line's `timestamp`, and `rateLimitType`. The transcript reader
  (`internal/observe/sources/transcript.go`) already decodes the last 64
  KiB into a struct with `error` and `message.stop_reason`; it gains
  these four fields. The reset time is the later of the two when both are
  present, either one alone otherwise. It is readable only when it is
  later than the line's `timestamp` and no more than 8 days after it.
  `rateLimitType` changes nothing about whether or when the session comes
  back. It is mapped to a closed word (`five_hour`, `seven_day`, `other`)
  and carried on the decision line. A missing or unknown value maps to
  `other` and doesn't affect the reset time.
- From the same line, when the class is a failed-request class: the
  `error` kind. `server_error` and `connection_failed` are retryable.
  `authentication_failed`, `invalid_request`, `unknown`, any other value,
  and a line whose `message.stop_reason` is `refusal` need a person. A
  line whose kind can't be decoded gives `cause-unknown`.
- From the runner's job record for the session: the queued count, for
  the idle-retired cause.

Three more facts come from readers main already has, called from the CLI
layer and handed to the pass as plain values: the stop note
(`workspace`'s reader and `StoppedOnPurpose()`), the over mark
(`removal.ReadMark`), and the wake pass's record for the session
(`internal/wake`).

A host restart is taken from the restart-death class. On a niwa where
the classing work hasn't landed, the pass has no such class and the stop
takes the cause its class gives. The PRD's boot-time rule is that work's
to implement; this design doesn't add a second boot-time reader beside
it.

*Alternative: build the stall classing here.* Rejected: it is being
changed in its own pull request, recording only, and two changes to
`classify.go`'s idle branch would conflict. This design names the classes
it needs.

*Alternative: read the reset time from first seen plus a fixed wait.*
Rejected: the five-hour and seven-day limits differ by a factor of 30,
and the line already states the time.

*Alternative: read one reset field.* Rejected: some lines carry only the
one under the quota limits.

### Decision 2: How a bring-back is delivered

Resolved inline. **Chosen: `Config.BringBack` beside `Config.Unstick`, through retask's
core and an extracted resume core.** The pass calls one function with the
session and its cause. The CLI wires it to:

- retask's core with the caller kind `observe`, for a session whose job
  entry the runner still lists. For a stalled session (retask's live idle
  worker) the core stops it, lets it settle and wakes it. For a stopped
  one it wakes it as it is. The core already refuses on drifted options,
  a tightened policy, a moved or missing transcript folder and a held
  lock, already removes a copy, and already writes its stop note with
  `by: observe`.
- a resume core, extracted from `runResume`, for a session whose job
  entry is gone and whose instance is still there. The extraction is a
  refactor with no change to what `niwa resume` does. The core takes two
  options the observer sets and the command doesn't: never restore a
  removed instance (refuse with `instance-gone`), and refuse with
  `policy-tightened` where the command would downgrade the permission
  mode and rewrite the launch record. It takes the instance lock as the
  command does and enters the turn in the ledger as niwa's.

When does each happen? A stalled session is woken at the time its cause
gives, the same as a stopped one: a usage limit at the reset time plus 2
minutes, a retryable failed request at 5, 15 and 45 minutes. It is
stopped only at that moment, as part of the wake, and never earlier.

The message is fixed text with the cause word filled in. Neither path
calls admission, as the hand-run commands don't.

*Alternative: run `niwa retask` and `niwa resume` as child processes.*
Rejected: the dialog work already calls the core in process, and a child
process loses the typed outcome.

*Alternative: let the observer's resume restore a removed instance.*
Rejected: the PRD keeps removal's verdict; a removed instance reads as
gone.

*Alternative: always stop and relaunch.* Rejected: a wake in place keeps
the job entry and is the path a person would use.

### Decision 3: What serialises an act, and where state lives

Resolved inline. The earlier version of this design added a lock file per session and one
for the host file, on the expectation that a second program would write
the observer's store. That expectation rested on a change that isn't on
main. The decision is made again against what main has.

**Chosen: the instance lock and nothing new; the pass stays the store's
only writer.** Both delivery paths take the instance lock with one
non-blocking try. That is the same lock `niwa resume`, `niwa retask`,
`niwa stop`, `niwa retire`, reap and the wake pass take, so an observer
act and any of those on one instance can't overlap. A held lock gives
`concurrency`: nothing was stopped or woken, no attempt is counted, the
30-minute wait doesn't start, and the next pass decides again. A person's
command that meets the observer's act is refused the same way and can be
run again.

Bring-back state goes in the store the dialog work has:
`UnstickState` gains the cause, the per-cause attempt counts, the times of
undelivered tries, the reset time read, and the last decision and reason.
`Wakes` and `InFlight` are used as they are, which is what makes the
daily limit and the one-act-per-session rule shared with the dialog work.
`host.json` is used as it is. Acts run off the pass loop as the dialog
work's do; the act reports its outcome to the pass, and the pass writes
it. `InFlight` is written before the act starts, so a restart mid-act is
found at the next start and recorded as `outcome-lost` or decided again.

*Alternative: per-session lock files and a host-file lock.* Rejected:
there is no second writer on main to guard against. If one is added, that
change brings the lock it needs.

*Alternative: a separate store for bring-backs.* Rejected: the wake
window and the in-flight mark are shared limits, and two files for one
count can disagree.

*Alternative: wait for the instance lock.* Rejected: every other taker
uses one try, and a pass that waits stops recording.

### Decision 4: Which counter a bring-back uses, and who owns a shared session

Resolved inline. **Chosen: the observer's counters only; the wake pass owns a session it
has a wake waiting for.** A bring-back counts toward the observer's 3
attempts for the cause, its 6 wakes a session in 24 hours and its 12 acts
a host in an hour. The wake pass's own wakes are counted in the wake
pass's record against its limit of 10. They do not count against the
observer's limits, and a bring-back doesn't count against the wake
pass's.

For ownership, the pass reads the wake pass's record for the session. An
unsettled wake there (held, claimed, or sent and unconfirmed) means the
wake pass owns the session: the decision is `leave` `wake-owned`, with
the wake pass's switch on or off. A record that fails its read counts as
unsettled. The observer never writes that record. Both programs take the
instance lock, so even a race between the read and an act can't put two
wakes into one session at once, and the retask core's own checks refuse
the second.

In practice the two rarely meet. The wake pass wakes sessions that ended
a turn to wait for something; the observer brings back sessions whose
turn was cut off. The overlap is an idle-retired session with a wait, and
that is the wake pass's.

*Alternative: one shared count.* Rejected: the reasons differ, and a
session that waits often would use up the budget meant for crashes. It
would also make the observer a writer of the wake pass's record or the
reverse.

*Alternative: the observer owns anything stopped.* Rejected: the wake
pass's wake carries what the session was waiting for; the observer's
message doesn't.

### Decision 5: What arming covers

Resolved inline. **Chosen: one marker that records what it arms.** `Armed` gains a list
of the acts the person armed, written by `niwa observe arm` as dialogs
and bring-backs on a niwa that has the bring-back path. A marker with no
such list, from an earlier niwa, arms dialogs only. `niwa observe arm`
prints both things it arms. The daily re-check and `niwa observe disarm`
are unchanged and remove the one marker. The pass asks the marker whether
it covers bring-backs at decision time and again in `BringBack`'s
pre-act check.

*Alternative: let an existing marker cover bring-backs.* Rejected: the
person agreed to dialogs being cleared, not to sessions being restarted.

*Alternative: a second marker file.* Rejected: two markers can disagree,
and the re-check would have to remove both.

### Decision 6: Sessions another program holds

Resolved inline. The rule is the PRD's: nothing niwa does on its own starts or stops a
session another program holds.

**Chosen: a `Config.Holder` function the pass calls last, which a
separate design supplies.** It returns one of three answers for a
session: not held, held, or unreadable. With no function wired, the
answer is unreadable. The decision function checks it after every other
row, so the record shows the cause and the wait for every session, and
shows `holder-unreadable` only where the holder read is all that stands
in the way. `BringBack` asks again before its first change to the
session, and for a stalled session again between its stop and its wake.

How the answer is produced is not designed here. It is a dependency, and
until it lands no host brings a session back.

*Alternative: use the wake pass's attached-terminal check meanwhile.*
Rejected: it answers for a terminal only, and treats "can't tell" in a
way fitted to the wake pass.

### Decision 7: Watching a session whose id changed

Resolved inline. Markers are keyed by the id at dispatch. After a resume niwa can re-key
its records to a new id, and the runner can continue a session under a
new id while niwa's records keep the first. The acting path already
follows both. The watching path doesn't.

**Chosen: a `Config.CurrentID` function the pass calls for each marker.**
The CLI wires it to the launch record for the marker's dispatch id (which
names the id niwa's records moved to) and to `resumedRunningID` (which
names the id the runner continued under). When the answer differs from
the marker's session id, the pass rewrites the marker with the new id,
keeping its dispatch id and dispatch time, renames the store entry, and
writes the next line under the new id with the old one in a
`previous_session` field. A lookup that fails leaves the marker as it is.

*Alternative: key everything by dispatch id.* Rejected: every existing
line, alert and store entry is keyed by session id.

### Decision 8: How start-at-login is installed

Resolved inline. **Chosen: a second job kind in `internal/watch/scheduler`.** `Spec`
gains a job field with two values. The watch job is what exists. The
observer job is a oneshot with no interval: a systemd user service
enabled for the default target, a launch agent with `RunAtLoad`, or an
`@reboot` line in the scheduler's marked crontab block. Its command is
`niwa observe ensure`, a new subcommand that runs the restart check every
niwa command already runs and exits. The observer job is keyed by host,
with no workspace key, and its install record is
`~/.niwa/observer/at-login.json`. The scheduler's drivers, its unit
naming, its proof step and its removal are reused; `niwa watch schedule
status` lists watch jobs only.

The CLI is `niwa observe at-login on|off|status`. `on` installs through
the scheduler and writes the record; `off` removes both; a host that
never ran `on` has neither. macOS is refused for the observer job for as
long as the scheduler refuses it for the watch job, with the same
message.

A host with a watch schedule installed already gets the observer back
after a restart, at its first scheduled pass, because that pass is a niwa
command. The guide says so.

*Alternative: a separate installer that writes unit files.* Rejected:
it would be a second copy of driver selection, unit naming and removal.

*Alternative: run the long-lived observer as the unit.* Rejected: the
observer exits when it has no markers left and is restarted by the check;
a oneshot that runs that check keeps one way of starting it.

### Decision 9: What a recorded stop is

Resolved inline. **Chosen: unchanged from the earlier version.** `niwa observe capture
<session>` writes the structured inputs the pass read for a session (the
listing row, the job state fields, the transcript's decoded error fields,
daemon log events, the clock) with ids replaced and no text fields, as a
fixture. A replay test feeds fixtures through the production cause and
decision functions at named clock times. Replayed stops never enter a
host's record. The fixture gains the four new transcript fields and the
queued count.

*Alternative: hand-written fixtures.* Rejected: the point is the
runner's real field shapes.

## Decision Outcome

The observer's pass gains one step after classing. For each session whose
class is a stopped or stalled one, it gathers the facts, computes a
cause, runs the decision table, and writes a decision line when the
decision or reason changed. Where the table gives `act` and the marker
covers bring-backs, it starts `BringBack` off the loop and writes the
outcome when it returns. Everything that changes a session goes through
retask's core or the resume core, under the instance lock. The readings
are structured, the functions are pure, and the three things this design
doesn't own arrive through three seams: classes by name, the holder
through `Config.Holder`, the handoff record through a fact that is absent
until something writes it.

## Solution Architecture

### Overview

```
pass
 ├─ classify (existing; stall and restart classes from separate work)
 ├─ CurrentID ── move marker and store entry when the id changed
 ├─ gather facts ── transcript fields, queued count, stop note,
 │                  over mark, wake record, SessionFacts, store, Holder
 ├─ cause(class, facts)           pure
 ├─ decide(cause, facts, now)     pure, the ordered table
 ├─ write decision line on change
 └─ act ── BringBack (off the loop) ── retask core | resume core
                                        └─ instance lock, one try
```

### The cause table

Checked in this order; the first that applies is the cause.

| Evidence | Cause | Brought back |
|----------|-------|--------------|
| Stop note with `StoppedOnPurpose()` true, written after the last turn | `stopped-on-purpose` | never |
| Stop note naming a retask caller, written after the last turn, and not the observer's own for an act in its store | `retask-stopped` | never |
| Stop note present and unreadable | `cause-unknown` | never (`cant-tell`) |
| Usage-limit class, stopped or stalled, reset time readable | `usage-limit` | at reset time plus 2 minutes |
| Usage-limit class, reset time not readable | `reset-unknown` | never (`cant-tell`) |
| Failed-request class, stopped or stalled, kind `server_error` or `connection_failed` | `request-failed` | 5, 15, then 45 minutes after first seen |
| Failed-request class, any other kind | `needs-person` | never |
| Failed-request class, kind unreadable | `cause-unknown` | never (`cant-tell`) |
| Restart-death class, last seen working | `host-restarted` | at the first pass |
| Restart-death class, last seen with its turn ended; or retired by the runner while idle | `idle-retired` | when the queued count is above 0 |
| Restart-death or retired class, last seen on a dialog | `waiting-on-person` | never |
| Process-died class | `process-died` | at the second pass that sees it |
| Full-context field present (detector not yet named) | `context-full` | never |
| Stopped-on-purpose class with a handoff record naming the session | `handover` | never |
| Stopped-on-purpose class otherwise; can't-tell class | `cause-unknown` | never (`cant-tell`) |

A stop note with no `by`, and one older than the last turn, match none of
the first three rows and fall through to the class.

### Components

- **`internal/observe/sources/transcript.go`.** The turn-end struct
  gains the two reset fields, the limit type and the timestamp. No new
  file read.
- **`internal/observe/cause.go` (new).** `StopFacts`, `Cause`, and
  `causeOf(class, facts) Cause`. Pure.
- **`internal/observe/bringback.go` (new).** `decideBringBack(cause,
  facts, state, host, now) Decision`, the ordered table, and the wait
  arithmetic. Pure.
- **`internal/observe/unstick_store.go`.** `UnstickState` gains the
  bring-back fields. Schema word unchanged; missing fields read as zero.
- **`internal/observe/armed.go`.** `Armed` gains the list of armed acts
  and a `Covers(act)` method.
- **`internal/observe/watcher.go`.** The pass step, `Config.BringBack`,
  `Config.Holder`, `Config.CurrentID`, `Config.StopFacts`.
- **`internal/observe/capture.go` (new).** Capture and the fixture
  format.
- **`internal/cli/observe_bringback.go` (new).** Wires the four Config
  functions: retask core and resume core for `BringBack`, the launch
  record and `resumedRunningID` for `CurrentID`, the stop note, over mark
  and wake record readers for `StopFacts`. `Holder` is left nil.
- **`internal/cli/resume.go`.** `runResume` becomes a thin caller of
  `resumeCore(ctx, target, resumeCaller)`.
- **`internal/watch/scheduler`.** The job field on `Spec`, the oneshot
  unit shapes, the host-keyed record.
- **`internal/cli/observe.go`.** `at-login`, `ensure`, `capture`, and
  the arm command's new output.
- **`internal/clidoc`, `docs/guides/session-watcher.md`.** The new
  cause, decision and reason words, held together by the existing page
  test.

### Key Interfaces

```go
// StopFacts is what the CLI layer reads for one session, as values.
type StopFacts struct {
    StopNote   NoteFact   // none | person | retask(kind) | stale | unreadable
    Over       OverFact   // not-over | over | unreadable
    WakeRecord WakeFact   // none | unsettled | settled (unreadable reads unsettled)
    Queued     QueueFact  // count, or unreadable
    Handoff    HandoffFact // absent until a handoff record exists
}

type Holder int // HolderUnreadable (zero value), HolderNone, HolderHeld

type BringBackRequest struct {
    SessionID string
    Cause     Cause
    Message   string
}

type BringBackResult struct {
    Outcome string // delivered, or retask's or resume's reason word
    NewID   string // set when the session now runs under another id
}

// On observe.Config:
StopFacts func(Marker) (StopFacts, error)
Holder    func(Marker) Holder                 // nil means unreadable
CurrentID func(Marker) (string, bool)
BringBack func(context.Context, BringBackRequest) BringBackResult
```

`OverFact` is built from `removal.ReadMark`: a valid mark is over; none
and voided are not over; a mark or ledger entry that is present and fails
its read (the read's reason set) is unreadable. `NoteFact` is built with
the stop note's own reader, `StoppedOnPurpose()`, and the comparison with
the transcript's last turn the wake pass makes.

`BringBack`'s pre-act check, in the CLI layer, runs the dialog work's two
checks (still armed, now also `Covers`; authority), reads the facts
again, runs `decideBringBack` again, and asks `Holder`. For a stalled
session it repeats the armed, authority, over, mode, wait-record,
person-activity and holder checks between retask's stop and its wake,
using the hook the dialog path already has at that point.

The result's outcome words are retask's and resume's own, from the
closed list `internal/clidoc` holds. A decision line with a non-delivered
outcome carries that word as its reason, so `transcript-dir-gone`,
`hooks-missing`, `dir-not-trusted`, `options-drift`, `policy-tightened`,
`copy-started`, `wake-unconfirmed` and `concurrency` all appear in the
observer's record as they would on a person's terminal.

### Data Flow

A stalled session on a usage limit, on a host armed for bring-backs with
a holder read wired:

1. The pass classes it under the usage-limit stall class and reads the
   reset time from the last line. First seen is stored.
2. `causeOf` gives `usage-limit`. `decideBringBack` gives `leave`
   `before-reset`; one line is written.
3. Each pass reads the last line again. A newer error line moves the
   reset time and writes a line. A turn that ended normally ends the
   stall, and no more lines are written.
4. At reset plus 2 minutes the table reaches the holder row, the holder
   says not held, and the decision is `act`. The pass writes `InFlight`
   and starts `BringBack`.
5. `BringBack` re-checks, then calls retask's core. The core takes the
   instance lock, stops the session, writes its stop note, re-checks at
   the hook, wakes it with the fixed message, and confirms it running.
6. The pass receives `delivered`, appends to `Wakes`, counts one
   attempt, clears `InFlight`, and writes the `act` line.

If the wake is refused at step 5, the session is left stopped with a
note whose `by` is `observe`. The next pass classes it as stopped by a
usage limit; the first cause row doesn't match, the second is skipped
because the note is the observer's own for an act in its store, and the
cause is `usage-limit` again, now waiting out `retry-wait`.

A session stalled on a failed request follows the same steps with the
error kind in place of the reset time: `backing-off` until 5 minutes
after first seen, then `act`, and 15 and 45 minutes for the second and
third attempts if it stalls again with no turn ended.

## Implementation Approach

Each phase names what it takes from main and builds only the rest.

### Phase 1: Cause readings and the decision, recording only

On main: the classes, the transcript reader, the decision line kind, the
store, `SessionFacts`. Builds: the four transcript fields, the queued
count reading, `StopFacts` and its wiring to the stop note, over mark and
wake record readers, `causeOf`, `decideBringBack`, the pass step, the
guide and `clidoc` words. With no `BringBack` wired, every `act` is
written as `would-act`. Depends on the stall and restart classes for the
stalled and restart rows; the stopped rows work without them.

### Phase 2: Recorded stops

On main: nothing. Builds: `niwa observe capture`, the fixture format, the
replay test and the first fixtures.

### Phase 3: Resume core and following an id

On main: `runResume`, `resumedRunningID`, `sessiontranscript.Find`, the
re-key on a new id. Builds: the `resumeCore` extraction with its two
options, `Config.CurrentID`, the marker and store move, the
`previous_session` field.

### Phase 4: Acting

On main: `Config.Unstick` and its wiring, retask's core with the
`observe` caller and its hook between stop and wake, the limits, the host
file, the in-flight mark and the lost-outcome read at start, the instance
lock. Builds: `Config.BringBack` and its wiring, the armed-acts list and
the arm command's output, `Config.Holder` as a nil seam with a test
stand-in, the retry wait and give-up, the outcome lines.

### Phase 5: Start at login

On main: the scheduler's drivers, records, proof and removal for the
watch job, and the restart check. Builds: the job field, the oneshot unit
shapes, `niwa observe ensure`, `niwa observe at-login`, the guide section.

## Security Considerations

**What an act can do.** A bring-back puts one fixed-text turn into a
session that was dispatched in auto mode and resumes it with the options
in its launch record. It can't widen anything: drifted options and a
tightened policy both refuse, the observer's resume refuses where a
person's would downgrade, and no instance is restored. The message
carries a cause word from a closed set and nothing read from the session.

**Untrusted input.** The transcript, the job record, the stop note, the
over mark and the wake record are all files a session's own process, or
anything running as the user, can write. They are read as structured
fields with bounded sizes, and none of their text reaches a line or the
message. A forged usage-limit line can delay or bring forward one
bring-back within the 8-day bound and the attempt limits. A forged stop
note saying `niwa stop` can keep a session stopped, which is the safe
direction. A forged over mark doesn't count, because the ledger doesn't
vouch for it. The limit type is mapped to three words before it is
written.

**Who can turn acting on.** Only `niwa observe arm`, run by a person,
after the accuracy check. An older marker doesn't cover bring-backs. A
session can't arm the host: the marker's attribution check is the dialog
work's and is unchanged.

**The holder rule fails closed.** With no holder read, nothing acts.

**Loops.** Three attempts per cause until a turn ends normally, six wakes
a session a day, twelve acts a host an hour, a 30-minute wait after any
undelivered try and give-up after three. A bring-back's turn is ledgered
as niwa's, so it never reads as a person's activity and can't reset the
wake pass's limit.

**Start at login.** The login item runs the user's own niwa as the user,
with a fixed argument list and the captured environment the scheduler
already validates. It is installed only by `niwa observe at-login on`.
The command it runs starts the observer and nothing else; an observer
that starts at login acts only if the host is armed.

**Recorded stops.** Capture drops every text field and replaces ids, so a
fixture committed to a public repository carries no session content. The
fixture format has no free-text field to put any in.

**Data exposure.** Decision lines carry ids, class, cause, reason,
counts and times. They add no content to the record beyond what session
lines already hold.

## Consequences

### Positive

- A stalled or stopped auto session's cause is in the record on every
  host, armed or not.
- No new lock, counter store, launcher or installer.
- The observer and the wake pass read the stop note and the over mark
  with the same functions, and can't both wake one session.
- `niwa resume` gains a core other callers can use.
- A hand-resumed session stays watched.

### Negative

- No host brings a session back until the holder read exists, and no
  stalled session is decided until the stall classes land.
- A host armed for dialogs has to be armed again.
- A unit that is over but not yet marked can be brought back once before
  removal marks it.
- One session can receive the observer's wakes and the wake pass's in
  the same day.
- A usage limit makes every stalled session on a host due at once, and
  the hourly host limit spreads them over later hours.
- A person's `niwa retask` or `niwa resume` can be refused with
  `concurrency` while the observer acts.

### Mitigations

- Recording works without either dependency, so a host's record builds
  toward the accuracy check meanwhile.
- `niwa observe arm` says what it arms.
- The over mark is read before every act and again before the wake.
- The `concurrency` refusal names the lock, and the command can be run
  again.
