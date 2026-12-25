---
schema: design/v1
status: Planned
problem: |
  The observer classes a stopped or stalled dispatched session, and nothing
  acts on that. Most pieces a bring-back needs are on main: an act path that
  clears dialogs through retask's core, a per-host arm marker, a stop note
  that names who stopped a session, an over mark, an instance lock that
  serialises resume, retask and the wake pass, a wake pass with a count of
  its own, and a record that names stalls and restart deaths. What's missing
  is a cause for each stop that never mistakes somebody's own stop for an
  accident, a decision per session, a second act through the same path, and
  a way to start the observer at login.
decision: |
  A pure cause function turns the observer's own reading of a session, the
  stop note, the over mark, the runner's settle and the last live class into
  one cause word. It asks first whether somebody may have made the stop, and
  only then what else could explain it. A pure decision function runs the
  ordered table on every host. On a host whose arm marker lists bring-backs,
  the pass calls `Config.BringBack`, which goes through retask's core with
  the `observe` caller and no other path, and runs the whole table again
  under the instance lock before the stop and before the wake. Acts count on
  the observer's own counters and yield to the wake pass while it is going
  to act. The holder read that DESIGN-niwa-held-sessions designs gates every
  act and arming itself, and start-at-login is a second job kind in
  `internal/watch/scheduler`.
rationale: |
  Everything a bring-back touches already has one owner on main, so the
  design adds readers and callers and no second copy of anything: no new
  lock, no new counter store, no second installer, no second launcher.
  Asking what the runner's record rules out, instead of what it suggests,
  keeps a deliberate stop down even when a usage limit had stalled the
  session first; the cost is that a session the runner killed by itself
  stays down too. Keeping cause and decision pure lets recorded stops replay
  through production code, which is the only way to test a usage limit. Two
  things have to happen before any host brings a session back: the holder
  read has to exist, and a person has to arm the host again.
upstream: docs/prds/PRD-session-resume-stopped.md
decision_provenance: inline-resolved
---

# DESIGN: session-resume-stopped

## Status

Planned

Two plans build this. The first had seven steps and is retired: its steps one
and two built phases 1 and 2 below, without the queued count and with the
causes a usage limit and somebody's own stop need.
[PLAN-session-bring-back](docs/plans/PLAN-session-bring-back.md) holds what is
left of phase 2 and phases 3 to 5, one pull request each. Phase 6, start at
login, gets a pull request of its own and isn't in the second plan. Where this
document says what is "on main" or what niwa does "today", it means main before
phase 1.

## Context and Problem Statement

The observer (`niwa observe run`, `internal/observe`) makes a pass every 120
seconds over the dispatched sessions it holds markers for. It classes each
one and writes a session line when the class changes. The PRD asks for the
next step: decide per session, by cause, whether and when to bring it back,
and on an armed host do it.

Most of what this needs is on main already. The design uses these as they
are and repeats none of them:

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
- **The stop note.** `niwa.stop-note/v1` under the workspace root's
  `.niwa-launch/stop-notes/`. Its `by` is `niwa stop` or the retask
  caller kind (`cli`, `watch`, `observe`, `authority-change`, `wake`,
  `review-followup`). `StoppedOnPurpose()` is true only for `niwa stop`.
  A note with no `by`, from an older niwa, is not a person's stop. The
  wake pass also requires the note to be newer than the transcript's last
  turn. A delivered retask removes the note. The observer doesn't read
  the note today, and neither does `niwa watch` when it continues a review.
  `niwa stop` writes no note for a session with no process: it reports
  success and returns.
- **The over mark.** `<instance>/.niwa/retired.json`, written by
  removal's over seam when the workspace's `[session.over]` command says
  the unit is over, or by `niwa retire`. `removal.ReadMark` returns none,
  valid or voided, and counts a mark only when niwa's ledger vouches for
  it. A mark or ledger that can't be read comes back as none, told from an
  absent one only by the wording of its reason. The wake pass's `unit-over`
  hold is that read.
- **The instance lock.** `~/.niwa/locks/i-<hash>.lock`, taken with one
  non-blocking try by `niwa resume`, retask's core for every caller kind,
  `niwa stop`, `niwa retire`, reap and the wake pass's settles. A held
  lock gives the `concurrency` refusal.
- **The wake pass.** `niwa wake run` wakes a session whose koto wait has
  a met item. It has its own switch, its own record under
  `~/.niwa/wake/sessions/`, and its own limit of 10 wakes since a person
  last typed in the session. It shares no counter with the observer. Its
  record's states are held, claimed, delivered, sent-unconfirmed and spent,
  and a held wake carries a reason word.
- **The stall and restart classes.** A session alive and idle after a
  usage-limit error is classed stopped by a usage limit with reason
  `idle-rate-limit-line`, and one after a failed request is stopped by a
  failed request with `idle-request-error-line`. A session whose process is
  gone has `rate-limit-line` and `request-error-line`. A death at a host
  restart is process died with `stopped-by-reboot`. A session line's
  `sources` carry `errorKind`, `errorAt`, `limitType`, `limitResets` (the
  later of the runner's two reset fields when both are there) and
  `rebooted`. The classing records only: `DecidedClass` maps these readings
  back to the class they had before, and every decision on main, the dialog
  work's, the alerts' and the idle workers' path's, takes the mapped class.
- **The runner's settle.** The pass reads the runner's daemon log for each
  job with no process. `sources.DaemonJob` says how the job last settled and
  when it was last claimed. The daemon writes `killed` whenever it kills a
  job's process, for a finished job, for one a limit stopped, and for one
  somebody told it to stop. No field says which.
- **The workspace's mode command.** A workspace can configure a command
  under `[session.answers.mode]` that says whether somebody is attending a
  session. The dialog work asks it (`Config.Mode` under `final_say`, the
  answer gate otherwise) on the pass and again in both of an act's checks.
  The other answer commands are about a dialog that is standing.
- **Resume and retask.** A session can run under an id other than the
  one niwa recorded (`resumedRunningID` reads the runner's job record),
  and its transcript's folder can move (`sessiontranscript.Find`).
  Refusals now include `transcript-dir-gone`, `hooks-missing` and
  `dir-not-trusted`. Retask refuses a session whose job entry is gone with
  `job-entry-gone`, and one whose job record reads working with `busy`
  unless a stop note says niwa stopped it.
- **The scheduler.** `internal/watch/scheduler` installs, inspects and
  removes an OS timer (a systemd user service and timer, a launch agent,
  or a marked crontab block) for `niwa watch --once --scheduled`. Its
  `Spec` has no field for another command.
- **The restart check.** Every niwa command starts a missing observer
  (`restartWatcher`, `ensureWatcher`). Nothing runs at login.

Two things are not on main and are not this design's to build. Each is
a named dependency:

- **The handoff record.** Nothing in niwa writes a record that a stop was
  a handover to a successor.
- **The holder read.** niwa has no built way to tell that another program
  holds a session. `docs/designs/DESIGN-niwa-held-sessions.md` designs one.
  The wake pass checks for an attached terminal, which that read leaves to
  it, and the observer checks who owns a permission prompt.

What stays to be designed here: where each cause's evidence comes from;
how a stop somebody made is kept apart from the rest; how a bring-back is
delivered and with which options; what serialises it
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

- **A stop niwa can see somebody made stays.** It beats every other driver
  here. Where niwa can't rule one out, the session is left alone. Decision 11
  names the three stops that leave nothing to read.
- **One owner for each thing.** Retask's core owns waking a listed session,
  the instance lock owns serialising, the scheduler owns OS timers, the
  classing owns classes. A second copy of any of these drifts.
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

Resolved inline. The cause of a stop or stall has to come from somewhere the
observer can read without parsing text. The question is how much of that
this design builds and how much it takes from the record.

**Chosen: the raw reading, plus one structured field.** The class, reason
and sources are the observer's own reading of the session, the `Reading`
value, and not what `DecidedClass` maps it back to. That mapping turns a
stall into a turn that ended and a restart death into can't tell, so a cause
computed after it would never see either. It would also let a stall reset
the attempt counts, since a turn that ended is what resets them. So the pass
computes the cause, the last live class and the bring-back counts' reset
from the raw reading, and keeps `DecidedClass` for everything that uses it
today: the dialog work, the alerts, the idle workers' path and the relaunch
check see no change. The pass uses:

- For a usage-limit class: `limitResets` and `limitType` from the session's
  sources. `limitResets` is already the later of the two fields the runner
  writes when both are there, and either one alone otherwise. It is readable
  only when it is later than `errorAt`, no more than 8 days after it, and no
  more than 8 days after the clock of the pass that reads it. The last bound
  is against the observer's own clock, so a line with a made-up timestamp
  can't push a wait past 8 days. `rateLimitType`, carried as `limitType`,
  changes nothing about whether or when the session comes back. It is mapped
  to a closed word (`five_hour`, `seven_day`, `other`) and carried on the
  decision line. A missing or unknown value maps to `other` and doesn't
  affect the reset time.
- For a failed-request class: `errorKind` from the session's sources.
  `server_error` is retryable. `authentication_failed` and
  `invalid_request` need a person; a refused request is recorded by the
  runner as `invalid_request`. A row with no `errorKind` gives
  `cause-unknown`. Those are the only kinds main's reader knows beside
  `rate_limit`. Any other, a dropped connection's `connection_failed` among
  them, reads as an unknown error: a stopped session is can't tell, a live
  idle one keeps its turn-ended class, and neither is brought back. Adding
  `connection_failed` to the reader's list takes one captured line that
  shows the runner's real spelling and is not part of this build; once the
  reader knows it, it joins `server_error` here.
- From the runner's job record for the session: the queued count, for
  the idle-retired cause.

Three more facts come from readers main already has, called from the CLI
layer and handed to the pass as plain values: the stop note
(`workspace`'s reader and `StoppedOnPurpose()`), the over mark
(`removal.ReadMark`), and the wake pass's record for the session
(`internal/wake`). `ReadMark` gains a typed answer for "there and
unreadable", so the pass never matches the text of a reason.

A host restart is taken from the `stopped-by-reboot` reason, and this design
adds no second reader of the boot time. What the session was doing before
the restart comes from the last live class the store keeps. Where the store
has none, which is every session on the first run after an upgrade, the
cause is `cause-unknown`. A session whose transcript ends on an error line
keeps that error's cause through a restart, a crash or a retirement, so none
of the three can bring it back before its limit lifts.

**A stall that waits on a person.** The runner writes a stated need into the
job record of a session a usage limit stalls, and the reading's
`WaitingOnPerson` flag counts a stated need. So the flag can't be the test:
it would leave every such stall down. The cause function uses the parts that
do mean a question was put to somebody: an open question (`AskAsked`), a
block record (`JobBlockRecord`), or a last live class before the stall that
was a dialog or a turn that ended with somebody asked. Any of these gives
`stalled-on-person`, or `waiting-on-person` for a session that died or was
retired with no error line. A stated need with no last live class kept, or
an unreadable `Ask` or `JobBlock`, gives `cause-unknown`, in a row that
comes before every cause that is brought back.

*Alternative: decide from the mapped class, as the rest of the pass does.*
Rejected: it hides exactly the sessions this design is about.

*Alternative: default a restart death with no last live class to
`host-restarted`.* Rejected: it guesses that a session was working, and the
session may have been waiting on a person or finished.

*Alternative: read the reset time from first seen plus a fixed wait.*
Rejected: the five-hour and seven-day limits differ by a factor of 30,
and the line already states the time.

*Alternative: read one reset field.* Rejected: some lines carry only the
one under the quota limits.

### Decision 2: How a bring-back is delivered

Resolved inline. **Chosen: `Config.BringBack` beside `Config.Unstick`,
through retask's core only.** The pass calls one function with the session
and its cause. The CLI wires it to retask's core with the caller kind
`observe`. For a stalled session (retask's live idle or live waiting worker)
the core stops it, lets it settle and wakes it. For a stopped one it wakes
it as it is. The core already refuses on drifted options, a tightened
policy, a moved or missing transcript folder and a held lock, already
removes a copy, and already writes its stop note with `by: observe`.

**A session the runner no longer lists is not brought back.** The watcher
classes such a session as gone, or as can't tell when it can't rule out that
it still runs, and never as stopped, so the cause function would never have
had a row for it, and retask's core refuses it with `job-entry-gone`. So
nothing here changes `niwa resume` or takes a core from it. The pass makes
no decision for an unlisted session, and a person can still run `niwa
resume`.

**A session that died in the middle of a turn.** Its job record still reads
working, and retask's classification refuses it as `busy` because it can't
tell a dead worker from one between two readings. It admits such a session
today only on a stop note or with `Interrupt`, and neither fits: there is no
note, and there must be nothing to interrupt. The core gains one admission,
`DiedMidTurn`, which only the bring-back caller sets. With it, a busy
reading with no live process is taken as a stopped worker when the
instance's process tree also reads quiet, using the tree reader the watcher
classes with. The core runs its classification after it takes the instance
lock, so both reads are made under it, whatever the pass saw before. A live
process, a tree that isn't quiet, or either read failing keeps today's
refusal, and nothing is ever interrupted. The same two reads run once more
at the hook before the wake.

When does each happen? A stalled session is woken at the time its cause
gives, the same as a stopped one: a usage limit at the reset time plus 2
minutes, a retryable failed request at 5, 15 and 45 minutes. It is
stopped only at that moment, as part of the wake, and never earlier.

**Work in flight.** A stalled session is stopped only when nothing of its
own is in flight. The wake pass's `kept-up` read can't answer that. It
requires the last turn to have ended cleanly, which a stall's never did, and
it reports an unreadable input as "not kept up", which here would read as
permission to stop. `BringBack` gets a read of its own with three answers,
from the job record's in-flight counts retask's snapshot already carries:
none when both counts are stated and zero (`InFlight.Empty`), some when
either is above zero, and unreadable when the record can't be read or a
count is missing. Some gives `leave` `work-in-flight`, unreadable gives
`cant-tell` `in-flight-unreadable`, and either way nothing is stopped. An
act called off here, or by the table run again under the lock, counts no
attempt and nothing toward the give-up after three, since those facts change
by themselves. An act retask refuses with `open-elsewhere` is treated the same
way. Either does start the 30-minute wait: the host's act is already
written, so trying again each pass would use up the host's hour.

**The message.** Fixed text with the cause word filled in, as the PRD gives
it. It says the last steps may have finished without their result being
recorded, tells the session to check before it repeats anything outside the
machine, and to stop and say so if it can't tell. It goes in as the prompt
retask's core composes, so the core's own notice of the calls cut while
running stays in the same turn.

Nothing here calls admission, as the hand-run command doesn't.

*Alternative: run `niwa retask` as a child process.* Rejected: the dialog
work already calls the core in process, and a child process loses the typed
outcome.

*Alternative: give the bring-back `Interrupt`.* Rejected: it admits a worker
that is really mid-turn, and stops it.

*Alternative: resume an unlisted session through a core taken from `niwa
resume`.* Rejected: it would have to act on "can't tell".

### Decision 3: What serialises an act, and where state lives

Resolved inline.

**Chosen: the instance lock and nothing new; the pass stays the store's only
writer.** Retask's core takes the instance lock with one non-blocking try,
before it reads anything. That is the same lock `niwa resume`, `niwa
retask`, `niwa stop`, `niwa retire`, reap and the wake pass take, so an
observer act and any of those on one instance can't overlap. A held lock
gives `concurrency`: nothing was stopped or woken, no attempt is counted,
the 30-minute wait doesn't start, and the session is decided again after a
short wait. The wait is needed because the host's act is written before the
act starts, so a pass that retried every 120 seconds would spend the host's
12 acts an hour on one locked instance. It is at least 10 minutes and less
than 30, and its exact length is the build's; the session reads `retry-wait`
meanwhile. A person's command that meets the observer's act is refused the
same way and can be run again.

Bring-back state goes in the store the dialog work has: `UnstickState` gains
the cause, the per-cause attempt counts, the times of undelivered tries, the
reason of the last one, whether the alert that niwa stopped trying was
accepted, the reset time read, and the last decision and reason. That mark is
kept here and not in the alert store, whose planner would end the entry and
send a cleared message. For an act that was called off, or refused with
`open-elsewhere`, only the time its 30-minute wait runs from is kept, not a
try. `Wakes` and `InFlight`
are used as they are, which is what makes the daily limit and the
one-act-per-session rule shared with the dialog work. `Attempts` stays the
dialog work's: it is one count, reset by rules of its own. The dialog fields
are cleared on every pass that finds no dialog, so the first-seen time and
the last live class of a stop are fields of their own that this clearing
leaves alone. `host.json` is used as it is. Acts run off the pass loop as
the dialog work's do; the act reports its outcome to the pass, and the pass
writes it. When an id changes (Decision 7) the store entry and the session's
alert entry are renamed with the marker.

**An interrupted bring-back starts over.** `InFlight` is a bare time today,
and what the observer does with one it finds at start assumes a dialog: it
keeps a pending wake for the session and later finishes it by the dialog
table. For a bring-back that would send a wake on facts read hours ago. So
the store records the kind of the act beside `InFlight`, written with it
before the act starts, and no kind reads as a dialog. For a bring-back, the
read at start and the settle of an undelivered act never create a pending
wake. The lost outcome is recorded as `outcome-lost`, counts one attempt and
one undelivered act, and goes into `Wakes` at the time the act began, since the
wake may have been sent. The next pass decides the session from the start
with the bring-back table.

When retask confirms that it stopped a stalled session, the pass stores that
with the act: the time of the stop and of the note. Confirmed means the stop
settled (`StoppedAt` is set); `Stopped` alone is also true for a stop that
failed or never settled. A run refused between the settle and that time, by a
second hold check or a transcript folder that moved, leaves the stop
unconfirmed and the session down. That record is what lets
a later pass treat the stop as the observer's own (Decision 10). An observer
killed between the stop and that write leaves no such record, and the
session is `cause-unknown` from then on. That is on purpose: the stop could
have been somebody else's.

*Alternative: per-session lock files and a host-file lock.* Rejected:
there is no second writer on main to guard against. If one is added, that
change brings the lock it needs.

*Alternative: a separate store for bring-backs.* Rejected: the wake
window and the in-flight mark are shared limits, and two files for one
count can disagree.

*Alternative: wait for the instance lock.* Rejected: every other taker
uses one try, and a pass that waits stops recording.

### Decision 4: Which counter a bring-back uses, and who owns a shared session

Resolved inline. **Chosen: the observer's counters only; the wake pass owns
a session it is going to wake.** A bring-back counts toward the observer's 3
attempts for the cause, its 6 wakes a session in 24 hours and its 12 acts a
host in an hour. A wake that was sent and not confirmed counts as an attempt
too: retask's `copy-started`, `copy-left`, `wake-unconfirmed` and
`woke-with-drift` all mean the session may have taken the turn. The dialog
work counts such a wake toward the day's 6 and not toward its attempts, and
keeps doing so; for a bring-back it would let a session that never confirms
be woken without end. The wake pass's own wakes are counted in the wake
pass's record against its limit of 10. They do not count against the
observer's limits, and a bring-back doesn't count against the wake pass's.

For ownership, the pass reads the wake pass's record for the session. The
wake pass keeps a wake in the held state for its own limit and for its
switch being off, and neither clears without a person, so "held" can't mean
"owned": a stopped session could then be left by both programs for good. The
record owns the session when it shows a claimed wake; a wake held with
`quiet-period`; or, for a session with no process, one held because the
process was running or a terminal was attached (`running`, `kept-up`,
`attached`, `attach-unknown` and their overdue forms), since the wake pass
wakes that session once its process has ended. No other reason the wake pass
writes owns it. The three stop counting after 60 minutes of the same record,
timed in the observer's store, which covers a wake pass that no longer runs.
A record that fails its read, or carries a reason the observer doesn't know,
counts as owned with no such end. The decision is `leave` `wake-owned`, and
the observer never writes that record. Both programs take the instance lock,
so even a race between the read and an act can't put two wakes into one
session at once, and the retask core's own checks refuse the second.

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

Resolved inline. **Chosen: one marker that lists what the person agreed
to.** `Armed` gains a list of acts: dialogs, or dialogs and bring-backs. A
marker with no list, from an earlier niwa, arms dialogs only, and so does
one whose list holds no word for bring-backs. The pass asks the marker
whether it covers bring-backs at decision time and again in `BringBack`'s
checks under the lock. The daily re-check and `niwa observe disarm` are
unchanged and remove the one marker.

**The list never grows by itself.** Only `niwa observe arm` writes it, and
that command stays a person's act: it already refuses every other caller and
asks for a code typed at the terminal. The re-check keeps or removes the
marker and never rewrites it. Coverage is read from the marker alone, never
from what the build can do, so installing a niwa with the bring-back path,
or one with the holder read, changes nothing on an armed host.

**Arming refuses to cover bring-backs with no holder read.** `Arm` is told
whether `Config.Holder` is wired. When it isn't, the command arms dialogs,
writes a list of dialogs only, and says that bring-backs aren't covered
because this niwa can't tell whether another program holds a session. A
marker written then stays dialogs-only after the holder read lands, because
nothing but a new arming rewrites it.

**The text before the code.** `confirmArm` today says only that the watcher
stops and wakes dispatched sessions where its table ends in acting. When the
arming would cover bring-backs, it says, before it asks for the code, what
the two acts are, and this in plain words: a session that was cut off in the
middle of a step may push, release, comment or call a service a second time
when it comes back; niwa tells it to check first and can't make it. It then
names the three stops that may not hold (Decision 11): a session that is
already down and is then stopped from Claude's own controls may come back, so
may one whose process was killed, and a session stopped from Claude's own
controls at the moment niwa is acting on it may be woken again. It ends with the way to keep a
session down, `niwa stop`, and with what that does: niwa won't bring the
session back until somebody wakes it, though Claude or a person can still
start it. It promises no more, because niwa controls neither. The guide's
section on arming says the same. When the arming covers dialogs only the
command says that and leaves the rest out.

*Alternative: let an existing marker cover bring-backs.* Rejected: the
person agreed to dialogs being cleared, not to sessions being restarted.

*Alternative: a second marker file.* Rejected: two markers can disagree,
and the re-check would have to remove both.

**The workspace's mode command counts here too.** Leaving it out would let a
bring-back move a session the workspace says somebody is attending. The pass
asks it as the dialog work does: under `final_say` its answer is the
session's mode before the table runs, and otherwise it is asked once the
table gives `act` or `would-act` and can only turn that into a leave
(`workspace-held`). Both checks under the lock ask it again. The request's
`dialog` is null, as it is when the removal rule asks. `leave_standing`,
`reason_gone` and `needs` describe a standing dialog and aren't asked.

### Decision 6: Sessions another program holds

Resolved inline. The rule is the PRD's: nothing niwa does on its own starts
or stops a session another program holds.

**Chosen: a `Config.Holder` function the pass calls last, which the design for
held sessions supplies.** It returns one of three answers for a session: not held,
held, or unreadable. With no function wired, the answer is unreadable. The
pass calls it only for a session every earlier row of the table has passed,
and hands the answer to the decision function, which checks it after every
other row, so the record shows the cause and the wait for every session, and
shows `holder-unreadable` only where the holder read is all that stands in
the way. `BringBack` asks again as part of the whole table it runs under the
lock, before a stall's stop and before every wake. Arming asks whether the
function is wired at all (Decision 5).

How the answer is produced is designed in
`docs/designs/DESIGN-niwa-held-sessions.md`: its `no` is not held, its `yes`
is held and its `unknown` is unreadable. `Config.Holder` calls that read and
nothing else. It isn't built yet, so the function stays unwired, and until it
is wired no host brings a session back.

**A terminal attached to a stalled session.** The holder read answers `no` for
a session whose own background process runs with a terminal attached, because
no second program has the conversation open. Stopping that session would still
close somebody's terminal. So a session with a terminal attached counts as
held, through a second function, `Config.Attached`, wired to the check the wake
pass has (`wakeAttached`). The pass calls it where it calls the holder read,
only for a stalled session whose process runs, and `BringBack` calls it again
under the lock, at the hook before the stop. Attached gives `leave`
`held-elsewhere` and can't tell gives `cant-tell` `holder-unreadable`: the
table takes the two answers together, unreadable before held, as its rows are
ordered. With no function wired the answer is can't tell. The wake pass keeps
its own words and its own holds for the same two answers. It isn't asked
before the wake: by then the session has no process.

*Alternative: fold it into `Config.Holder`.* Rejected: arming asks whether the
holder read is wired, and a check that is always there would hide that it
isn't.

*Alternative: use the attached-terminal check alone meanwhile.* Rejected: it
answers for a terminal attached to a running session only, and misses an app
or a plain terminal with the conversation open.

### Decision 7: Watching a session whose id changed

Resolved inline. Markers are keyed by the id at dispatch. After a person's
`niwa resume` niwa can re-key its records to a new id, and the runner can
continue a session under a new id while niwa's records keep the first. The
acting path already follows both. The watching path doesn't.

**Chosen: a `Config.CurrentID` function the pass calls for each marker.**
It gives both ids, the one the session runs under and the one niwa's records
name, and whether they are certain. The CLI reads the second from the launch
record for the marker's dispatch id (which names the id niwa's records moved
to) and the first from the runner's job entry, with a lookup of the observer's
own beside `ResumedRunningID`: the same checks, over the jobs directory the
observer reads everything else from, and an answer that says when the two ids
couldn't be tied. When the running id differs from the marker's session id, the
pass writes a marker with the new id, keeping its dispatch id and dispatch time,
moves the store entry and the alert entry, and writes the next line under the
new id with the old one in a `previous_session` field. An answer that isn't
certain leaves all three as they are. When it still names another running id,
the session isn't called gone for having no row under its old id. When it names
none but niwa's records have moved to a new id, a row under that id does the
same, and without one removal is asked about the new id instead of the old.
When it names neither, there is no other id to look for, and the session is
judged as any other with no row. The new marker also names the old id until the move is over, so a
pass that was cut short is finished by the next one.

The stop note, the wake record and the over mark stay under the id niwa's
own records hold, which isn't always the one the session runs under now. So
the marker keeps the id niwa's records name beside the running one, and the
hooks read all three through the session's mapping, as `niwa stop` and the
wake pass do. A stop note looked up under the running id alone would be
missed after a change, and the session woken over it.

A continued session's job entry stays filed under its first id and names both.
It counts as the session's own only when it is the one entry that names the
running id and it is filed under the recorded one; anything else reads as an
entry that can't be read. No dialog act is made for such a session. The
observer's act takes only a session that niwa's records name by the id it runs
under, so it would refuse this one on every pass and use up the host's hourly
limit.

*Alternative: key everything by dispatch id.* Rejected: every existing
line, alert and store entry is keyed by session id.

### Decision 8: How start-at-login is installed

Resolved inline. **Chosen: a second job kind in
`internal/watch/scheduler`.** `Spec` gains a job field with two values. The
watch job is what exists. The observer job is a oneshot with no interval: a
systemd user service enabled for the default target, a launch agent with
`RunAtLoad`, or an `@reboot` line in the scheduler's marked crontab block.
Its command is `niwa observe ensure`, a new subcommand that runs the restart
check every niwa command already runs and exits. The observer job is keyed
by host, with no workspace key, and its install record is
`~/.niwa/observer/at-login.json`. The scheduler's drivers, its unit naming,
its proof step and its removal are reused; `niwa watch schedule status`
lists watch jobs only.

The CLI is `niwa observe at-login on|off|status`. `on` and `off` refuse a
caller niwa places inside an agent session. `on` installs through the
scheduler and writes the record; `off` removes both; a host that never ran `on` has neither. A host the
scheduler's probe refuses for the watch job is refused for the observer job
with the same message.

A host with a watch schedule installed already gets the observer back
after a restart, at its first scheduled pass, because that pass is a niwa
command. The guide says so.

*Alternative: a separate installer that writes unit files.* Rejected:
it would be a second copy of driver selection, unit naming and removal.

*Alternative: run the long-lived observer as the unit.* Rejected: the
observer exits when it has no markers left and is restarted by the check;
a oneshot that runs that check keeps one way of starting it.

### Decision 9: What a recorded stop is

Resolved inline. **Chosen: a capture command and a replay test.** `niwa
observe capture <session>` writes the structured inputs the pass read for a
session (the listing row, the job state fields, the transcript's decoded
error fields, daemon log events, the clock) with ids replaced and no text
fields, as a fixture. The fixture is built from a fixed list of fields, each
a number, a time, a boolean or a word from a closed set; a value outside its
set is written as `other`. It holds no path, instance name, workspace name
or log line. A replay test feeds fixtures through the production cause and
decision functions at named clock times. Replayed stops never enter a host's
record. The fixture carries the five error and restart fields in `sources`,
the settle word and the queued count. It also carries three fields of the
daemon job's record that `sources` doesn't hold: the earlier end that isn't
ruled out, the time of the last settle and the time of the last claim. Without
the claim time every replayed stop that a crash, a retirement or a lost process
rules out live would be `stop-not-ruled-out`, and without
the earlier end a stop that was left alone live could replay as one nobody
made.

*Alternative: hand-written fixtures.* Rejected: the point is the
runner's real field shapes.

### Decision 10: How a stop somebody made is told from the rest

Resolved inline. The rule is the owner's: a session a person or a manager
stopped is never brought back, and when niwa can't tell, it is left alone
with the reason recorded. niwa can keep it for every stop that leaves
something to read; Decision 11 names the three that don't. The watcher's class can't carry that rule. For a
session with no process it looks at the last line of the transcript before
it looks at how the job settled, so a session that stalled on a usage limit
and was then stopped with the runner's own stop is classed stopped by a
usage limit. It also classes a job whose recorded process is gone as process
died, whatever the settle said.

**Chosen: rule somebody out from the settle, before any cause that is
brought back.** After the stop note's rows the cause function asks whether
the runner's record rules out a stop. It does in three cases, taken from the
last thing the log says about the job, and only when the listing doesn't
show the job as `stopped`:

- the settle is `crashed` (`DaemonCrashed`);
- the daemon retired the job itself (`DaemonRetired`);
- the daemon claimed the job and never settled it (`DaemonRunning`), and its
  process is gone.

A retirement or a crash rules out somebody's stop only if the log shows no
other end since the runner last started the job. An unknown reason, or `done`
with no retirement before it, counts as such an end, as a kill does. An
earlier retirement or crash doesn't, so a job that crashed twice still rules
out a stop. A `retire: settled` line still changes nothing.

The log reader folds a job's lines to the last event, and a retirement after
a kill would read as a retirement, so it also keeps the last such end since
the last claim, a kill before the others. The decision line's settle word is
that end's when there is one.

The reader takes only the last part of a long log. When that part holds no
start of the job, none of the three cases rules out a stop, because an earlier
end may lie before it.

Everything else gives `cause-unknown` with reason `stop-not-ruled-out`:
`killed`, `done`, an unknown settle, a retirement not yet settled, no line in
the part of the log read, no start of the job in that part, and a log that
can't be read. The decision line carries the settle word, so a person reading
it sees that a kill is what niwa couldn't explain. The classes and session
lines stay as they are; only the cause differs.

Two things pass the row. The first is a session whose process is alive: a
stall hasn't been stopped by anyone. The second is the observer's own stop.
A bring-back's stop settles `killed` like any other, so without an exception
a refused wake would strand the session. The exception needs all of: a note
with `by: observe`, no turn since it, written after the job's last claim (no
claim time known fails the test), and a stop retask confirmed for a
bring-back that the store records with that same note's time. The record is
cleared when a wake is delivered and replaced when a bring-back stops the
session again. A retry on a session that is still down stops nothing, so it
leaves the record as it is. The match on the note's time is what keeps an
old confirmation from vouching for a later note. A confirmation the store
never got (Decision 3) fails the test. The store keeps the start time of the
session's last bring-back after the act is settled, and an `observe` note
written at or after it belongs to that bring-back: row 3 passes it by, and
row 5 leaves it. With no bring-back in the store the note is some other
retask's and row 3 gives `retask-stopped`. That is what a note from a dialog
wake gets here, while the dialog work finishes its own wake as it does
today.

The runner's own stop, given to a session a bring-back had already stopped,
has no process to end and may record nothing; the exception can't see it. The
PRD lists it with the same gap for a crashed or retired session.

The exception has one more condition, which narrows the last gap. Retask
writes its note just before it stops the session, so the runner's settle for
that stop is dated at or after the note. A settle dated earlier is a stop
somebody else made first, and row 5 leaves the session. That holds at the
check right after the observer's own stop too, the one place where the two can
meet.

What the rule costs: the daemon also kills jobs by itself, some of them
after a usage limit, and those stay down. No record on the machine tells
that kill from somebody's stop. The settle line has a word and a time, the
job record and the listing say `stopped` or `done`, and nothing names who
asked. A record the runner's stop command wrote, or a wrapper that writes
niwa's stop note before it, would show it; neither is part of this build.

*Alternative: trust the error line.* Rejected: it says why the session
stalled, not who stopped it.

*Alternative: treat `killed` as a stop only when it comes within some time
of the error.* Rejected: a coordinator can stop a stalled worker a minute
after it stalls.

*Alternative: change the watcher's class order.* Rejected: the class is
scored in the accuracy record and read by the dialog work and the alerts,
and what it says, that a limit ended the last turn, is true.

### Decision 11: How one `niwa stop` keeps a session down

Resolved inline. `niwa stop` has to be the one command a person can rely on.
On main it isn't, for four reasons:

- the dialog work can owe a session a wake, and neither the read that rebuilds
  that wake after a restart nor the one that finishes it looks at the stop
  note;
- any turn after the note ends it, whoever or whatever wrote the turn;
- the note is stamped before the process has gone, so a turn that lands while
  it ends is later than the note;
- a session with no process gets no note at all.

**Chosen: one check of the note, inside retask's core.** The check answers
one of four: no stop, stopped on purpose, can't tell what came after, or the
note can't be read. The core runs it for every
caller that acts by itself (`observe`, `wake` and `watch`) and for
`authority-change`, after it takes the instance lock and before a
stop, and again as the last thing before it sends the wake. Any answer but
the first refuses, with `stopped-on-purpose`, `release-unknown` or
`stop-note-unreadable`, and stops and wakes nothing more. `niwa stop` takes
the same lock to write the note, so none can land between that last check and
the wake. A note written after the pass began is therefore seen on every
path: a bring-back, the owed dialog wake, the wake pass, and a review `niwa
watch` continues. `niwa retask` and `niwa resume` aren't checked:
running one is the deliberate wake. `niwa authority change` is run by somebody
too, but to change a record and not to start the session, so a refusal leaves
its notice pending for the next wake, as a busy session does now.

The cause function and the wake pass's holds call the same check, so the
record and the act never disagree. In the pass, an owed dialog wake is
dropped when the note stands, with a `leave` `stopped-on-purpose` line. The
pass stays the store's only writer: `niwa stop` writes its note and the
next pass drops the wake.

**What releases a stop.** Only a deliberate wake dated after the note: a turn
the activity read already gives a person, a person's answer to a permission
prompt, or a `retask` entry in the session's ledger. It's the entry's own time
that counts, so a wake sent before the stop doesn't release it when its turn
lands afterwards. A `resume` entry doesn't release the stop by itself, because
it's written before a launch that can still fail: it releases only through a
turn it claims. `niwa resume`, with a prompt or without, removes the note once
the session is running, as a delivered retask does, and one that is refused or
fails to launch leaves it. The wake pass and `niwa
authority change` write `retask` entries too, but can't write one after a note
that stands, since the check comes first. A turn labelled as a task notification, a
schedule, a message from another session or the harness's own doesn't
release, and neither does one the ledger gives the observer or `niwa watch`,
even when a wake sent before the stop lands after it. Anything else is can't
tell and stays down: a turn with no label, a resume made outside niwa, whose
sender the activity read can't name, an ambiguous claim, a transcript that
can't be read or doesn't reach back to the note, and a ledger that can't be
read. The next turn a person types settles it.

A restart changes none of this: the note is a file with a time, tied to no
boot. A changed id doesn't either. The note is looked up under the id niwa's
records hold, and the turns and the ledger are read under the id the session
runs under now (Decision 7). Queued work is asked about only after the note's row.

**The note is written twice.** `niwa stop` writes it before the stop, so a
command that dies half way still leaves one, and again after the process has gone, the same note with a new time. A
person's queued prompt can be taken up while the
process is ending. It is a person's turn, so the release rule alone would let
it through; the second time is later than any turn the ended process could
write. If the second write fails, the command fails, says the session is down
and says to run it again, which writes a note for a session already down. If
the process hasn't gone when the wait ends, the command fails as it does now,
and the first note stands. In either failure a person's turn taken up while
the process was ending can still release the stop, which is why the command
doesn't report success.

*Alternative: only the second write.* Rejected: a command killed between the
stop and the write would leave a stop nobody made.

*Alternative: ignore turns within some seconds of the note.* Rejected: how
long a process takes to end isn't bounded, and a person who types right after
a stop means it.

**A session that is already down gets a note.** For a listed session with no
process, `niwa stop` writes its note, naming no cut calls, before it reports
success, and fails when it can't. That covers both ways the command returns
early today: the job already recorded as stopped, which is what the
observer's own stop with a refused or owed wake leaves, and no live process.
The new note replaces the one that was there.

**When an act holds the lock.** `niwa stop` tries the lock once, as today. It
fails with `concurrency`, exits non-zero, and says that the session isn't
stopped, that niwa is acting on it, and to run the command again when the act
is over. An act ends by itself, since each of its waits has a bound. Run
again, `niwa stop` stops the session the act woke, or notes the one it left
down, and no later pass wakes it. *Alternative: wait for the lock.* Rejected:
it would hold a person at the terminal for as long as the act takes, with
nothing stopped.

**What it can't hold.** niwa doesn't control the runner or a person. Either
can start the session, by attaching to it, resuming it or sending it a
message. niwa doesn't stop it again. The note stands until a deliberate wake,
so when that session goes down niwa leaves it down.

**Why three other stops stay open.** Everything else niwa can't tell stays
down, so each of these needs its reason.

- *A process killed with a signal comes back.* A session whose process died
  has to come back, and killing one is how that is checked. The runner's
  records give a settle word and a time, and no signal or sender, so nothing
  tells a person's kill from a crash. Leaving killed processes down would
  leave every crash down.
- *The runner's own stop on a session already down may not hold.* There is no
  process to end, so the runner has nothing to settle, and what its listing
  shows afterwards hasn't been captured. If it shows `stopped`, the listing
  check in Decision 10 keeps the session down. If nothing is recorded, the
  session looks like any other crashed or retired one, and leaving it down
  would leave all of those down.
- *The runner's own stop while the observer is stopping the same session may
  not hold.* The settle's time tells the two apart when somebody's stop
  settled first. When they overlap there is one settle for both, and the
  runner has no lock niwa could take to keep them apart. Leaving down every
  session the observer had stopped would mean no stalled session came back.

## Decision Outcome

The observer's pass gains one step after classing. For each listed session
whose raw reading is a stopped or stalled one, it gathers the facts,
computes a cause, runs the PRD's decision table (its R5, in that order, with
the cause rows of its R6), and writes a decision line when the decision, the
reason or the reset time on the line changed. The cause asks first whether
somebody may have made the stop. Where the table gives `act` and the marker
lists bring-backs, the pass starts `BringBack` off the loop and writes the
outcome when it returns. Everything that changes a session goes through
retask's core, under the instance lock, with the whole table run again
before a stall's stop and before every wake. The readings are structured,
the functions are pure, and the two things this design doesn't own arrive
through two seams: the holder through `Config.Holder`, the handoff record
through a fact that is absent until something writes it.

## Solution Architecture

### Overview

```
pass
 ├─ classify (existing) ── raw reading ─┬─ DecidedClass: dialog work,
 │                                      │  alerts, idle path (unchanged)
 │                                      └─ this design
 ├─ CurrentID ── move marker and store entry when the id changed
 ├─ gather facts ── sources, settle, queued count, stop note, over mark,
 │                  wake record, SessionFacts, store, Holder
 ├─ cause(reading, facts, state)  pure; somebody's stop first
 ├─ decide(cause, facts, now)     pure, the ordered table
 ├─ write decision line on change
 └─ act ── BringBack (off the loop) ── retask core
                                        ├─ instance lock, one try
                                        ├─ whole table again, then stop
                                        └─ whole table again, then wake
```

### The cause table

Checked in this order; the first that applies is the cause. The numbers are
the PRD's (its R6). The first six rows are the ones that could hide
somebody's own stop, and no row that brings a session back comes before
them.

| # | Evidence | Cause | Brought back |
|---|----------|-------|--------------|
| 1 | Stop note with `StoppedOnPurpose()` true that no deliberate wake came after (Decision 11) | `stopped-on-purpose` | never; `cant-tell` (`release-unknown`) when what came after can't be told |
| 2 | Stop note present and unreadable | `cause-unknown` (`stop-note-unreadable`) | never (`cant-tell`) |
| 3 | No live process, and a stop note naming a retask caller, written after the last turn, with no bring-back in the store that the stop belongs to | `retask-stopped` | never |
| 4 | A handoff record names the stop (no reader in this build) | `handover` | never |
| 5 | No live process, and the settle doesn't rule somebody out (Decision 10), unless the stop is a bring-back's own confirmed one | `cause-unknown` (`stop-not-ruled-out`) | never (`cant-tell`) |
| 6 | Can't-tell class | `cause-unknown` | never (`cant-tell`) |
| 7 | Full context (no detector in this build) | `context-full` | never |
| 8 | A stall, its process gone since or not, with a person's answer owed (Decision 1) | `stalled-on-person` | never |
| 9 | No live process and no error line, with a person's answer owed | `waiting-on-person` | never |
| 10 | Whether an answer is owed can't be told, or the transcript's last turn can't be read | `cause-unknown` | never (`cant-tell`) |
| 11 | Usage limit (`rate-limit-line`, `idle-rate-limit-line`, or any death or retirement whose last turn is that error), `limitResets` readable | `usage-limit` | at reset time plus 2 minutes |
| 12 | The same, `limitResets` not readable | `reset-unknown` | never (`cant-tell`) |
| 13 | Failed request, by the same three routes, `errorKind` `server_error` | `request-failed` | 5, 15, then 45 minutes after first seen |
| 14 | Failed request, `errorKind` `authentication_failed` or `invalid_request` | `needs-person` | never |
| 15 | Failed request, no `errorKind` or one niwa doesn't know | `cause-unknown` | never (`cant-tell`) |
| 16 | `stopped-by-reboot`, last live class working | `host-restarted` | at the first pass |
| 17 | `stopped-by-reboot`, no last live class, or a can't-tell one | `cause-unknown` | never (`cant-tell`) |
| 18 | `stopped-by-reboot` with its turn ended and nobody asked; or retired by the runner while idle | `idle-retired` | when the queued count is above 0 |
| 19 | Process died, any other reason | `process-died` | at the second pass that sees it |
| 20 | Anything else | `cause-unknown` | never (`cant-tell`) |

Rows 11 to 15 come before the deaths and the retirement, so a session that
stalled and then crashed, was retired or went down with the host waits for
what its stall was waiting for. The evidence is the transcript's last turn,
which `Sources` carries for a session with no process too. A session stopped
on a dropped connection is can't tell to main's reader and is row 6's.

A stop note with no `by`, a `niwa stop` note a deliberate wake came after, and
a retask's note older than the last turn match none of rows 1 to 3 and fall
through to the rest, row 5 included.

A session the runner lists more than once is `cause-unknown`, as row 6's are,
whatever each of its listings would give alone. niwa can't tell which listing
is the session, or whether it runs. It's checked right after row 2, so
somebody's own recorded stop still names itself.

Rows 4 and 7 have no evidence this build can read: `handover` waits on the
handoff record and `context-full` on a captured sample of the runner's
field. Each is one row and one fact added by the work that supplies it.
Until then a handover made with the runner's own stop is row 5's, and both
stops are left alone.

The table above gives the cause. The decision made from it, with every
hold and limit, is the PRD's ordered decision table, which
`decideBringBack` implements row for row. The holder is read only for a
session every earlier row has passed: the pass runs the table with the holder
unreadable, and when that is the row it stops on, reads the holder, and for a
stalled session whether a terminal is attached, and runs the table again.

### Components

- **`internal/observe/decide.go`, `internal/clidoc`,
  `docs/guides/session-watcher.md`.** The cause, decision and reason words
  this design adds, the class table the guide renders from the code, and the
  tests that hold the two together. These change with the first step that
  writes a line, or that step's own tests fail.
- **`internal/observe/cause.go` (new).** `StopFacts`, `Cause`, and
  `causeOf(reading, stop, state) Cause`, where `reading` is the raw
  `Reading` with its `Sources` (class, reason, settle, listing state,
  `errorKind`, `limitResets`, `limitType`, `errorAt`), the daemon job's
  record beside it and the pass's clock, `stop` is
  `StopFacts`, and `state` is the store entry (first seen, last live class,
  a bring-back's confirmed stop). Pure.
- **`internal/observe/bringback.go` (new).** `decideBringBack(cause,
  session, stop, holder, attached, state, host, armed, now) Decision`, where
  `session` is the existing `SessionFacts` (mode, wait record, last
  person activity) and `attached` is the second `Holder` answer, for a
  terminal (Decision 6). It is the PRD's ordered table and the wait
  arithmetic. Pure. `Recheck`, exported, wraps it for the act (below).
- **`internal/observe/actor.go`.** The act queue takes a bring-back as well
  as a dialog act, on the one goroutine it has, so acts stay one at a time on
  a host. Settling an undelivered act and reading a lost one at start check
  the act's kind, and make no pending wake for a bring-back. A delivered
  bring-back is looked up in the delivery ledger as a dialog act is, and a
  missing entry disarms the host the same way. Finishing an owed dialog wake
  drops it when the stop note stands.
- **`internal/observe/sources/daemonlog.go`.** The end since the job's last
  claim that a later retirement or crash doesn't rule out (a kill, an unknown
  settle, or `done` with no retirement before it), and the time of the last
  settle. Those and the claim time, which the reader has already, stay in the
  daemon job's record, which `causeOf` reads next to `Sources`.
- **`internal/observe/sources/jobstate.go`.** The job record reader
  gains the queued count, from the same one read that gives the open question
  and the block record. The pass makes that read for a session with no process
  too, and hands the record to `causeOf` next to the reading, so the count is
  as old as the cause it is judged with. An act's re-check makes the read
  again and takes nothing from the pass's.
- **`internal/observe/unstick_store.go`.** `UnstickState` gains a
  `BringBack` part: the first-seen time, the cause, the last live class and
  its time, the per-cause attempts, the undelivered tries, the reason of the
  last one, whether the alert that niwa stopped trying was accepted, the reset
  time, the last decision, a bring-back's confirmed stop, when its last bring-back
  started, and when it first saw the wake pass's record as it stands. Beside
  `InFlight` it gains the act's kind, and a confirmed stop is kept with its
  note's time. Schema word unchanged; missing fields read as zero. An older
  niwa ignores the part and drops it on its next write, which loses the
  confirmed stop and leaves that session down.
- **The alert code.** One alert for `attempts-used` and `gave-up`, with a text
  of its own, sent in the pass's send step under its time budget. Its mark is
  cleared where a pass sees the session live and not stalled.
- **`internal/observe/armed.go`.** `Armed` gains the list of armed acts
  and a `Covers(act)` method; `Arm` takes whether the holder read is wired.
- **`internal/removal`.** `ReadMark`'s answer tells a mark or ledger that
  couldn't be read from an absent one. Its other callers keep reading both
  as no mark.
- **`internal/cli/retask.go`.** The `DiedMidTurn` admission, and the stop
  note check for the callers that act by themselves, before a stop and before
  the wake.
- **`internal/cli/stop_standing.go` (new).** The shared check: the note, the
  activity read's turns and the ledger in, one of four answers out. The core,
  `StopFacts` and the wake pass's holds call it, and it replaces the wake
  pass's own read of the note.
- **`internal/cli/resume.go`.** Removes the stop note once the session is
  running.
- **`internal/cli/stop.go`.** The note's second write, the note for a listed
  session with no process, and the text of a refusal while an act holds the
  lock. A forced `niwa reset` ends its instance's sessions through the same
  function with the lock already held, so its note gets the second write too.
- **`internal/observe/watcher.go`.** The pass step, `Config.BringBack`,
  `Config.Holder`, `Config.Attached`, `Config.CurrentID`, `Config.StopFacts`
  and `Config.BringBackFacts`.
- **`internal/observe/capture.go` (new).** Capture and the fixture
  format.
- **`internal/cli/observe_bringback.go` (new).** Wires the Config functions:
  retask's core and the work-in-flight read for `BringBack`, the launch record
  and the runner's job entry (`removalpass.ObservedRunningID`) for `CurrentID`,
  the stop note, over mark and wake record readers for `StopFacts`, the wake
  pass's attached-terminal check for
  `Attached`. `Holder` is left nil. `BringBackFacts` reads a stop's session
  facts and applies the PRD's 30-minute rule for a long transcript (its R5);
  the dialog table keeps `Facts`, without the rule. For the pass's decisions
  about stops, `BringBackFacts` and `StopFacts` reuse what they read of a
  transcript that hasn't changed since. An act's reads never do.
- **`internal/watch/scheduler`.** The job field on `Spec`, the oneshot
  unit shapes, the host-keyed record.
- **`internal/cli/observe.go`.** `at-login`, `ensure`, `capture`, and
  the arm command's new text before its code.

### Key Interfaces

```go
// StopFacts is what the CLI layer reads for one session, as values.
type StopFacts struct {
    StopNote   NoteFact   // none | person | release-unknown | retask(kind, written at) | stale | unreadable
    Over       OverFact   // not-over | over | unreadable
    WakeRecord WakeFact   // none | claimed | held(reason) | settled | unreadable
}

type Holder int // HolderUnreadable (zero value), HolderNone, HolderHeld

type BringBackRequest struct {
    Marker  Marker
    Cause   Cause
    Message string
    Armed   func() bool // the marker read again, with Covers
    Actor   Actor       // who the ledger entry names
    // Recheck lists the session, reads its settle, transcript end, job
    // record and stop facts again, classes it again and runs the whole
    // table. The act runs beside the pass, so the closure holds a copy,
    // taken when the act starts, of what classing needs from the pass (the
    // last reading, the transcript size, the store entry and the host's
    // acts) and touches nothing the pass owns. A session no longer stopped
    // or stalled, or due for another cause, is leave cause-changed. It
    // leaves this act out of the counts, so a session's sixth wake and a
    // host's twelfth act aren't refused by themselves. afterStop says retask has just
    // stopped the session for this act, so the cause is the stall's unless
    // the settle is dated before retask's note; every row still runs.
    Recheck func(afterStop bool) Decision
}

type BringBackResult struct {
    Outcome string    // delivered, or retask's reason word
    Refused *Decision // what a check under the lock gave instead of act
    Sent    bool      // the wake was sent, confirmed or not: an attempt
    Stopped time.Time // when retask confirmed the observer's stop, if it did
    NoteAt  time.Time // the time of the note written for that stop
    NewID   string    // set when the session now runs under another id
    Answers []string  // the workspace's answers, for the decision line
    // Question, Command and Detail as UnstickResult has them, when a
    // workspace command is what refused the act.
    Question, Command, Detail string
}

// CurrentIDs is the id the runner has a session under and the one niwa's
// records name. Certain says both were read and tied to each other.
type CurrentIDs struct {
    Running, Recorded string
    Certain           bool
}

// On observe.Config:
StopFacts func(Marker) StopFacts              // a fact it can't read is that fact's unreadable
Holder    func(Marker) Holder                 // nil means unreadable
Attached  func(Marker) Holder                 // a terminal on a stalled, running session; nil means unreadable
CurrentID func(Marker) CurrentIDs             // one that isn't certain moves nothing
BringBack func(context.Context, BringBackRequest) BringBackResult
```

`OverFact` is built from `removal.ReadMark`: a valid mark is over; none
and voided are not over; a mark or ledger entry that is present and fails
its read is unreadable, by the typed answer `ReadMark` gains. `NoteFact` is
built with the stop note's own reader, `StoppedOnPurpose()` and the shared
check of Decision 11; a retask's note is compared with the transcript's last
turn.

`BringBack`, in the CLI layer, hangs its checks on the two hooks retask's
core already gives the observer, both of which run while the core holds the
instance lock:

- `PreStop`, after the core has classified the session and before any stop.
  The core calls it for a stopped session as well.
- `PreDeliver`, after the core's last re-read and before the ledger entry
  and the wake.

At each it runs the dialog work's two checks (still armed, now also
`Covers`; authority), the workspace's mode command, the request's `Recheck`,
and for a session admitted by `DiedMidTurn` the process and tree reads
again. At `PreStop` for a live session it also makes the work-in-flight
read and reads whether a terminal is attached. Any answer but `act` for the
same cause stops there. Nothing is decided from what the pass read before the
lock was taken: the listing and the daemon log are read again, and the session
facts come from the bring-back's own read (`BringBackFacts`, not the dialog
act's, which would refuse every long transcript) with no transcript result
kept from an earlier pass. `Recheck` is the
pass's own closure, so the store stays with the pass and the CLI layer never
calls the unexported table. When the result names a new id, the pass moves
the marker and the store entry as Decision 7 describes.

The result's outcome words are retask's own, from the
closed list `internal/clidoc` holds. A decision line with a non-delivered
outcome carries that word as its reason, so `transcript-dir-gone`,
`hooks-missing`, `dir-not-trusted`, `options-drift`, `policy-tightened`,
`copy-started`, `wake-unconfirmed` and `concurrency` all appear in the
observer's record as they would on a person's terminal. `open-elsewhere` is the
one that doesn't: the observer records it as `leave` `held-elsewhere`, for a
dialog act too.

### Data Flow

A stalled session on a usage limit, on a host armed for bring-backs with
a holder read wired:

1. The pass classes it as stopped by a usage limit with reason
   `idle-rate-limit-line` and carries `limitResets` in its sources. First
   seen is stored.
2. `causeOf` gives `usage-limit`. `decideBringBack` gives `leave`
   `before-reset`; one line is written.
3. Each pass reads the last line again. A newer error line moves the
   reset time and writes a line. A turn that ended normally ends the
   stall, and no more lines are written.
4. At reset plus 2 minutes the table reaches the holder row, the holder
   says not held and no terminal is attached, and the decision is `act`. The
   pass writes `InFlight` and starts `BringBack`.
5. `BringBack` calls retask's core. The core takes the instance lock and
   classifies the session. At `PreStop` the whole table runs again, the
   attached check included, and the work-in-flight read says none. The core writes its stop note, stops the
   session and waits for it to settle. At `PreDeliver` the whole table runs
   once more, and the core wakes the session with the fixed message and
   confirms it running.
6. The pass receives `delivered`, appends to `Wakes`, counts one
   attempt, clears `InFlight`, and writes the `act` line.

If the wake is refused at step 5 after the stop was confirmed, the session
is left stopped with a note whose `by` is `observe`, and the pass stores the
confirmed stop. The next pass classes the session as stopped by a usage
limit with a `killed` settle. The stop note rows and the settle row all
pass, because the note is the bring-back's own and the store confirms it,
and the cause is `usage-limit` again, now waiting out `retry-wait`. The
dialog work's pending wake is never made for it.

If a coordinator had stopped the session with the runner's own stop at any
time before step 5, there is no note, the settle is `killed`, and the cause
is `cause-unknown` with `stop-not-ruled-out` at every pass from then on, the
reset time or not.

A session stalled on a failed request follows the same steps with the
error kind in place of the reset time: `backing-off` until 5 minutes
after first seen, then `act`, and 15 and 45 minutes for the second and
third attempts if it stalls again with no turn ended.

## Implementation Approach

Each phase names what it takes from main and builds only the rest.

### Phase 1: One `niwa stop` keeps a session down

On main: the stop note, `StoppedOnPurpose()`, the activity read, the ledger,
retask's core and its instance lock, the dialog work's owed wake, the wake
pass's hold. Builds: the shared check and its calls in the core, the wake
pass and the owed wake; the note's second write; its removal by `niwa
resume`; the note for a session
already down; the refusal text; and the words these write, in `decide.go`,
`clidoc` and the guide's rendered table. It needs nothing from a later phase and
is worth having without them.

### Phase 2: Cause readings and the decision, recording only

On main: the classes with their stall and restart reasons, the error fields
in `sources`, the settle, the decision line kind, the store,
`SessionFacts`, and phase 1's check. Builds: the rest of the new words in
`decide.go`, `clidoc` and the guide's rendered table, which come first because
the package's own tests compare them; the queued count; `StopFacts` and
its wiring to the stop note, over mark and wake record readers; the typed
unreadable answer from `ReadMark`; `causeOf`, `decideBringBack`, the store
fields, the pass step, and the `Config.Holder` seam with a test stand-in. With no `BringBack` wired, every
`act` is written as `would-act`; with no holder wired, a session that passes
every other row is written `cant-tell` `holder-unreadable`. The benchmark for
the PRD's 50 millisecond bound on deciding is written here. After this phase
a host's record names the cause of every stop.

### Phase 3: Recorded stops

On main: nothing. Builds: `niwa observe capture`, the fixture format, the
replay test and the first fixtures.

### Phase 4: Following an id

On main: `resumedRunningID`, `sessiontranscript.Find`, the re-key on a new
id. Builds: `Config.CurrentID`, the marker and store move, the
`previous_session` field, and the job record of a session the runner continued.
In a step of its own, and before phase 5 adds any act, the activity read behind
the 30-minute rule takes the latest of a transcript's first dated times and the
dialog table uses the rule too.

### Phase 5: Acting

On main: `Config.Unstick` and its wiring, retask's core with the
`observe` caller and its hooks before the stop and before the wake, the
limits, the host file, the in-flight mark, the instance lock. Builds:
`Config.BringBack` and its wiring, `Config.Attached`, `Recheck`, the
`DiedMidTurn` admission, the three-answer read of work in flight, the act kind
in the store and the restart read that never finishes a bring-back by the
dialog path, the armed-acts list, arming's refusal and its text, the waits and
give-up, the one alert when the tries end, the outcome lines. Every test runs
in a temporary home against the fake runner,
with stand-ins for the caller check, the code prompt and the holder read;
none resumes, wakes or stops a real session, and none arms a host. After
this phase a host with a holder read and a fresh arming brings sessions
back.

### Phase 6: Start at login

On main: the scheduler's drivers, records, proof and removal for the
watch job, and the restart check. Builds: the job field, the oneshot unit
shapes, `niwa observe ensure`, `niwa observe at-login`, the guide section.

## Security Considerations

**What an act can do.** A bring-back puts one fixed-text turn into a
session that was dispatched in auto mode and wakes it in place with the
options in its launch record. It can't widen anything: drifted options and a
tightened policy both refuse, and no instance is restored. The message
carries a cause word from a closed set. Retask's notice before it is the one
part that comes from the session: it names the calls that were cut and shows
their inputs, as the transcript has them. Something that rewrote the
transcript could put text there. Retask already escapes it, fences it, caps
its length and labels it as the session's own record, and that is unchanged.

**Untrusted input.** The transcript, the job record, the stop note, the over
mark and the wake record are all files a session's own process, or anything
running as the user, can write. They are read as structured fields with
bounded sizes. None of their text reaches a line, and none reaches the turn
except the cut calls above. A session that writes its own usage-limit line
can make itself due at once or delay itself by up to 8 days on the
observer's clock, and no more; the attempt limits bound how often. A session
that forges an error line as its last turn while idle can get itself stopped
and woken once per attempt, which it could do to itself anyway. A forged
stop note saying `niwa stop` can keep a session stopped. Removing a person's
stop note doesn't bring the session back when there was a process to stop:
`niwa stop` goes through the runner's own stop, so the settle is `killed`
and the cause is `cause-unknown`. An error line written into the transcript
of a session settled `killed` changes nothing either, since the settle is
asked before the line. Two cases rest on less. For a session that was
already down when `niwa stop` ran, the note is the only record: removing it, or adding a turn
to the transcript labelled as a person's, releases the session. And for a
crashed or retired session an error line does change the cause and the wait,
within the same 8 days and attempt limits. The daemon log is a file of the
user's too: something that can rewrite it could make a kill read as a crash.
These files, the stop notes among them, are writable by the user's own
processes, and this design doesn't guard against one that forges or removes
them. A forged
over mark doesn't count, because the ledger doesn't vouch for it. The limit
type is mapped to three words before it is written.

**Who can turn acting on.** `niwa observe arm`, run by a person, after
the accuracy check. An older marker doesn't cover bring-backs, no upgrade
widens one, and arming refuses to cover them until the holder read exists.
The arm command refuses a caller inside an agent session, and that check is the
dialog work's, unchanged. It is not a boundary against a process that
writes files as the user: such a process can write a marker or edit the
counts. The guide on ephemeral session instances already lists
`~/.niwa/` among the places to deny an agent writes to, and that sandbox
rule is what makes arming and the limits hold against a session.

**The holder rule fails closed.** With no holder read, nothing acts.

**Loops.** Three attempts per cause until a turn ends normally, unconfirmed
wakes included, six wakes a session a day, twelve acts a host an hour, a
30-minute wait after an undelivered try other than a `concurrency` refusal,
and give-up after three, which a refusal because another program has the
session open doesn't count toward. When the attempt limit or the give-up ends
the tries, a person is told once. A bring-back's turn is ledgered as niwa's, so it
never reads as a person's activity and can't reset the wake pass's limit.

**Start at login.** The login item runs the user's own niwa as the user,
with a fixed argument list and the captured environment the scheduler
already validates. It is installed only by `niwa observe at-login on`, which
refuses a caller inside an agent session. The command it runs starts the
observer and nothing else; an observer that starts at login acts only if the
host is armed.

**Recorded stops.** Capture writes a fixed list of fields, each a number,
a time, a boolean or a word from a closed set, and replaces ids, so a
fixture committed to a public repository carries no session content, no
path and no name. A test feeds capture a session whose every string
field holds a marker and checks the fixture for it.

**Work in flight.** A stalled session with anything of its own running
isn't stopped, and neither is one whose record doesn't say (Decision 2).

**Residual risk.** A session brought back after it was cut off mid-step may
repeat a step it had already taken: a push, a release, a comment, a call to
an outside service. The wake tells it to check first and to stop when it
can't tell, and names the calls that were cut. A model can ignore that, so
it lowers the risk and doesn't remove it. It is the same risk as a person
running `niwa retask` on the session, taken here with nobody watching, which
is why the person who arms the host reads it before they type the code. The
holder read that the main safety rule rests on is designed in
DESIGN-niwa-held-sessions and isn't built yet. That design's own security
section names the ways a held session can still read as not held. Three stops
can still be missed, and all are listed under the PRD's Known Limitations: a process killed with a signal looks like
a crash, and the runner's own stop on a session already down, a bring-back's
own stop included, may record nothing. The third is the runner's own stop
while the observer is stopping the same session, which looks like the
observer's. Decision 11 gives the reason each stays open. `niwa stop` is
recorded in the first two, and is refused in the third because the act holds
the instance lock.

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
- A stop niwa can see somebody made, or can't rule out as somebody's, is never
  undone, whatever had stalled the session. Decision 11 names the three stops
  that leave nothing to read.
- One `niwa stop` keeps a session down on every path niwa wakes sessions by,
  the dialog work, the wake pass and `niwa watch` included.
- A hand-resumed session stays watched.

### Negative

- A session `niwa stop` stopped and a coordinator then starts with a message,
  not through niwa, stays held: niwa won't bring it back or wake it until
  somebody types in it or uses `niwa retask` or `niwa resume`.
- Three stops may not hold: a process killed with a signal, the runner's own
  stop on a session already down, and the runner's own stop while the observer
  is stopping the same session (Decision 11).
- No host brings a session back until the holder read exists.
- A session the runner killed by itself after a limit stays down, because
  nothing tells that kill from somebody's stop.
- A session the runner no longer lists, or one stopped by a dropped
  connection, stays down.
- A session cut off mid-step can repeat what it was doing.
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

- Recording works without the holder read, so a host's record builds
  toward the accuracy check meanwhile, and shows how many sessions the
  settle rule leaves down.
- `niwa observe arm` says, before the code, what it arms, what can repeat, the
  three stops that may not hold, and that `niwa stop` is the way to keep a session down.
- Every fact, the over mark included, is read again under the lock before a
  stop and before a wake.
- The `concurrency` refusal names the lock, and the command can be run
  again.
