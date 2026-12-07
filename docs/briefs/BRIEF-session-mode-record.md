---
schema: brief/v1
status: Draft
problem: |
  Whoever watches sessions started with niwa dispatch can't tell one waiting
  on purpose from one stuck on a prompt nobody will answer. The mode is a mark
  fixed at launch, the reason to wait lives under separate "hold" naming, and
  nothing says when a person last typed in the session.
outcome: |
  A person, a coordinator session or the session watcher reads, in one place,
  each dispatched session's mode and who set it, its wait record and reason,
  and when a person last typed in it, and can trust those facts across stop,
  resume and restore.
motivating_context: |
  The session-watch work's main goal is unsticking sessions parked on a
  prompt with no person to approve or answer. Before anything can act on a
  stuck session (later work), the observer needs a record that separates a
  session waiting for a person on purpose from one that is simply stuck.
---

# BRIEF: Session mode record

## Status

Draft

## Problem Statement

niwa starts background sessions with `niwa dispatch`, sometimes for a person
who will talk to the session and sometimes for unattended work. Some of those
sessions end up parked on a permission prompt or a question. The session
watcher (`niwa observe run`) already notices when a session waits on a person,
but it can't say whether anyone is expected to answer. A session a person is
working with, waiting for that person's next message, looks the same as an
unattended worker that hit a prompt no one will ever see.

Three facts would settle it, and niwa has none of them in a usable form:

- **Whether a person is expected in the session.** `niwa dispatch
  --interactive` writes `NIWA_DISPATCH_MODE` into the launch record and the
  worker's environment (niwa#623), but the value is fixed at launch and resume
  refuses any change to it. A person who starts talking to an unattended worker,
  or walks away from an interactive one, has no way to say so, and a session
  dispatched before the mark existed has no value at all.
- **Whether the session itself said it is waiting, and why.**
  `niwa wait set --reason` records a hold that retask respects and
  `niwa sessions` shows as `held_for_person` (niwa#666). That record exists,
  but it is named and shown as a retask guard, apart from everything else a
  watcher would want to read about the session.
- **When a person last did something in it.** Nothing records it. The
  transcript holds turns from people and turns niwa itself started (a retask
  wake, a self-wake), and nothing separates the two. niwa#691 records three
  times in a month that a coordinator stopped a session a person was actively
  using because nothing showed their recent activity.

Without these, a watcher either leaves every parked session alone, which
strands the stuck ones, or treats them all as stuck, which interrupts people.

## User Outcome

A person deciding what to do about a parked session, or a coordinator session
doing the same on their behalf, opens one view of the session and sees whether
it is interactive or auto and who last changed that, whether it recorded a
reason to wait and what the reason is, and when a person last typed in it.
niwa's own wakes never move that last time. A session dispatched before this
existed reads as interactive with that reason stated, so nothing older is
misread as unattended, and that default alone doesn't keep the session from
being cleaned up.

The person and the session's own agent can change the mode as the work
changes, and each change says who made it. An agent can always hand itself
to auto, but it can only claim a person is present in a turn a person
actually typed. The facts follow the session through `niwa stop`,
`niwa resume` and an instance being restored, and they go away with it when
it is reaped or destroyed.

## User Journeys

### A coordinator triages a parked session

A coordinator session sees, through the session watcher's record, that a
worker it dispatched has sat at a permission prompt for twenty minutes. It
reads the worker's facts: mode auto, no wait record, no person activity since
dispatch. It knows nobody is coming and the session is stuck, and it can hand
that to whatever later work unsticks sessions. Had the facts read interactive
with a person active five minutes ago, it would have left the session alone.

### A person takes over an unattended worker

A person attaches to a worker that was dispatched auto and starts typing to
it. They switch the session to interactive, and the record shows the change
and that they made it. Their typing moves the session's last-activity time;
the next time niwa wakes the session for its own reasons, the time stays put.
When they're done they switch it back to auto.

### A worker agent changes its own mode

An agent running in a dispatched session finishes the part of its task that
needed a person and switches its session to auto; the record shows the agent
made the change. Later, in a turn niwa's own wake started, the agent tries to
switch back to interactive and is refused, because no person typed that turn.
When a person does type and asks it to wait for them, the same switch goes
through and records that person.

### A session records a reason to wait

A worker reaches a point where only a person can decide, so it records a
reason to wait. Anyone reading the session's facts sees the wait record and
the reason beside its mode and activity. Once the person answers, the reason is
cleared and the wait record is gone from the facts.

### The facts outlive a stop and a restore

An operator stops a session with `niwa stop` and later brings it back with
`niwa resume`, or the session's instance is restored. The mode, the wait
record and the last-activity time read the same as before. When the unit is
reaped or destroyed, all three go with it.

## Scope Boundary

### In

- Dispatched sessions, whether a person or another session dispatched them,
  including a session with no parent.
- A per-session mode, interactive or auto, that a person can switch in either
  direction and the session's agent can switch under the rule in the journeys,
  with each change recorded with who made it.
- The wait record and its reason, built on the existing way a session says
  it waits for a person, renamed in what niwa shows so that one record serves
  both the retask guard and the watcher, not two records.
- The time a person was last active in the session, which niwa's own messages
  never move.
- One place that shows all three for a session, and the reading of a session
  dispatched before this change as interactive with that reason given.
- Keeping the facts through stopping, resuming and restoring a session's
  instance, and removing them when the unit is reaped or destroyed.
- The docs and command guide for the new facts and the ways to change them.

### Out

- Acting on a session: dismissing a dialog, waking it or stopping it. The
  observer stays observe-only here; acting is separate later work.
- Review sessions that niwa's pull-request watcher starts. They are not
  dispatched and keep their current behavior.
- Mode facts inside koto, and shirabe skills that read the mode to change what
  they do.
- Removal's rule for which sessions to keep, beyond making sure an unrecorded
  mode is never by itself a reason to keep a session.
- Idle sessions with open work and nothing armed to wake them. They are a
  different problem and this record isn't designed around them.
- Whether a program other than niwa and the session's agent, such as a desktop
  app, may set the mode. That is left open.

## References

- `docs/designs/current/DESIGN-session-watcher-accuracy.md`
- `docs/guides/session-watcher.md`
- `docs/guides/dispatch-interactive-mode.md`
- `docs/guides/ephemeral-session-instances.md`
