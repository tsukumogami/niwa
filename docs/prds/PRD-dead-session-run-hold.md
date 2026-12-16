---
schema: prd/v1
status: In Progress
problem: |
  A workspace owner can't reclaim a finished worker's instance when the worker
  stopped partway through a koto workflow. niwa's before-removal gate asks koto
  whether a run under the instance still needs it, koto says yes for any run
  that never reached a terminal state, and nothing will ever finish that run,
  so every reap, cleanup and destroy keeps the instance indefinitely.
goals: |
  An instance whose session niwa has found ended, by the facts it already
  reads, is no longer kept only because a koto run under it never finished.
  The run stays readable in koto, a live or resumable session still keeps its
  instance, and a koto that can't be read still keeps it too.
absorbed:
  - docs/briefs/BRIEF-dead-session-run-hold.md
motivating_context: |
  koto#921 reports the defect from a drain on 2026-12-04. On 2026-12-14 five
  of eighteen finished workers were kept this way, and a planned change that
  stops coordinator teardowns from forcing removal will send every teardown
  through the same gate.
---

# PRD: dead-session-run-hold

## Status

In Progress

This PRD owns the requirements for letting an ended session's unfinished
koto run stop keeping its instance. It leaves every mechanism, including
the finding's name and form, to the downstream design.

Absorbed [BRIEF-dead-session-run-hold](docs/briefs/BRIEF-dead-session-run-hold.md); carried in Absorbed Brief.

## Absorbed Brief

The framing these requirements were written from, carried forward because
the brief that held it was folded in here.

The gap is not that koto is wrong about a run: the run really never
finished. It is that "never finished" is being read as "still needed", by a
gate that asks the one party with no way to know whether anyone will drive
the run again. niwa does know, from the facts it already reads, and the
feature exists to let that knowledge reach the question.

The outcome commits to four things, and the requirements are written
against all of them. A workspace owner draining finished workers sees an
instance removed once its session has ended and nothing runs in it. A
coordinator's teardown of a finished unit stops needing force. Nothing the
worker did is lost, because the run stays listed with its log. And the
protections the gate exists for stay exactly as they are: a live or
resumable session keeps its instance, and so does a koto that can't be
read.

The boundary was drawn at framing time. The feature adds no liveness fact
and changes no reading of the existing ones, which is why the resumed-copy
and Spotlight refusals stay outside it. It doesn't clean up abandoned runs
either: it stops them from holding directories, and leaves them as they
were left.

## Problem Statement

The people affected are the workspace owner who drains finished workers and
the coordinators that tear down the units they dispatched. Both rely on niwa
to remove an instance once nothing needs it, and both are stopped by the same
answer.

Before niwa removes an instance it asks the workspace's before-removal gate.
In this workspace the gate asks koto whether any workflow run anchored in the
instance still needs it. koto answers yes for every run whose log doesn't end
in a terminal state, and words the answer as "is running". A worker that
stops, or is stopped, partway through a workflow leaves exactly such a run.
Nothing will ever advance it: koto only advances a run from inside its
execution directory, and the worker that did so is gone. So the instance is
kept by every reap, every cleanup and every plain destroy, with no end, and
the only way through is a forced removal that skips every other safety check
as well.

niwa usually knows more than koto here. Its removal rule reads three liveness
facts: the agent's own record of the session, whether any worker is still
rooted in the instance, and whether any process has its working directory
there. A reap asks the gate only after those facts say the session is gone.
koto never learns that, and it can't work it out for itself, because most
runs carry no link to the session that drove them.

This matters now because the number of kept instances is rising. koto#921
reports the defect from a drain on 2026-12-04; on 2026-12-14 five of eighteen
finished workers were kept for this reason. A planned change stops
coordinator teardowns from forcing removal, so every teardown will meet the
gate and these refusals will grow with it.

## Goals

- An instance is no longer kept forever by a koto run nobody can drive: once
  niwa has found the instance's session ended, an unfinished run under it
  doesn't stop removal.
- Nothing about the run is lost: after its instance is removed, koto still
  lists it and returns its log.
- The protections the gate exists for are unchanged: a live session, a
  session that is only quiet and can still be resumed, and a koto that can't
  be read all keep the instance as they do today.

## User Stories

- As a workspace owner draining finished workers, I want an instance whose
  session has ended and left no process to be removed even though a koto run
  under it never finished, so that I don't have to force removals or clear
  directories by hand.
- As a coordinator tearing down a unit I dispatched with retire, I want the
  teardown to remove the unit without forcing when its worker's session
  has ended mid-workflow (a stopped session still listed as resumable
  isn't ended; see Decisions and Trade-offs), so
  that I don't report a stuck unit that is really finished.
- As a workspace owner who points cleanup at a worker that is still running,
  I want the removal refused with the running session named, so that I can't
  delete live work by mistake.
- As a workspace owner on a host where koto's store can't be read, I want
  instances kept with a reason that says koto was unreadable, so that I know
  to fix koto rather than guess why removal stalled.
- As someone investigating what a removed worker did, I want koto to still
  list its unfinished run and return the run's log, so that removal never
  costs me the record.

## Requirements

Three terms carry through the requirements:

- **Ended.** niwa reads a session as ended when its removal rule's three
  existing liveness facts all say gone: the agent's own record of the
  session says it's finished with, no worker is rooted in the instance, and
  no process has its working directory there.
- **Unfinished run.** A koto workflow run, anchored in the instance, whose
  log doesn't end in a terminal or cancelled state.
- **The finding.** niwa's statement, made for one gate run, that every
  session mapped to the path is ended. It is a single input niwa hands the
  workspace's before-removal gate alongside the path and session ids it
  already hands it, and the gate passes it on to koto. Its exact name and
  form are the design's to fix; it has exactly one valid value, and any
  other value, or none, is "no finding".

### Functional

- **R1. An ended session's unfinished run doesn't keep its instance.** When
  a removal step gives the finding, an unfinished run anchored in the path
  doesn't, on that ground alone, stop the removal. Every other reason koto
  or niwa has to keep the path still applies.
- **R2. niwa makes the finding from what it reads today.** The finding
  comes from niwa's removal rule and its three existing liveness facts. No
  new liveness fact is added to the rule, and an unfinished koto run is
  never itself treated as a sign that a session is alive or ended.
- **R3. Only niwa's removal step can give the finding.** niwa produces the
  finding itself for each gate run. The session being removed, and
  anything it can write (its environment, files in its instance, the
  workspace's configured environment pass-through to the gate), can't set
  or forge it: a value of the finding's name found in any of those places
  is ignored, and listing the name in the pass-through list fails the
  configuration at load. A finding that is missing, empty, or anything but its one
  valid value reads as no finding, and koto's answer is today's.
- **R4. The finding needs every mapped session ended.** A step gives the
  finding only when the path has at least one mapped session and every
  mapped session is ended. A path with no mapped session, or with any
  mapped session live, resumable or unreadable, gets no finding.
- **R5. A quiet but resumable session still keeps its run.** A session
  that is stopped but still resumable is one whose agent record still
  lists it, so the first of niwa's three facts reads it live. It keeps its
  instance and its run as it does today.
- **R6. A live session still refuses removal by name.** While a session
  mapped to the instance is alive, removal is refused and the refusal names
  that session, exactly as today.
- **R7. An unreadable koto still keeps.** With or without the finding, the
  instance is kept when koto can't judge it: its session store can't be
  listed, a run's header, log or template can't be read, whether a run
  continued elsewhere can't be read, its later runs in the shared bucket
  can't be checked, or koto doesn't answer before the
  gate's timeout. The kept line carries koto's own reason, the same with
  and without the finding.
- **R8. Which steps give the finding.** The reap and a person's retire of
  one unit give the finding when, for that removal, their evaluation has
  read the three facts and found every mapped session ended. A
  coordinator's teardown that runs retire gets the same treatment. A step
  that doesn't read all three facts before it asks the gate gives no
  finding: cleanup and destroy ask the gate before their own process
  listing, and the worktree sweep and the discard of a staged review read
  none of them. Each of those answers as today. A unit let go because its session is stopped on a
  mark, rather than ended, gives no finding either: its gate answers as
  today. The age backstop gives none: it only takes an instance no session
  mapping names, so there is no mapped session to read as ended.
- **R9. The run survives its instance.** Removing the instance doesn't
  cancel, finish, close or delete the run. Afterwards koto lists the run
  with the same state it had before the removal and returns the same log.
  Anything that wants to carry on with the run later does so through
  koto's existing ways of continuing a run in another directory.
- **R10. koto words what it knows.** When koto keeps a path for an
  unfinished run, its line says the run is unfinished or non-terminal,
  doesn't say it is running, and names at least one existing koto command
  that releases such a run, so a person reading a kept instance can tell a
  leftover run from a live one.
- **R11. Older parts keep today's answer.** A koto that doesn't understand
  the finding, or a workspace gate command that doesn't pass it on, keeps
  answering as today: a mismatch can keep an instance, never remove one
  that would have been kept.

### Non-functional

- **R12. One input, no new reads.** Giving the finding adds one input to
  the gate run and nothing else: no extra process listing, session read or
  network call beyond those the removal step already makes.
- **R13. The same answer every time.** For a fixed state of the instance,
  its sessions and koto's store, repeated removal passes reach the same
  verdict with the same kept reason.

## Acceptance Criteria

All criteria run in a scratch workspace under the tester's own instance,
never against real sessions. "Kept" means the instance directory is still
on disk after the step.

- [ ] An instance holding one unfinished run, whose one mapped session
  niwa reads as ended and which has no process in it, is removed by a reap.
  Afterwards `koto session list --state` shows the run with the state it
  had before the reap, and the run's log reads the same as before.
- [ ] The same setup is removed by a person's retire of that unit.
- [ ] The same setup is kept by cleanup and by destroy, with koto's
  unfinished-run line as the reason, as before the change.
- [ ] The same setup with its mapped session still running is not removed
  by cleanup, and the refusal names the running session.
- [ ] The same setup with its session stopped but still listed as
  resumable (niwa reads it live) is kept by a reap and refused by cleanup.
- [ ] The same setup with a process whose working directory is in the
  instance is kept.
- [ ] An instance with two mapped sessions, one ended and one live, is
  kept; so is one with an ended session and a session whose state can't
  be read, and one with an unfinished run and no mapped session.
- [ ] An instance holding two unfinished runs and one finished run, with
  its session ended, is removed, and all three runs are listed afterwards.
- [ ] With the session ended and koto unable to judge the instance, the
  instance is kept, and the kept line carries koto's reason, in each of
  these cases: the session store's directory is unreadable; one run's log
  file is unreadable; one run's header is unreadable; one run's template
  can't be read; one run's record of being continued elsewhere can't be
  read; one run's later runs in the shared bucket can't be checked; koto
  takes longer than the gate's configured timeout. The kept line is identical with and without the
  finding.
- [ ] A value of the finding's name and its valid value, placed in the
  environment niwa runs in or in a file inside the instance, doesn't remove
  an instance whose session niwa reads as live, resumable or unreadable;
  listing the name in the workspace's gate pass-through list fails the
  configuration at load, and the value never reaches the gate.
- [ ] Handed to koto with no finding, an empty value, a value in the wrong
  case, a value with trailing whitespace, an unknown value, or the valid
  value given twice, koto gives the same answer as with no finding.
- [ ] The worktree sweep and the discard of a staged review, each given a
  path holding an unfinished run, give koto's answer as before the change.
- [ ] A person's retire of one unit removes an instance holding an
  unfinished run whose session is ended and which has no process in it,
  and keeps it while the session is live.
- [ ] The age backstop, given an instance no session mapping names that
  holds an unfinished run, gives koto's answer as before the change.
- [ ] With a gate command that doesn't pass the finding on, cleanup of an
  instance whose session is still running is refused naming the session.
- [ ] With the workspace's currently pinned koto release (which predates
  the change), or with a gate command that doesn't pass the finding on, an
  instance holding an unfinished run is kept.
- [ ] koto's line for a path kept by an unfinished run, with no finding,
  contains "unfinished" or "non-terminal", doesn't contain "is running",
  and names a koto command that releases the run.
- [ ] An instance holding an unfinished run is kept when, in turn, its
  session's own record still reads live, a worker is rooted in it, or a
  process is in it, and is removed when all three read gone. The liveness
  step's unit tests assert that it consults exactly these three facts.
- [ ] With the finding, a reap makes the same number of process listings
  and session reads as without it, counted with niwa's test doubles.
- [ ] Two reaps in a row over an unchanged kept instance print the same
  kept reason.
- [ ] After removal, the run can be continued in another directory through
  koto's existing continue route, and its earlier log is kept.

## Out of Scope

- **New liveness facts, or new ways of reading the existing ones.** That
  includes a resumed copy of a session counted as another session working
  (niwa#688) and Spotlight's indexer counted as a process using an instance
  (niwa#769). Both are real refusals of finished instances, but fixing
  either changes how a liveness fact is read, which this PRD rules out. Both
  stay open as separate work.
- **What happens to the run's anchor.** The run is left as it is; the
  after-removal hook keeps closing the session's anchor as it does today.
- **The after-removal hook and the koto release the workspace pins.** A
  separate change to session authority owns both and is editing the same
  hooks; this feature changes neither.
- **Cleaning up abandoned runs.** Cancelling, finishing or deleting a run
  left behind is not part of removal. The run stays as it was left.
- **A single question coordinators ask about whether a unit may go.** That
  builds on this feature later.
- **Forced removal.** Its behavior doesn't change.

## Decisions and Trade-offs

- **A retire of a stopped, still-listed worker still keeps an unfinished
  run's instance.** Such a session is resumable, so it isn't ended under
  the three facts and gets no finding. Teardowns stop needing force only
  once the session reads gone.
- **Cleanup and destroy keep their current answer.** Each asks the gate
  before it has read all three facts, and giving them the finding would
  need a new read or a reordering that changes which refusal they print.
  A teardown that should benefit runs retire, which already reads all
  three.

- **niwa's finding is what lets the run go, not koto's own reading.** koto
  could instead learn which agent session owns each run and decide for
  itself. It was set aside at this level because most runs carry no such
  link today (two of five held runs sampled on one host did), so koto would
  still hold the rest. Dropping the koto question from the gate entirely was
  set aside too, because it would lose R7's keep on an unreadable koto and
  koto's existing release for a run continued elsewhere. The design records
  the technical choice in full.
- **niwa#688 and niwa#769 are left out.** Both keep finished instances, but
  each is a fix to how niwa reads a liveness fact, and R2 forbids changing
  those here. Folding them in would also tie this feature's release to two
  unrelated readings.
- **The finding is unforgeable by construction, not by checking.** A
  value the removed session could write would let a session declare itself
  gone. R3 places the finding where only niwa's removal step can produce
  it, and treats anything else as absent.
