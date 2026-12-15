---
schema: brief/v1
status: Accepted
problem: |
  A dispatched session keeps the named authorities and level it launched
  with until it ends. When it turns out mid-run to need one more authority,
  or one fewer, or a different level, the only fix is to retire it and
  dispatch a replacement that starts over without its context or address.
outcome: |
  A person, or the worker's dispatcher, changes a running worker's grants or
  level; it carries on as the same session, told on resume what it holds.
  Each change is attributed and readable later, and none passes the ceiling
  or the changer's own authority, or lets a session change itself.
---

# BRIEF: Changing a running session's authority in place

## Status

Accepted

Two framing details are deferred downstream: whether a change carries a
stated reason goes to the requirements, and what the retask does when the
session is busy (the requirement being that nothing is lost) goes to the
design.

## Problem Statement

`niwa dispatch` resolves a session's authority once, at launch: a level that
says who settles its decision points, and a set of named authorities
(`merge-pr`, `close-issue`, `cut-release`) that say which guarded actions it
may take. The authority-grants requirements then hold that record fixed for
the session's life, and say plainly that a wider grant means a new dispatch.

That rule bites whenever the person running the work learns something after
launch. A worker started to merge its own pull request finds the issue it
fixed should be closed too, and it holds no `close-issue`. A coordinator that
was meant to ask a person before every merge has earned enough trust to settle
them itself, or the reverse: a session that was settling decisions on its own
should start asking. A session that no longer needs `merge-pr` should lose it
before it does something with it.

Today each of these costs a whole session. The person, or the coordinator
that dispatched the worker, has to retire it and dispatch a replacement. The
replacement starts with none of the conversation, reading and partial work the
first session built up, and under a different session id, so anything that
addressed the old session (another session, a watcher, a person's notes) now
points at nothing. Taking an authority away is no cheaper than adding one, so
in practice it doesn't happen and sessions keep authority they've stopped
needing.

Nothing records why a session holds what it holds beyond what dispatch
resolved, so even a replacement leaves no trail connecting the two launches.

## User Outcome

The person running a workspace, or a coordinating session over the workers it
dispatched, can add or remove a named authority, or move the level, on a
session that's already running. The session isn't replaced: it keeps its id,
its conversation and its address. It's told, the next time it resumes, which
roles, named authorities and level it now holds, and its next guarded action follows the
new authority.

Anyone who later reads that session's authority (the operator, its
coordinator, a reviewer after the fact) sees not only what it holds now but
each change: what changed, who changed it and when. That history outlives the
instance being destroyed and the session being resumed.

The safety rules people already rely on still hold. No change takes a session
past the workspace ceiling, no changer passes on more than it holds itself, a
coordinator can reach only the sessions it dispatched, and no session can
change its own authority.

## User Journeys

### A person widens a running worker from a terminal

The operator watching a worker that holds only `merge-pr` sees it refused when
it tries to close the issue its pull request fixed. From a terminal they add
`close-issue` to that session. The worker is retasked, its resume message
names both authorities, and the close it was refused now goes through, under
the same session id.

### A coordinator adjusts a child it dispatched

A coordinating session dispatched a worker with `merge-pr` and later decides
the worker should also close issues. The coordinator holds `close-issue`
itself, so it adds it to that child and the child resumes knowing. When it
asks to give the child `cut-release`, which it doesn't hold, or to change a
session some other coordinator started, it's refused and nothing changes.

### A person narrows a session or moves its level

The operator decides a worker should no longer merge, or should go back to
asking a person before settling decisions. They remove `merge-pr` or move the
level toward `strict`. The worker resumes told its narrower authority, and its
next merge is refused. Anything the worker had already queued before the
change (an auto-merge, a release workflow already dispatched) isn't recalled,
and niwa's authority guide says so.

### A reader traces how a session came to hold what it holds

Some time later a reviewer, or the coordinator's successor, reads the
session's authority. Beside what it holds now they see the authority dispatch
gave it and each change since, with who made it and when, including after the
instance was destroyed and the session resumed.

### Someone tries a change that isn't theirs to make

A coordinating session runs the change on itself, or on a child but reaching
past what it holds, or the operator asks for an authority the workspace
ceiling doesn't allow. Each is
refused with the reason named, the session's authority is left exactly as it
was, and the session isn't retasked.

## Scope Boundary

**In scope:**

- Changing a dispatched, running session's named authorities and its level
  after launch, adding or removing, without replacing the session.
- Who may change it: a person at a terminal, or the session that dispatched
  the target, within the dispatcher's own authority. No session changes its
  own.
- The bounds every change stays inside: the workspace ceiling and what the
  changer holds.
- Telling the session: the change ends by retasking it, and the resume
  message names its new role, grants and level.
- A history of changes with who and when, readable wherever the session's
  authority is read, surviving instance destruction and resume.
- Restating the authority-grants rule that a record is fixed for the
  session's life, which this feature reverses.
- The guide's account of all of the above, including that removing an
  authority doesn't recall an action already queued.

**Out of scope:**

- Passing on an authority the changer doesn't hold. A changer can give only
  what it has; a right to hand on an authority without holding it is
  separate, later work.
- Giving a running session a caller key it was launched without.
- A shirabe coordinator run noticing a change mid-step. It learns of the
  change on the resume the retask causes; re-reading authority at other points
  is shirabe's work.
- A launcher changing the authority of a session it started as a peer rather
  than a child. A peer answers to the person, so its launcher gets no say over
  its authority.
- Stronger enforcement. The record stays advisory, as the authority-grants
  requirements already state; this feature changes what the record says, not
  what stops a session that ignores it.
- Changing a session's permission mode, which already has its own
  after-launch change.

## References

- `docs/prds/PRD-authority-grants.md`: the requirements this feature amends,
  including the fixed-for-life rule and its out-of-scope line about changing
  a grant while a session runs.
- `docs/guides/authority-grants.md`: the published guide the change updates.
