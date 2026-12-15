---
schema: design/v1
status: Draft
problem: |
  The bound lookup that `niwa authority check`, the gate hook and `niwa gate
  explain` share builds a bound session's point answers from the level its
  record captured at dispatch and never reads the session's grant. So a point
  named after a grant the session lacks is answered from the level alone, and
  a machine, overlay or workspace level lowered after dispatch never reaches
  the session, although the grant ceiling already does.
upstream: docs/prds/PRD-ag1-check-matches-gate.md
---

# DESIGN: ag1-check-matches-gate

## Status

Draft

## Context and Problem Statement

Every reader of a dispatched session's authority goes through one function
chain in `internal/authority`: `Bind` finds the session's dispatch,
`bindToRecord` reads its record, asks the `BindReader` for the grant as the
policy stands now, and hands both to `CheckBound`, which builds the check
document. `niwa authority check` prints that document. The gate hook builds
its `gate.Binding` from the same document (`BindingFromCheck`), asking for
one point per authority name (`merge-pr`, `close-issue`, `cut-release`), and
`niwa gate explain` does the same. So whatever `CheckBound` answers, all three
answer.

Two things in that chain are behind what the policy says now.

First, the grant. `bindToRecord` replaces the record's stored grant with the
live one (`CurrentGrant`, which keeps each recorded authority only inside the
current grant ceiling and inside what the dispatcher holds now). But
`CheckBound` answers each point with `Decide(point, rec.Level,
rec.LevelSource, ...)`, which looks only at the level. A session holding
`merge-pr` and `close-issue` at the autonomous level is told `decider
session, author exclusion off` for `release`. The gate never shows that
answer to anyone for a session lacking the grant: its verdict table checks
`holds` before it reads the point and refuses with `holds
merge-pr,close-issue; needs cut-release (release)`. The two answers
disagree, and the check's is the wrong one (tsukumogami/niwa#787).

Second, the level. The policy's effective level ceiling (`EffectivePolicy`:
the narrowest of the machine's `[global] authority_level`, the overlay's
`[authority]` level and the workspace's, machine winning ties) is applied
only when a dispatch resolves its record. Afterwards `rec.Level` is fixed.
Lowering the machine to strict leaves a running autonomous session deciding
its own merges, in the check and the gate alike (tsukumogami/niwa#930).

What this design has to answer, carried from the PRD:

- For a bound session, the level used is the stricter of the record's level
  and the current effective level ceiling, read at every lookup; a layer that
  sets no level takes no part, and none set means no narrowing. When the
  ceiling is strictly narrower, `level`, `level_source` and the source of
  every level-answered point name the narrowing layer (`machine`, `overlay`
  or `workspace`, machine first on a tie). When it isn't, output is
  byte-identical to today.
- A point named `merge-pr`, `close-issue` or `cut-release`, or the short
  names `merge`, `close` and `release` (matched exactly, echoed as asked),
  whose authority the live grant doesn't hold, answers decider `person`,
  author exclusion `on`, source `holds <held>; needs <authority>`, in the
  gate's exact words. That source wins over a level narrowing.
- Every other point name, including `teardown`, `observe-unstick` and
  operation names, stays level-only. Held grants answer as today.
- The gate's verdict table is unchanged. `niwa authority show` and `niwa
  authority decide` stay record readers and say so in their help.
- No new vocabulary, no JSON field added or removed, schema
  `niwa.authority.check/v1` unchanged, no new failure mode, nothing wider.

## Decision Drivers

- **One lookup, every reader.** The check, the gate hook and gate explain
  must not be able to disagree about a bound session, so the fix belongs
  where they already meet, not in each caller.
- **The gate's words, once.** The not-held answer must use the gate's text
  byte for byte. `internal/authority` can't import `internal/gate` (the gate
  imports authority), so the text needs one owner both can use.
- **No new failure mode.** `bindToRecord` already loads the authority policy
  to resolve the grant, and fails the lookup when it can't. Reading the level
  ceiling must not add a second load that can fail differently or see a
  different file.
- **Byte-identical when nothing narrows.** The unnarrowed path is covered by
  existing tests and read by shirabe's scripts; it must not shift a byte.
- **Small, reviewable change.** The fix should land as one pull request in
  the existing packages, with no new package and no change to the record
  format.
- **The non-authority points stay level-only.** `observe-unstick` and
  `teardown` are asked of this lookup by the observer and by callers; mapping
  them to an authority would change their answers.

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
