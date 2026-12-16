---
schema: brief/v1
status: Accepted
problem: |
  A dispatch never gives a child more than its dispatcher holds, so a
  coordinating session can only start workers that merge if it holds merge-pr
  itself. A person who wants the workers to merge has to let the coordinator
  merge too, though all it does is start and watch work.
outcome: |
  A person gives a coordinating session the right to pass a named authority
  on to the work it starts, without the session holding it. Its workers merge;
  it can't. The right reaches one hop, only a person gives it, it stays inside
  the ceiling, and taking it away takes the authority from the work it started.
---

# BRIEF: Passing on an authority without holding it

## Status

Accepted

## Problem Statement

niwa caps every dispatch by its dispatcher: a session can give the work it
starts only the named authorities it holds itself, as its grant resolves now.
That rule is what keeps a chain of sessions from widening as it goes, and it
stays. But it ties two different things together. Holding `merge-pr` means a
session may merge. Being able to start a worker that may merge currently
requires the same thing.

The people who feel this are the operator running a workspace and the
coordinating sessions they dispatch. A coordinator's job is to start workers,
watch what they push, and hand the result to its reviewer; it doesn't merge
anything itself. Yet if the operator wants the workers it starts to merge their
own pull requests, the only way today is to dispatch the coordinator with
`merge-pr`, or add it later with `niwa authority change`. Either way the
coordinator can now merge too. The operator has given a session an authority
they never meant it to use, just so it can hand that authority down.

The requirements for changing a running session's authority in place recorded
this gap and left it as later work: a changer gives only what it holds, and a
right to hand an authority on without holding it was deliberately not part of
that change. Until it exists, the narrowest safe set-up for a coordinator is
wider than its job.

## User Outcome

The operator can say what they actually mean: this coordinator may give
`merge-pr` to the workers it starts, and may not merge itself. They say it when
dispatching the coordinator or, having noticed mid-run that its workers need to
merge, on the running session in place. The coordinator's own merges are still
refused, while a worker it dispatches with `merge-pr` merges normally.

What reads the authority tells the truth about this. Someone checking the
coordinator sees that it may pass `merge-pr` on and doesn't hold it, and a gate
asking whether it may merge gets no.

The right stays narrow in the ways people rely on. Only a person gives it, so no
session can confer it on another. It covers named authorities only, never goes
past the workspace ceiling, and reaches one hop: the worker gets the authority,
not the right to pass it further. Taking the right away from the coordinator
takes the authority from the workers it started through it.

## User Journeys

### Dispatching a coordinator that can hand merging down

The operator, starting a coordinator for a batch of issues from their terminal,
wants its workers to merge their own pull requests but doesn't want the
coordinator to merge. They dispatch it with the right to pass on `merge-pr`.
The coordinator dispatches a worker with `--grant merge-pr`; the worker merges
its pull request. When the coordinator itself tries to merge, the gate refuses
it, and `niwa authority show` on the coordinator says it may pass `merge-pr` on
and doesn't hold it.

### Giving the right to a coordinator already running

The operator notices that a coordinator started an hour ago is dispatching
workers that stop at every merge. Rather than retire it and lose its context,
they give it the right to pass on `merge-pr` in place, the same way they would
change any running session's authority. The coordinator's next dispatch with
`--grant merge-pr` is accepted, and the coordinator still can't merge.

### Taking the right away

The operator decides the batch's workers should go back to asking before they
merge. They take the right away from the coordinator. A worker it started with
`merge-pr`, asked by its merge gate, now reads as not holding it, without the
operator having to find and change each worker.

### A session trying to widen the right

A coordinator holding the right tries two things it shouldn't be able to do:
dispatch a worker that may itself pass `merge-pr` on, and give the right to a
session it dispatched through an in-place change. Both are refused, and
neither session's authority changes. A session that was never given the right
asks for a worker with `--grant merge-pr` and is refused as wider than its
dispatcher, exactly as it is today.

### A reviewer reading what a session may do

A reviewer, or an older niwa on the same host, reads the coordinator's
authority record. The reviewer sees the right named apart from what the
session holds. The older niwa sees nothing held and nothing passed on, so the
new right never reads as an authority anywhere it wasn't designed to be read.
A review session staged by `niwa watch` carries no such right.

## Scope Boundary

**In scope:**

- A right, given to a session, to pass one or more named authorities on to the
  sessions it dispatches without holding them itself.
- Giving that right at dispatch and to a running session in place, by a person
  only.
- What a person reading a session's authority, and a gate asking whether it may
  act, are told about a session that may pass an authority on without holding
  it.
- The one-hop limit, the ceiling limit, and the refusals for a session that
  tries to confer the right or to pass it further.
- Taking the right away, and what that does to the authority of the sessions
  dispatched through it.
- How the authority record carries the right so that older niwa releases, and
  every existing reader, never count it as held.
- How the right holds up against a session editing its own instance copy of the
  record.

**Out of scope:**

- Peer dispatch, where a session starts work for its person rather than for
  itself. How a peer's authority is capped belongs to that feature, and this
  right doesn't change it.
- Giving a running session a caller key, the credential niwa uses to identify a
  session that dispatches from the workspace root. A session started without
  one still can't dispatch with authority from there; this right doesn't fix
  that.
- A session giving the right to another session. Only a person gives it; letting
  a coordinator delegate the right would make it more than one hop.
- Passing on the level. The right covers named authorities; how a child's level
  is capped stays as it is.
- Carrying the right in a role or in the workspace root share. Whether either
  can carry it later is a question the design answers, but neither does so in
  this feature.
- Changes to the workflow skills that dispatch workers. They keep dispatching
  workers the way they do now.

## References

- `docs/prds/PRD-authority-grants.md`: the dispatch-time grant and the rule that
  a dispatch is never wider than its dispatcher.
- `docs/prds/PRD-authority-change-in-place.md`: changing a running session's
  authority, whose out-of-scope list names this feature as later work.
- `docs/guides/authority-grants.md`: how levels, grants, the record and
  `niwa authority check` work today.
