---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-dead-session-run-hold.md
motivating_context: |
  koto#921 reports the defect from a drain on 2026-12-04. On 2026-12-14 five
  of eighteen finished workers were kept this way, and a planned change that
  stops coordinator teardowns from forcing removal will send every teardown
  through the same gate.
---

# PRD: dead-session-run-hold

## Status

Draft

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
- As a coordinator tearing down a unit I dispatched, I want the teardown to
  remove the unit without forcing when its worker stopped mid-workflow, so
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

### Functional

- **R1. An ended session's unfinished run doesn't keep its instance.** When
  niwa has found every session mapped to an instance ended, and no process
  is in the instance, a koto run anchored in the instance that hasn't reached
  a terminal state doesn't, on that ground alone, stop the removal.
- **R2. niwa decides that the session ended, from what it reads today.** The
  finding R1 depends on comes from niwa's removal rule and the three liveness
  facts it already reads: the agent's own record of the session, a worker
  rooted in the instance, and the process tree. No new liveness fact is added
  to the rule, and an unfinished koto run is never itself treated as a sign
  that a session is alive or gone.
- **R3. Only niwa's removal rule can state that the session ended.** The
  statement R1 relies on is produced by niwa's own removal step for that
  removal. The session being removed, and anything it can write (its
  environment, files in its instance, the workspace's configured environment
  pass-through), can't set or forge it. A statement that is missing, empty or
  malformed is read as no statement, and the answer is today's.
- **R4. A quiet but resumable session still keeps its run.** "Ended" means
  exactly what niwa's three facts already call gone. A session that is
  stopped but still resumable, which those facts read as live, keeps its
  instance and its run as it does today.
- **R5. A live session still refuses removal by name.** While a session
  mapped to the instance is alive, removal is refused and the refusal names
  that session, exactly as today. The unfinished run plays no part in that
  answer.
- **R6. An unreadable koto still keeps.** When koto can't judge the instance
  (its store can't be listed, a run's header, log or template can't be read,
  or whether a run continued elsewhere can't be read), the instance is kept
  and the kept line says koto couldn't decide or couldn't read the run. This
  holds with or without the statement from R1.
- **R7. Steps that haven't found the session ended answer as today.** A
  removal step that reaches the gate without having found the instance's
  sessions ended (for example one that reads no liveness of its own) gives
  no statement, and koto's answer for it is unchanged.
- **R8. The run survives its instance.** Removing the instance doesn't
  cancel, finish, close or delete the run. Afterwards koto still lists the
  run, with its last state, and returns its log. Anything that wants to
  carry on with the run later does so through koto's existing ways of
  continuing a run in another directory.
- **R9. koto words what it knows.** When koto keeps a path for a run that
  merely hasn't finished, its line says the run is unfinished (non-terminal)
  rather than running, and says how such a run stops holding a path, so a
  person reading a kept instance can tell a leftover run from a live one.
- **R10. Older parts keep today's answer.** A koto that doesn't understand
  the statement, or a workspace whose gate command doesn't pass it on, keeps
  answering as today: such a mismatch can keep an instance, never remove one
  that would have been kept.

### Non-functional

- **R11. No added cost per removal beyond one value.** Handing the finding
  to the gate adds no process listing, no session read and no network call
  beyond those the removal step already makes.
- **R12. The same answer every time.** For a fixed state of the instance,
  its sessions and koto's store, repeated removal passes reach the same
  verdict, so a kept instance stays kept for the same reason until something
  changes.

## Acceptance Criteria

- [ ] In a scratch workspace, a koto run started in an instance and stopped
  partway (non-terminal), whose mapped session niwa reads as gone and which
  has no process in it, is removed by a reap; afterwards `koto session list`
  still shows the run with its last state and koto returns its log.
- [ ] The same instance, with its mapped session still running, is not
  removed by cleanup, and the refusal names the running session.
- [ ] The same instance, with its session gone but koto's session store
  unreadable, is kept, and the kept line gives koto's unreadable or
  undecided answer as the reason.
- [ ] The same instance, with its session stopped but still listed as
  resumable (niwa reads it live), is kept.
- [ ] Setting the statement's value in the environment niwa runs in, in the
  workspace's configured pass-through list, or in a file inside the instance
  doesn't cause a removal: with niwa's own finding absent, the instance is
  kept as today.
- [ ] A missing, empty or malformed statement gives today's answer.
- [ ] A removal step that reads no liveness of its own (the worktree sweep,
  for one) gives today's answer for an instance holding an unfinished run.
- [ ] With a koto that doesn't recognise the statement, an instance holding
  an unfinished run is kept.
- [ ] koto's line for a path kept by an unfinished run, with no statement,
  says the run is unfinished rather than running and names how it stops
  holding the path.
- [ ] niwa's removal rule reads the same three liveness facts before and
  after the change: no check is added to or removed from its liveness step.

## Out of Scope

- **New liveness facts, or new ways of reading the existing ones.** That
  includes a resumed copy of a session counted as another session working
  (niwa#688) and Spotlight's indexer counted as a process using an instance
  (niwa#769). Both are real refusals of finished instances, but fixing
  either changes how a liveness fact is read, which this PRD rules out. Both
  stay open as separate work.
- **The after-removal hook and the koto release the workspace pins.** A
  separate change to session authority owns both and is editing the same
  hooks; this feature changes neither.
- **Cleaning up abandoned runs.** Cancelling, finishing or deleting a run
  left behind is not part of removal. The run stays as it was left.
- **A single question coordinators ask about whether a unit may go.** That
  builds on this feature later.
- **Forced removal.** Its behavior doesn't change.

## Decisions and Trade-offs

- **niwa's finding is what lets the run go, not koto's own reading.** koto
  could instead learn which agent session owns each run and decide for
  itself. It was set aside at this level because most runs carry no such
  link today (two of five held runs sampled on one host did), so koto would
  still hold the rest. Dropping the koto question from the gate entirely was
  set aside too, because it would lose R6's keep on an unreadable koto and
  koto's existing release for a run continued elsewhere. The design records
  the technical choice in full.
- **niwa#688 and niwa#769 are left out.** Both keep finished instances, but
  each is a fix to how niwa reads a liveness fact, and R2 forbids changing
  those here. Folding them in would also tie this feature's release to two
  unrelated readings.
- **The statement is unforgeable by construction, not by checking.** A
  value the removed session could write would let a session declare itself
  gone. R3 places the statement where only niwa's removal step can produce
  it, and treats anything else as absent.
