---
schema: brief/v1
status: Accepted
problem: |
  A session niwa dispatches with named authority isn't told it holds it, or
  why. niwa records the grant with no reason and puts nothing about it into
  what the session receives, so the one skill that asks treats the grant as
  a ceiling over settings text and routes steps the session holds to a person.
outcome: |
  An operator who dispatches a session with a grant gets a session that knows
  from its first turn who directs it, what it may do and why, and uses the
  grant on its own. Only a brief line that says so narrows it, and a person
  is asked only for a step no session in the chain may take.
---

# BRIEF: A dispatched session knows its grant and why

## Status

Accepted

## Problem Statement

niwa already lets an operator hand one dispatched session the authority to
merge pull requests, close issues or cut releases and withhold it from
another. It writes that grant into a record in the dispatched instance,
along with the session's authority level and the session that dispatched
it. What it doesn't do is tell the session. Nothing about the session's
principal, its escalation target, its level, its permission mode or its
grant goes into what the session receives at launch. A session learns it
holds a grant only if some skill happens to run `niwa authority check`, and
even then it learns what it holds, never why it was given it. The record has
no field for a reason.

The skill that does ask, shirabe's `/coordinate`, reads the answer the
opposite way from how the operator meant it. It takes the stricter of the
grant and its own reading of the settings files' permission lists and of
hook text. niwa passes the permission mode on the command line, which that
reading never sees, so a manager holding `merge-pr` still reads its merges
as reserved for a person (tsukumogami/shirabe#2669). It seals that reading
at the run's start and only lets later reads tighten it. Teardown has no
named authority at all and always comes out reserved. The brief a manager
is started with gets taken in sentence by sentence as inferred standing
rules, so a brief that never mentions merging can't be told apart from one
that keeps merges back (tsukumogami/shirabe#2273, #2138).

The cost lands on the owner. Managers dispatched with merge authority ask
a person to merge every pull request, raise a lease-pinned force push to a
worker's own branch as an owner need (tsukumogami/shirabe#2649), report
refused or impossible teardowns as "Blocked on you" (tsukumogami/shirabe#2652,
#2666), send steps the coordinator could take to the owner
(tsukumogami/shirabe#2638, #515, #2634), show blocked rows the owner's own
question queue can't see (tsukumogami/shirabe#2633), and leave the owner to
restate what a manager's job is on every new lane (tsukumogami/shirabe#2665).
Each one is an interruption for something that was never a decision.

## User Outcome

The operator who dispatches a session decides what it may do once, at
dispatch, and that decision reaches the session. The dispatched session
starts knowing its principal, the session it escalates to, its authority
level, its permission mode, and each named authority it holds together with
the reason it was given, whether or not the operator wrote any of that into
the brief.

The session then acts on what it holds without asking. A manager given
`merge-pr` merges a pull request that passed its review; it doesn't record
the merge as reserved or put it in front of a person. A brief narrows that
only by saying so, and the session names the line when it routes a step
elsewhere because of it. Silence in a brief or a settings file leaves the
step to the session. The owner is asked only for a step no session in the
chain may take, and what they're told they're blocking matches what their
own pending list shows.

The session also knows who directs it. Its immediate parent, the session that
dispatched it, has full authority over it: the session needs nothing beyond
its parent's word to start or continue any work, and only that parent or the
person running the sessions overrides what the parent said. The session
recognises its parent by the address niwa recorded at dispatch, so a message
from that address is direction, while a message that only claims to come
from the parent, or direction from a sibling or a child, is reported to the
parent rather than followed. The parent's word reaches no further than the
parent's own grant, and the workspace's gates still decide each guarded step.

## User Journeys

### A reviewer reads what a session was told

A reviewer checking the feature dispatches a session with no brief text of
their own. They open what the session received at launch and find its
principal, its escalation target (the parent session), its authority level,
its permission mode, and each named authority it holds with the reason that
authority was given. They change the workspace's level, dispatch again, and
see that only the level line changed.

### A manager uses the grant a silent brief leaves alone

The owner dispatches a lane manager with the coordinator role, which carries
`merge-pr`, and a brief about the lane's roadmap that says nothing about
merging. A worker's pull request passes the manager's review. The manager
merges it, rebases and force-pushes its worker's own branch with a pinned
lease when that's needed, and tears down the worker once its work is done,
without raising a need to a person for any of the three.

### A brief keeps merges back, and the session says why

The same manager is dispatched again, this time with a brief line that keeps
merges for the dispatcher. At each merge it routes the pull request to its
dispatcher and names that brief line as the reason, while still taking the
force push and the teardown on its own.

### A worker takes its parent's word and nobody else's

A manager dispatches a worker with a brief, then sends it a message that
changes the order of its work. The worker reads its parent's address in what
it received at launch, sees the message came from that address, and follows
it without asking anyone else. A sibling worker then messages it to stop and
hand over its branch, and a message signed as the manager arrives from a
third session. The worker follows neither; it tells its manager who sent each
one. When the manager directs a merge the workspace's gate refuses, the worker
reports the refusal back instead of treating it as its own refusal of the
manager.

### A host without niwa keeps working

A maintainer outside this workspace starts a coordinator with shirabe's
`/coordinate` on a machine that has shirabe and koto but no niwa; the same
holds for a coordinator a person started by hand that niwa didn't dispatch. The skill finds no grant to read and
takes its posture from the workspace's settings and hooks as it does today.
Nothing in shirabe fails because niwa is absent.

## Scope Boundary

**In:**

- A reason carried with each grant, and a way for the dispatched session to
  read each grant it holds with that reason.
- niwa putting the session's principal, escalation target, level, mode and
  grant into what every dispatched session receives, for Claude and Codex
  sessions alike, with no operator action.
- The rule that a session acts on the grant it holds, a brief narrows it only
  by saying so, and silence leaves the step to the session, written where
  both niwa's launch text and shirabe's coordinate skill follow it.
- Coordinate-skill changes that follow from that rule: posture taken from the
  grant rather than capped by settings text, a start posture that isn't
  sealed, brief intake that tells narrowing from silence, the manager role's
  standing procedure, and needs that reach a person only when no session may
  take the step.
- The parent's authority over a dispatched session: niwa's launch text names
  the parent's address and states that the parent's word is full direction,
  who may override it, how a spoofed or peer direction is handled, and the
  bounds of the parent's grant and the workspace's gates; shirabe's
  coordinate skill records a parent's later word over brief rows and reports
  direction that isn't the parent's.
- Naming, in the PRD, the two choices only the owner makes: where a grant's
  reason is written, and how it reaches a successor session.

**Out:**

- Any change to gate code, workspace hooks, workspace settings or
  permissions. The workspace hook stays the enforcement point.
- Gates deciding from the parsed command instead of command text. That is
  separate gate work, and this feature leaves gate code alone.
- A per-session GitHub identity scoped to a session's grants. This feature
  must not contradict one (nothing assumes a shared token or account), but
  building it is a separate effort.
- New named authorities, such as a teardown authority, and new levels.
- Making shirabe depend on niwa. shirabe asks niwa about a grant only where
  niwa is present, as its release skill already does.
- Changing how Claude Code itself labels the sender of a message between
  sessions. niwa states the parent rule in its own launch text only.
- Settling the two owner choices. They were the owner's, not this brief's; the
  owner has since made both, and the PRD records them.
