---
schema: design/v1
status: Draft
problem: |
  niwa caps every dispatched child by what its dispatcher holds, at dispatch
  and again on every read of the child's held set, and that one cap is the only
  path by which a child can get a named authority. A coordinator that should
  let its workers merge therefore has to hold merge-pr itself. Giving a
  session the right to pass a named authority on without holding it means
  splitting "what this session holds" from "what its children may hold" in the
  record, in the dispatch cap and in the live lineage walk, without any reader
  that exists today, an older niwa included, counting the new right as held.
upstream: docs/prds/PRD-pass-on-authority.md
---

# DESIGN: Passing on an authority without holding it

## Status

Draft

## Context and Problem Statement

A session's authority lives in its authority record, which niwa writes in two
copies: the instance copy at `<instance>/.niwa/authority.json`, which the
gate, `niwa authority check` and `niwa authority show` read for the session
itself, and the workspace-root copy at
`.niwa-lineage-authority/<dispatch-id>.json`, which `RewriteAuthorityRecord`
reads under its lock and writes first. The record's `grant` member lists the
named authorities the session was given, each with its sources (`dispatch`,
`root-share:<origin>`, `role:<name>`).

What a session holds is never read from its record alone. `grantResolver` in
`internal/cli/grant_resolve.go` walks the lineage store up through each
dispatcher, reads the dispatcher's record, resolves its held set the same way,
and intersects the results into a `DispatcherCap`. `authority.CurrentGrant`
then keeps only the grant entries inside the live ceiling and inside that cap.
The same resolver feeds the gate and `check` (through `authority.Bind`),
`show`'s "held now" line, the dispatch-time never-wider check
(`callerCap` and `authority.CapByDispatcher`), and the bounds of
`niwa authority change` (`changerShare`, `dispatcherShare`). When the walk
can't establish a child's dispatchers, it falls back to
`authority.RecordedHeld`, the child's own record capped by the ceiling.

That walk uses one function, `held(id)`, for two questions: what dispatch `id`
holds, and what a child of `id` may hold. Today they have the same answer, so
a child can never hold an authority its dispatcher doesn't. The feature needs
them to differ for the authorities a person has given the dispatcher the right
to pass on. The technical problem is to carry that right in the record, count
it only where a child is being capped, keep it out of every held answer, and
make the rest of the requirements hold:

- **It is never held.** A session with the right for `merge-pr` and no grant
  of it gets the same held answer, decider and verdict from the gate,
  `check`, `decide`, `niwa list --json` and its authority block as a session
  without the right. Only `show` and `check` add a statement that it may pass
  the authority on.
- **Named authorities only, given only by a person.** The right covers names
  such as `merge-pr`, `close-issue` and `cut-release`, never the level or tool
  servers. `niwa dispatch` and `niwa authority change` accept it only from a
  caller placed as a person at a terminal; an identified session is refused
  with a new reason, `person-only`, after the existing caller checks
  (`caller-unplaced`, `self-change`, `not-dispatcher`).
- **Bounded at the time it's given and again on every read.** It must sit
  inside the effective grant ceiling (`past-ceiling` in place, the existing
  outside-the-grant-ceiling refusal at dispatch) and inside what the carrier's
  own dispatcher holds, or the root share for a carrier with no dispatcher
  (`past-dispatcher`). Every read re-caps it by the current ceiling and the
  carrier's dispatchers.
- **One hop.** A child that got an authority through the right holds it like
  any other child and has no right of its own. What it gives its own children
  is decided by the existing never-wider rule against what it holds.
- **Removal reaches the children.** Removing the right, or the ceiling or the
  carrier's dispatcher dropping it, makes every child that held the authority
  only through the right read as not holding it on its next read, with no
  write to the child. On any path where a child's held set is computed
  without its dispatchers (missing or malformed lineage, dispatcher record
  unreadable at both copies, carrier retired), an authority it got through
  the right is not held.
- **Older readers read nothing.** The latest release before this feature
  (v0.57.0 when the requirements were written) must read the carrier's record
  as valid, holding nothing and passing nothing, must read a child as holding
  no more than this release does, and must keep the right's bytes when it
  rewrites the record.
- **Root copy only.** The right is honoured only as the workspace-root copy
  carries it; the instance copy is one the session can edit.
- **Not from roles or the root share; not on reviews.** This feature gives the
  right only through a person's dispatch or change. A review `niwa watch`
  stages carries none.

Every write goes through `RewriteAuthorityRecord`, and the record stays
advisory: this changes what the record says and who may give what, not what
stops a session that ignores it.

## Decision Drivers

- **No existing reader may count the right as held.** `CurrentGrant`,
  `RecordedHeld`, `HeldAuthorities`, the gate's binding and v0.57.0's frozen
  copies of them must all leave it out. This rules out anything that puts the
  right into `grant` with a known source.
- **Older niwa on the same host fails narrow.** A record shape v0.57.0 reads
  as malformed refuses lookups and dispatches; one it reads as wider breaks
  the never-wider promise. The shape has to land between those: valid,
  narrower.
- **One resolver, two answers.** The gate, `check`, dispatch, `show` and
  `change` all go through `grantResolver`. The split between "holds" and "may
  give a child" belongs there, once, rather than in each caller.
- **Revocation without touching children.** The live walk already re-reads
  dispatchers on every read; the design should ride it rather than add a
  propagation step.
- **The fallback must not widen.** `RecordedHeld` is safe today only because a
  child's record was never wider than its dispatcher at dispatch. A passed
  authority breaks that, so the fallback needs a way to tell it apart.
- **The instance copy is session-writable.** Anything that widens a child has
  to come from the root copy, following `authority change`, which already
  checks the target against the root copy for this reason.
- **Small, additive record change.** Record v1 grows only by optional members
  and new source kinds; the schema version doesn't move.
- **Familiar command surface.** The flags and refusal words should read like
  `--grant`, `--add`/`--remove` and the existing refusal reasons in
  `internal/clidoc/reasons.go`.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
