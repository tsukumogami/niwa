---
schema: brief/v1
status: Accepted
problem: |
  A worker that stops partway through a koto workflow leaves its run
  unfinished, and niwa's before-removal gate keeps the worker's instance for
  as long as that run exists. Nothing will ever finish the run, so the
  instance is never removed, by any reap, cleanup or destroy.
outcome: |
  A workspace owner draining finished workers sees an instance removed once
  its session has ended and nothing runs in it, while koto still lists the
  run and returns its log. A live session still blocks removal by name, and
  a koto that can't be read still keeps the instance.
motivating_context: |
  On 2026-12-14 five of eighteen finished workers were kept this way, and on
  one host koto reported more than twenty instances as needed, each naming a
  run "is running" that no session was driving. A planned change stops
  coordinator teardowns from forcing removal, which sends every such
  teardown through the same gate, so these refusals rise unless the gate
  learns to let a dead session's run go.
---

# BRIEF: dead-session-run-hold

## Status

Accepted

This brief frames how a koto run left behind by an ended session stops
keeping its instance. The requirements and design pick who answers the
question.

## Problem Statement

niwa removes a finished worker's instance only after asking the workspace's
before-removal gate. In this workspace that gate asks koto whether any
workflow run anchored in the instance still needs it, and koto says yes for
every run whose log doesn't end in a terminal state. koto calls such a run
"running", but all it knows is that the run never finished. A worker that
stops, or is stopped, halfway through a workflow leaves exactly that kind of
run behind, and nothing will ever tick it again.

The result is an instance nobody can reclaim. Every reap, every cleanup and
every plain destroy asks the gate, gets the same answer, and keeps the
instance. The person draining finished workers sees a line like "session
issue_2065 is running" for an instance whose Claude session was deleted days
ago, and has no route through niwa to remove it short of forcing the
removal, which skips every other safety check too.

niwa often knows the session is over before it asks. Its removal rule reads
three liveness facts (the agent's own record of the session, whether any
worker is still rooted in the instance, and whether any process has its
working directory there), and a reap asks the gate only after those facts
say the session is gone. koto never hears that answer, and it can't work it
out for itself: most runs carry no link to the session that drove them.

Two related refusals sit next to this one. A stopped copy of a session,
started by a resume, reads as another session working in the instance
(niwa#688), and macOS's Spotlight indexer reads as a process using a fresh
instance (niwa#769). Both keep instances that should go, but both come from
how niwa reads its own liveness facts rather than from the gate.

## User Outcome

A workspace owner draining finished workers runs a reap or a cleanup and
sees an instance removed once its session has ended and nothing is running
in it, whatever state a koto run under it was left in. Afterwards koto still
lists that run and returns its log, so nothing about what the worker did is
lost.

The protections the gate exists for still hold. While the instance's session
is alive, removal is refused and the refusal names that session. When koto
can't be read, the instance is kept and the reason says koto was unreadable.
A session that is only quiet, stopped but still resumable, keeps its run and
its instance exactly as today.

## User Journeys

### Owner drains finished workers

The workspace owner, at the end of a day with eighteen finished workers,
runs a reap. Five of those workers stopped partway through a koto workflow.
Today all five are kept with "is running" lines. With this feature, each of
the five whose session has ended and left no process is removed, and the
owner can still open each run's log in koto to see where it stopped.

### Coordinator tears down a finished unit

A coordinator finishes with a worker it dispatched and tears the unit down
without forcing. The worker's own koto run is unfinished, because the
worker was stopped before its last tick. The teardown asks the gate and the
instance goes, where today it would be kept and the coordinator would have
to report a stuck unit or force the removal.

### Owner tries to remove a live worker

The owner runs cleanup on a worker that is still running, by mistake. The
removal is refused, and the refusal names the running session, just as it
does today. The unfinished koto run under it plays no part in that answer:
the live session alone is enough.

### Owner on a host where koto is broken

koto's session store can't be read on one host, after a disk problem. The
owner runs a reap. Every instance whose session has ended is still kept, and
each kept line says koto couldn't be read, so the owner knows to fix koto
rather than wonder why removal stalled.

## Scope Boundary

**In scope:**

- Deciding which party answers the gate's question about an ended session's
  unfinished run: niwa, koto or the gate itself.
- Letting an instance go when its session has ended, nothing runs in it,
  and the only thing holding it is an unfinished koto run.
- Keeping the run readable in koto after its instance is removed: still
  listed, its log still returned.
- What koto says about a run that never finished, so a person reading a kept
  instance knows it's looking at an abandoned run and not a live one.
- Keeping today's answers for a live session, a quiet but resumable session,
  and a koto that can't be read.

**Out of scope:**

- Any new liveness fact. niwa decides a session has ended from the three
  facts it reads today, and this feature adds none.
- How niwa reads those facts, including a resumed copy counted as working
  (niwa#688) and Spotlight's indexer counted as a process (niwa#769). Those
  are separate refusals with separate fixes.
- What the after-removal hook runs, and which koto release the workspace
  pins. A separate change to session authority owns both and is editing
  the same hooks.
- Cancelling, finishing or deleting the abandoned run. The run stays as it
  was left, readable, and anything that later resumes it does so through
  koto's existing ways of continuing a run elsewhere.
- A single question coordinators ask about whether a unit may go, which
  builds on this feature later.

## References

- `docs/designs/current/DESIGN-session-removal-keep.md`: the removal rule's
  checks, liveness first.
- `docs/designs/DESIGN-session-watcher.md`: the one exported liveness
  verdict reap and the session watcher share.
