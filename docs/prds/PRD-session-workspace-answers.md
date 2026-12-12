---
schema: prd/v1
status: Draft
problem: |
  niwa's session watcher decides alone whether a dispatched auto session
  standing on a permission prompt or a question dialog is left standing or got
  moving, from records only niwa keeps: the session's mode, its wait record and
  when a person last typed in it. A workspace whose own tools know more, such
  as a workflow engine holding a question the session has open to a person,
  has no way to tell niwa, and the questions niwa asks before it acts aren't
  written down anywhere a tool author could build against.
goals: |
  A workspace owner points any of niwa's three questions about a session at a
  command in the workspace's configuration and sees the watcher's decisions
  follow its answers. With nothing configured the watcher behaves exactly as it
  does today. A command that fails, hangs or can't decide only ever leaves a
  session alone, and a tool author can write a working command from the written
  contract without reading niwa's code.
upstream: docs/briefs/BRIEF-session-workspace-answers.md
---

# PRD: session-workspace-answers

## Status

Draft

## Problem Statement

Before niwa's session watcher gets a stuck dispatched session moving, it asks
itself three things about that session: is it in auto mode, should the dialog
it stands on be left standing, and if it was left standing for a reason, has
that reason gone? It answers each from its own records: the mode `niwa mode
set` recorded, the wait record `niwa wait set` wrote, and the last time a
person typed in the session. The answers feed one decision table, and on an
armed host an `act` there runs `niwa retask` as the `observe` caller after
niwa's authority check allows it.

That works while niwa is the only thing that knows about the session. A
workspace that also runs a workflow engine can hold a session's open question
to a person, or a person's choice of mode, in the engine's own store. niwa
can't see either one. It can dismiss a question dialog the engine is waiting on
a person to answer, or leave a session standing long after the engine knows the
wait is over. The only workaround today is for someone to copy the engine's
state into niwa's wait records by hand each time it changes.

Two things make this more than a config key. The questions are implicit: they
live in niwa's decision code, so a tool author has to read that code to learn
what is asked, when, and what an answer may say. And the watcher acts with
nobody watching, so an outside answer that is slow, wrong or missing must never
push a session forward that niwa alone would have left standing, and must never
approve or answer a dialog for anyone.

## Goals

- A workspace owner who runs their own tools beside niwa can point any of
  niwa's questions about a session at a command those tools provide, and see
  the watcher's decisions follow the command's answers, with the record naming
  the command and its reason.
- A workspace owner who configures nothing sees no change.
- A broken command, whatever the way it breaks, leaves sessions alone and says
  so in the record.
- A tool author can implement an answering command from the written contract
  alone and see niwa accept it.

## User Stories

- As a workspace owner running a workflow engine beside niwa, I want the
  watcher to ask the engine whether a session's question dialog is one the
  engine is waiting on a person to answer, so that the watcher stops dismissing
  dialogs the engine needs a person for, and gets the session moving once the
  engine says the wait is over.
- As a tool author asked to make my tool answer niwa, I want a written
  contract naming each question, what niwa sends, what it accepts back and how
  long it waits, so that I can write the command without reading niwa's code
  and see niwa accept it in a test workspace.
- As a reviewer about to turn the setting on in a workspace other people
  share, I want to break the command (an error exit, a hang, an "I can't
  decide") and see the session left alone each time with the failure named, so
  that I know a broken command can't strand or push anyone's session.
- As a workspace owner who never configures this, I want upgrading niwa to
  leave the watcher's decisions exactly as they were, so that I don't have to
  learn a feature I don't use.

## Requirements

### Functional

**R1. Three named questions.** niwa asks three questions about a dispatched
session that a pass classes as standing on a permission prompt or a question
dialog, and gives each a fixed name used in configuration, in requests and in
the record:

- `mode`: is the session in auto or interactive mode?
- `leave-standing`: should the dialog it stands on be left standing, and if
  so, for what reason?
- `reason-gone`: a reason a command gave for leaving this dialog standing is
  recorded; has that reason gone?

**R2. niwa's own answers.** niwa answers each question itself, as it does
today: `mode` from the mode the session's facts record (a session with no
recorded mode reads interactive); `leave-standing` from the wait record (left
standing, reason `held`, when the session holds a wait record and stands on a
question dialog, or on a permission prompt with a question among its pending
calls); and, for the wait record's reason, `reason-gone` is the wait record
being cleared.

**R3. Nothing configured means no change.** With no question pointed at a
command, every decision line, reason word, timing, limit and act is what niwa
produces today, and niwa starts no process for any question.

**R4. Pointing a question at a command.** A workspace's configuration can
point each of the three questions, independently, at a command, with its own
time limit. A workspace may configure one, two or all three.

**R5. A command can only hold a session back or retire its own reason.** A
command's answer is added to niwa's own; it never replaces it:

- For `mode`, an answer of `interactive` leaves the session alone as
  interactive mode does today. An answer of `auto` changes nothing: niwa's own
  recorded mode still decides.
- For `leave-standing`, an answer of `leave` with a reason leaves the dialog
  standing. An answer that the dialog may go changes nothing: niwa's own wait
  record still decides.
- For `reason-gone`, an answer that the reason has gone retires only a reason
  that a command gave. niwa's own wait record goes only when it is cleared.

No answer approves, denies or answers a dialog, and niwa passes nothing a
command returns into the session.

**R6. A leave answer covers the dialog it was asked about.** A `leave-standing`
answer of `leave` applies to the one dialog the session stood on when niwa
asked. When the session later stands on a different dialog (for example, a
permission prompt after its question dialog went), niwa asks about that dialog
afresh and records no carry-over. Two dialogs of the same kind are different
dialogs when they wait on different calls, even when no pass saw the session
off a dialog between them.

**R7. Recorded reasons and their retirement.** When a dialog is left standing
because a command answered `leave`, niwa records the command's reason with the
session's kept state, and the record survives an observer restart. On each
later pass that finds the session on the same dialog, niwa asks `reason-gone`
about that reason. When the answer is that the reason has gone, niwa drops it
and the same pass carries on through the rest of the decision table, so a
session with nothing else holding it is got moving on that pass. When
`reason-gone` isn't pointed at a command, niwa's own answer for a command's
reason is to ask `leave-standing` again: the reason has gone when the command
no longer answers `leave`.

**R8. Anything a command can't settle leaves the session alone.** A command
that exits non-zero, runs past its time limit, can't be started, prints an
answer niwa can't read, prints more than niwa accepts, answers for a session or
dialog other than the one asked about, or answers that it can't decide, is read
as "leave the session alone" for that pass. The same holds when the
workspace's configuration can't be read. niwa counts no attempt for it, decides
again on the next pass, and never reads such a failure as a reason having gone.

**R9. One decision path.** niwa asks a command only for a session its own
rows would otherwise get moving (an `act` or `would-act` with reason
`nobody-there`); a session niwa already leaves standing for its own reason
costs no command run. The answers feed the watcher's existing decision
table and its existing act path; they add no second place where a session is
decided. Every check that stands between a decision and an act today still
runs, in the same order, whatever a command answered: the unreadable-fact rows,
the attempt, daily and host limits, the person-activity window, the dialog
wait, the armed-host gate and niwa's authority check for the point
`observe-unstick`. Where the act path reads a session's facts again before it
stops the session and again before it wakes it, it asks the configured
questions again too, and a hold or a failure there refuses the act as an
unreadable fact does today.

**R10. The record names the command.** A decision line for a session left
standing because of a command's answer, or because of a command's failure,
names the question, the command as configured, and either the command's reason
or which failure happened (failed, timed out, unreadable answer, can't decide).
New reason words are listed in the session-watcher guide's reason table beside
today's.

**R11. A written contract.** niwa's documentation carries a contract for the
three questions that a tool author can implement from alone: the questions'
names, when each is asked, what niwa sends with each, the answers each accepts
and what each means, how a command signals that it can't decide, the time
limits, what counts as a failure, and the version of the contract a request
carries.

**R12. Only the workspace's configuration points a question at a command.**
An installed plugin can't declare an answering command. The setting lives
beside the workspace's other session commands and carries the trust level of a
command the workspace configuration installs.

### Non-functional

**R13. Bounded time.** Each command run is bounded by its time limit: 5
seconds when none is set, and no more than 20 seconds when one is. One pass
spends at most 30 seconds running answer commands across every session; a
question that can't be asked before that budget runs out is read as a timed-out
answer under R8, and that session is asked first on the next pass. On timeout
niwa stops the whole command, not only its first process.

**R14. Bounded output.** niwa reads at most 64 KiB of a command's output and
quotes at most 200 bytes of a reason or failure text on a decision line, with
control characters and bidirectional overrides replaced, as the pre-removal
command's quoting does.

**R15. Stable across versions.** Every request carries a contract version. A
later niwa may add fields to a request or accept new answers; it never changes
what an existing answer means within the same version.

## Acceptance Criteria

- [ ] In a workspace with no answer configuration, a reviewer repeats the
  case the unstick work was built for (an auto worker whose task runs a
  command the runner flags, left with nobody there past the dialog wait on an
  armed host, as in PRD-session-unstick-dialog) and sees the worker
  got moving, the flagged command not run, and one attempt recorded, exactly
  as before this change.
- [ ] In the same workspace, the reviewer repeats it with an interactive
  session, with a session they typed in just before leaving, and with an auto
  session holding a wait record for the question it asks, and sees each dialog
  left standing with reason `interactive`, `person-active` and `held`
  respectively, as before this change.
- [ ] With no answer configuration, niwa starts no process for any question
  during a pass (checked by the process listing or a test seam that counts
  command starts).
- [ ] A reviewer points `leave-standing` at a command that answers `leave`,
  with a reason, for question dialogs and lets permission prompts go. An auto
  session's question dialog, past the dialog wait, is left standing, and its
  decision line names the question, the command and the reason.
- [ ] After that question dialog goes, the same session stands on a
  permission prompt; past the dialog wait it is got moving, and its decision
  line carries no reason from the earlier dialog.
- [ ] The reviewer makes the command exit non-zero, then hang past its time
  limit, then answer that it can't decide. Each time the question dialog is
  left standing, no attempt is counted, and the decision line names the
  question, the command and which of the three failures happened.
- [ ] A command that hangs is stopped at its time limit (5 seconds when none
  is set), and no process it started is still running afterwards.
- [ ] A command that prints an answer niwa can't read, or one for another
  session, leaves the dialog standing with the failure named.
- [ ] The reviewer points `reason-gone` at a command, has `leave-standing`
  leave a question dialog standing with a reason, then has `reason-gone`
  answer that the reason has gone; on the next pass the session is got moving
  (on an armed host) or `would-act` is recorded (on an unarmed one).
- [ ] With `reason-gone` not configured, a dialog left standing by a
  `leave-standing` command is got moving on the first pass after that command
  stops answering `leave`.
- [ ] A `mode` command answering `interactive` for a session niwa records as
  auto leaves its dialog standing with the command named; a `mode` command
  answering `auto` for a session niwa records as interactive leaves it standing
  with reason `interactive`, as before.
- [ ] A `reason-gone` command answering that the reason has gone, for a
  session left standing by its wait record, leaves it standing with reason
  `held` until the wait record is cleared.
- [ ] A command that answers `leave` at the act path's re-read just before the
  stop, or just before the wake, refuses the act; the session is not stopped
  (or not woken) and the decision line names the question and command.
- [ ] A session whose authority gives `observe-unstick` to its dispatcher or a
  person is refused `no-authority` whatever any command answered.
- [ ] A dialog left standing by a command, with the observer stopped and
  started again before the next pass, is still left standing for the same
  recorded reason after the restart.
- [ ] A reviewer who has not read niwa's code writes a trivial answering
  command (for example a short shell script) from the written contract alone,
  points a test workspace at it, and sees the decision line show the answer it
  gave.
- [ ] A Claude plugin installed in the workspace that ships its own answering
  command has no effect on any decision.
- [ ] A pass with more questions to ask than fit in the 30-second budget reads
  the ones past the budget as timed out, the pass ends within the budget plus
  the time its other reads take, and the next pass asks the skipped session
  first.
- [ ] A session niwa leaves standing for its own reason (`too-soon`,
  `person-active`, `interactive`, a limit) causes no command run.
- [ ] A time limit above 20 seconds is refused when the configuration loads,
  naming the setting.

## Out of Scope

- Building any of it in this scoping phase. Documents only.
- Making the mode a record a workflow engine keeps, and niwa reading it there.
  That work answers these questions through the contract; whether it may then
  have the final say on a session's mode is its own decision.
- Telling a person that a dialog was left standing. Alerting is separate work.
- A command answering, approving or denying a dialog, or making niwa do so.
- A command making niwa act where niwa alone would leave a session standing,
  other than by retiring a reason a command itself gave.
- Changing the authority check, the limits, the person-activity window, the
  dialog wait or the armed-host gate.
- Questions about sessions that aren't standing on a dialog: idle sessions,
  sessions stopped for other reasons, and sessions not started by
  `niwa dispatch`.
- Answering commands declared by installed plugins.

## Decisions and Trade-offs

**A command's answer is added to niwa's, never in place of it.** The
alternative was full replacement: pointing `mode` at a command would let the
command's `auto` override niwa's recorded `interactive`, and pointing
`leave-standing` at one would drop niwa's wait-record check. Replacement makes
"point a question at a command" read more literally, and a workflow engine that
owns a session's mode would want it. It was rejected because the standing rule
for this work is that a workspace command can only make niwa leave a session
alone or confirm that a reason has gone, and because replacement would let one
misconfigured command dismiss dialogs in interactive sessions across a whole
workspace. Adding answers keeps "no configuration means no change" true by
construction and keeps every failure on the safe side. Whether a workflow
engine may later have the final say on mode is left to that work, which can
widen this rule with its own decision.

**`reason-gone` retires only reasons a command gave.** Letting it retire
niwa's own wait record would let an outside command undo a record a person or
an agent set with `niwa wait set`. The wait record keeps its own way out,
`niwa wait clear`.

**A failure is a leave, not a can't-tell.** Today `cant-tell` means one of
niwa's own reads failed. A command failing is a workspace answer that didn't
arrive, and the standing rule says it reads as "leave the session alone". Both
leave the dialog standing and count no attempt; recording it as `leave` with a
failure-naming reason keeps `cant-tell` meaning what it means today.

**When `reason-gone` isn't configured, niwa re-asks `leave-standing`.** The
other default was "a command's reason never goes on its own", which would leave
a dialog standing for its whole life once any command said `leave`. Re-asking
gives a workspace that configures one command a working round trip.

**Plugins can't declare answers.** The watcher runs these commands on every
pass for every session on a dialog, possibly on a host that acts with nobody
watching. A workspace's configuration is reviewed as a unit by its owner and
already installs commands at that trust level; a plugin is pulled in by name
and its contents change with its releases. Since answers can only hold a
session back, a plugin's command couldn't push a session forward, but a slow or
broken one could hold every session in the workspace and spend each pass's
budget. Plugins can be revisited once there's a way to name and trust a
plugin's command per workspace.

**Time limits.** The pass runs every 120 seconds and handles sessions one
after another. A 5-second default suits a command that reads a local store; 20
seconds caps a slow one; a 30-second pass budget, the same as the pre-removal
command's per-step budget, keeps answer commands to a quarter of a pass even on
a host with many workspaces. Asking only when niwa would otherwise act keeps
the number of runs per pass to the few sessions actually about to move.

**Ask only at the point of acting.** The alternative was asking every question
of every session on a dialog on every pass, which would let the record show a
command's view even of sessions niwa leaves for its own reasons. Since a
command can only hold a session back, its answer can change nothing for a
session niwa already leaves, so the runs would cost time and buy nothing.

## Known Limitations

- A workflow engine can hold a session back but can't make niwa get moving a
  session niwa records as interactive or held by a wait record. A workspace
  that wants that has to keep niwa's own records in step.
- A command that answers `leave` for every dialog holds every session in the
  workspace until it is fixed. That is the price of failing safe; the decision
  lines name the command, so it shows the first time it matters.
- The questions are asked only of sessions the watcher already decides for:
  dispatched sessions standing on a dialog.
