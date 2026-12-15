---
schema: brief/v1
status: Draft
problem: |
  niwa gives two answers about what a dispatched session may do: the one
  `niwa authority check` prints and the one the gate hook enforces. They can
  disagree, so a session or its coordinator can be told an action is the
  session's to decide and then have the gate refuse it.
outcome: |
  Whatever `niwa authority check` says a session decides, the gate lets it do,
  and whatever the gate refuses, the check already said the session doesn't
  decide, including right after the machine's level is lowered while the
  session runs.
---

# BRIEF: ag1-check-matches-gate

## Status

Draft

## Problem Statement

A dispatched session, and the coordinator above it, find out what the session
may do by asking `niwa authority check`. The gate hook then decides, on every
gated command, whether the session may actually run it. Both are meant to read
the same facts: the session's grant, its level, and the workspace and machine
policy. Today they read them differently in two places, and in both the check
says more than the gate allows.

The first is the grant. A point answer comes from the session's level alone
and never looks at what the session holds. A session dispatched with
`merge-pr` and `close-issue`, at a level that lets it decide, asked
`niwa authority check --point release` and was told it decides the release.
Its coordinator read that as permission and sent it to cut one. The gate then
refused `gh release create` because the session doesn't hold `cut-release`.
Two sessions spent a release attempt on an action the gate was always going to
refuse, and which of niwa's two answers to trust was left to the agents'
judgement.

The second is the level. When the machine owner narrows the machine's grant
ceiling, running sessions follow at once: the gate and the check both work out
the grant from the ceiling as it stands now. The machine's level isn't treated
that way. A session's level is the one its record captured at dispatch, so
setting the machine's level to strict leaves every running autonomous session
autonomous. A session holding `merge-pr` keeps merging on its own after the
owner has said a person must decide. Here the check and the gate agree with
each other, but both answer from a level the machine no longer allows, and
lowering the level does less than lowering the ceiling, which breaks the rule
that a session never runs wider than the policy over it.

## User Outcome

A coordinator or a dispatched session that asks `niwa authority check` about an
action the gate checks gets an answer the gate will honor. When the session
doesn't hold the grant the gate needs for that action, the check doesn't call
it the decider, and the answer names the grant that's missing in the same words
the gate's refusal uses. Nobody has to reconcile two answers, and no attempt is
spent on an action the gate was going to refuse.

A machine owner who lowers the machine's level gets the same effect from it as
from lowering the ceiling: every session already running answers to the new
level on its next check and its next gated command, with no new dispatch.
Raising the machine's level does nothing for a running session; it never runs
wider than its own record.

The answers stay in the words niwa's gate and shirabe's readers already parse,
so the scripts that read the check keep working and simply get the right
answer.

## User Journeys

### 1. Coordinator asks before sending a worker to release

A coordinator wants a release cut and has a dispatched worker that holds
`merge-pr` and `close-issue`. Before telling it to go, the coordinator runs
`niwa authority check --point release` for the worker's session. The answer
says the worker doesn't decide the release and that it doesn't hold
`cut-release`. The coordinator routes the release to a person, or to a session
that holds the grant, instead of spending the worker's attempt.

### 2. Worker tries the action anyway

The same worker, without asking first, runs `gh release create --draft`. The
gate refuses it, and the reason it gives names the same missing grant the check
names. Whichever of the two answers the worker or its coordinator read first,
the other one agrees.

### 3. Owner tightens the machine while sessions run

A machine owner has several autonomous sessions running, one of them holding
`merge-pr`. Something goes wrong and the owner sets the machine's level to
strict. The next `niwa authority check --point merge-pr` for that session names
a person as the decider, and the session's next merge waits for a person. The
owner didn't re-dispatch anything or touch any session's record.

### 4. Owner relaxes the machine

Later the owner sets the machine's level back to autonomous. A session
dispatched under a supervised record stays supervised: the check and the gate
both answer from the record, because raising the machine's level never widens
a session past what it was dispatched with.

## Scope Boundary

**IN:**

- Point answers from `niwa authority check` for points that correspond to an
  action the gate checks against a named authority, made to agree with the
  gate's verdict for that session, and saying which grant is missing when that
  is the reason.
- The machine's current level applied on every gate decision and every
  `niwa authority check` answer for a bound session (and so in `niwa gate
  explain`, which decides through the same lookup), taken as the stricter of
  it and the record's level, the same way the machine ceiling already narrows
  the grant.
- Tests covering both directions of the level change and the missing-grant
  answer, and the existing words in the check's output (decider, author
  exclusion, and the gate's own reason wording) as the only vocabulary used.

**OUT:**

- Changing a running session's grants or level record, or giving a session
  more than it was dispatched with. Re-granting a running session is separate
  work.
- Dispatching between peer sessions, and passing a session's authority on to
  another. Both are later work on the same authority model.
- New point names, a new decider, or any new output vocabulary. The check
  answers in the words its readers already accept.
- Changes to what the gate decides for a session that holds the grant. The
  gate's verdict table stays as it is; this aligns the check with it and makes
  both follow the machine's level.
- Undispatched sessions' answers, which already read the machine's level live.

## Open Questions

- Whether a free-form point name such as `release`, which isn't an authority
  name, should be read as the authority the gate maps that action to, or
  answered as today with the missing grant named only for authority-named
  points. The PRD settles which names count.
