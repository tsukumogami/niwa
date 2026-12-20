---
schema: prd/v1
status: Done
problem: |
  A workspace owner can't reclaim a finished worker's instance when the worker
  stopped partway through a koto workflow. niwa's before-removal gate asks koto
  whether a run under the instance still needs it, koto says yes for any run
  that never reached a terminal state, and nothing will ever finish that run,
  so every reap, cleanup and destroy keeps the instance indefinitely.
goals: |
  An instance whose session niwa has found ended, by the facts it already
  reads, is no longer kept only because a koto run under it never finished.
  Neither is an instance somebody names to cleanup, retire or destroy once its
  sessions are stopped and no process is left in it. The run stays readable in
  koto, a live session still keeps its instance, a stopped one that can be
  resumed still keeps it from the automatic reap, and a koto that can't be
  read still keeps it too.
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

Done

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
read. niwa#1344 later narrowed the third of these for one case: a stopped,
resumable session no longer keeps its run's instance from a removal somebody
asks for by name.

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
- A person or a coordinator who names the instance to remove gets it removed
  once its sessions are stopped or gone and nothing runs in it, without first
  cancelling a run they've decided to leave behind.
- The protections the gate exists for hold: a live session and a koto that
  can't be read keep the instance from every removal, and a session that is
  only quiet and can still be resumed keeps it from the automatic reap.

## User Stories

- As a workspace owner draining finished workers, I want an instance whose
  session has ended and left no process to be removed even though a koto run
  under it never finished, so that I don't have to force removals or clear
  directories by hand.
- As a coordinator tearing down a unit I dispatched with retire, I want the
  teardown to remove the unit without forcing when its worker's session
  has stopped or ended mid-workflow, so that I don't report a stuck unit
  that is really finished.
- As a person who stopped a worker and wants its instance gone, I want
  cleanup, retire or destroy to remove it when I name it, so that I don't
  have to find and cancel the worker's run first.
- As a workspace owner, I want the automatic reap to leave a stopped worker's
  instance alone while its run is unfinished, so that I can still resume a
  worker nobody asked to remove.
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

Five terms carry through the requirements:

- **Ended.** niwa reads a session as ended when its removal rule's three
  existing liveness facts all say gone: the agent's own record of the
  session says it's finished with, no worker is rooted in the instance, and
  no process has its working directory there.
- **Stopped.** A session the agent's own record still lists, so it can be
  resumed, but that isn't working, in an instance where no other worker is
  rooted. niwa reads this from the same facts; whether a process is left is
  read beside it.
- **Asked for by name.** A removal by `niwa cleanup`, `niwa retire` or `niwa
  destroy`, where a person or a coordinator names what to remove. `niwa
  destroy --workspace` is one for every instance it covers. The automatic
  reap isn't one.
- **Unfinished run.** A koto workflow run, anchored in the instance, whose
  log doesn't end in a terminal or cancelled state.
- **The finding.** niwa's statement, made for one gate run, that the
  sessions mapped to the path are over: every one is ended or, when the
  removal was asked for by name, stopped or ended with no process left in the
  path. It is a single input niwa hands the
  workspace's before-removal gate alongside the path and session ids it
  already hands it, and the gate passes it on to koto. Its exact name and
  form are the design's to fix; it has exactly one valid value, and any
  other value, or none, is "no finding".

### Functional

- **R1. An unfinished run doesn't keep an instance whose sessions are
  over.** When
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
- **R4. The finding needs every mapped session read.** A step gives the
  finding only when the path has at least one mapped session and every
  mapped session is ended. For a removal asked for by name, a stopped
  session counts as well. A path with no mapped session, or with any mapped
  session live or unreadable, gets no finding from any step, and one with a
  stopped, resumable session gets none from the automatic reap. For a removal
  asked for by name, a session record that exists and can't be read or parsed
  withholds the finding for every path in the workspace, since niwa can't
  tell which path it names.
- **R5. A stopped, resumable session keeps its run from the automatic reap,
  not from a removal by name.** A session that is stopped but still resumable
  is one whose agent record still lists it. The automatic reap gives no
  finding for it, so it keeps its instance and its run there. When somebody
  names the instance to remove, the stopped session doesn't make an
  unfinished run hold it.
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
- **R8. Which steps give the finding.** Each step gives it from a reading
  it makes for that removal, before it asks the gate:
  - The automatic reap, when its evaluation has read the three facts and found
    every mapped session ended. A unit it lets go because its session is
    stopped on a mark gets no finding.
  - Retire, cleanup and destroy, when every mapped session is stopped or
    ended and no process is left in the instance. A session running there
    under another id, or reached through another spelling of the path, counts
    as running. A coordinator's teardown that runs one of them gets the same
    treatment.
  - No other step. The worktree sweep and the discard of a staged review read
    none of the facts, and the age backstop only takes an instance no session
    mapping names.

  When one of the three steps asked for by name withholds the finding and the
  gate then refuses, the refusal says why the finding was withheld, beside the
  gate's own reason. Retire, which keeps a live or unreadable unit before it
  asks the gate, gives that reason instead.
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

- **R12. One input, and no new kind of read.** Giving the finding adds one
  input to the gate run. The automatic reap makes no extra process listing,
  session read or network call for it. Retire, cleanup and destroy may read
  the session records and Claude Code's listing again right before the gate,
  and destroy takes one process listing, only when the workspace declares a
  gate command and the instance has a mapped session. None of them makes a
  network call for it.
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
- [ ] The same setup is removed by cleanup and by destroy.
- [ ] The same setup with its session stopped, still listed and resumable is
  removed by cleanup, by retire and by destroy, and koto lists the run
  afterwards with the state and the log it had before.
- [ ] The same setup with its mapped session still running is not removed
  by cleanup, retire or destroy, and each names the running session. The same
  holds when the session runs under a new id, or is listed under another
  spelling of the instance's path.
- [ ] The same setup with its session stopped but still listed as
  resumable is kept by an automatic reap.
- [ ] With a stopped session and a fact that can't be read (Claude Code's
  listing, the process listing, another mapped session's state, or a session
  record that can't be parsed), cleanup, retire and destroy keep an instance
  holding an unfinished run, and each says what couldn't be read.
- [ ] With a stopped session, no process left and unpushed work in the
  instance, cleanup, retire and destroy keep it for the unpushed work.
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
  an instance whose session niwa reads as live or unreadable, nor let the
  automatic reap remove one whose session is stopped and resumable;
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
- [ ] An instance holding an unfinished run is kept by a reap when, in turn, its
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

- **Naming the instance is what lets a stopped session's run go.** Nothing
  in the facts tells a stopped worker somebody will resume from one nobody
  will. A person or a coordinator who names the instance has answered that;
  the automatic reap hasn't, so it keeps R5's hold. The first version of this
  PRD gave the finding for an ended session alone, and cancelling the run by
  hand was then the only way to remove a stopped worker's instance without
  force (niwa#1344).
- **Cleanup and destroy read before they ask.** The first version left both
  with koto's plain answer, because each asked the gate before it had read
  all the facts. Both now read the sessions and the processes first. The cost
  is one process listing for destroy. Cleanup takes its first listing before
  the gate instead of after it, and still reports what it finds after the
  gate's answer.
- **A process left in the instance withholds the finding, whatever it is.**
  That includes a shell somebody left sitting in the directory. niwa can't
  tell which process matters, and leaving the directory is cheap.
- **A record niwa can't parse withholds the finding everywhere.** The file
  may name any instance, so every removal by name in that workspace answers
  as if the sessions hadn't ended until the file is repaired or removed. It
  holds nothing by itself, only an instance the gate refuses.
- **The removal question answers as destroy does.** `niwa reap
  --verdict-only` asks the gate with destroy's reading, so it can answer
  removable for a stopped unit on its mark that the automatic reap then keeps
  for its unfinished run.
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
