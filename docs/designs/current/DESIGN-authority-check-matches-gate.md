---
schema: design/v1
status: Current
problem: |
  The bound lookup that `niwa authority check`, the gate hook and `niwa gate
  explain` share builds a bound session's point answers from the level its
  record captured at dispatch and never reads the session's grant. So a point
  named after a grant the session lacks is answered from the level alone, and
  a machine, overlay or workspace level lowered after dispatch never reaches
  the session, although the grant ceiling already does.
decision: |
  Fix both issues in the bound lookup the check, gate hook, gate explain and
  observe-unstick share. `bindToRecord` narrows the record's level to the
  current effective level ceiling (the existing `NoRecordLevel`) when that is
  stricter, from the same policy load as the grant. `CheckBound` answers a
  point named `merge-pr`, `close-issue`, `cut-release`, `merge`, `close` or
  `release` whose authority the live grant lacks as person, author exclusion
  on, with the gate's `holds ...; needs ...` text, which moves into
  `internal/authority` so the gate reuses it. The gate's verdict table is
  unchanged.
rationale: |
  The lookup is the only place every reader meets, so fixing it there makes
  disagreement impossible by construction rather than by keeping callers in
  step. Reusing `NoRecordLevel` avoids an interface change, one load keeps the
  grant and level on one snapshot, and a shared text helper avoids an import
  cycle and a second copy of the gate's words. For #787 the check moves to the
  gate; for #930 both move together.
upstream: docs/prds/PRD-authority-check-matches-gate.md
decision_provenance: inline-resolved
---

# DESIGN: authority check matches the gate

## Status

Current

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
  operation names, stays level-only. Held grants answer as today, apart from the narrowed level.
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
  to resolve the grant, and fails the lookup when it can't. The level ceiling
  must come from that same load, so it can't fail differently or see a
  different file state than the grant.
- **Byte-identical when nothing narrows.** The unnarrowed path is covered by
  existing tests and read by shirabe's scripts; it must not shift a byte.
- **Small, reviewable change.** The fix should land as one pull request in
  the existing packages, with no new package and no change to the record
  format.
- **The non-authority points stay level-only.** `observe-unstick` and
  `teardown` are asked of this lookup by the observer and by callers; mapping
  them to an authority would change their answers.

## Considered Options

### Decision 1: Where the live level is applied

Resolved inline.

A bound session's level has to be narrowed by the current effective level
ceiling for every reader at once: the check, the gate hook, gate explain and
the observer's observe-unstick lookup. They all reach `CheckBound` through
`bindToRecord`, which already re-resolves the grant from the live policy and
fails the lookup when that policy can't load.

Key assumptions:

- `NoRecordLevel` returns `EffectivePolicy(policy).LevelCeiling` and its
  source, from the same `loadPolicy` the grant uses.
- `EffectivePolicy`'s tie rule (machine, then overlay, then workspace) is the
  one the PRD asks for.
- Levels order autonomous, supervised, strict, so `Narrower` is the maximum.

#### Chosen: Narrow the record in bindToRecord from the existing NoRecordLevel, on one policy load

`BindReader` already has `NoRecordLevel(dir) (Level, Layer, error)`, which
the not-dispatched path uses and which `authcheck.BindReader` answers with
`BuildPolicyReport(policy).NoFlagLevel` and its source, that is
`EffectivePolicy(policy).LevelCeiling` and `LevelCeilingSource`. That is
exactly the ceiling this design needs, so no new interface method is added.
`bindToRecord` calls `r.NoRecordLevel(inst.WorkspaceRoot)` after `r.Grant`
and, when the returned level is strictly stricter than `rec.Level`, sets
`rec.Level` and `rec.LevelSource` to it and its layer (both already `Level`
and `Layer`, so no conversion) before calling `CheckBound`. When it isn't
stricter the record passes through untouched, so the output is
byte-identical. An error fails the lookup the way an error from `Grant` does.

To keep the grant and the level on one snapshot, `authcheck.BindReader`
loads the policy at most once per lookup. The gate already builds its reader with the
policy it loaded (`gateBindReader` in `internal/cli/gate.go` passes
`authcheck.BindReader{Policy: p}`); the check's reader, built by `NewBindReader`
in `internal/authcheck`, gets a per-lookup memo, so `Grant` and
`NoRecordLevel` read the same loaded policy.

#### Alternatives Considered

- **A new `BindReader.LevelCeiling` method.** Same value as `NoRecordLevel`
  under a second name, and every `BindReader` implementer (the CLI reader and
  the fakes in `bind_test.go` and `gate_test.go`) would need it. Rejected once
  the existing method was found to return the same ceiling.
- **Narrow in each CLI caller after Bind.** Three call sites in `internal/cli`
  would each repeat the rule, and observe-unstick, which calls `Bind` too,
  would be missed. Rejected: it reintroduces the per-reader drift this fix
  removes.
- **Pass the policy into CheckBound.** `CheckBound` would take a policy only
  for one field, and its tests and the record-unusable path would need one
  too. Rejected as a wider signature change for the same effect.
- **Re-resolve only in the gate.** The check would keep answering from the
  record and disagree with the gate, the failure #787 reports. Rejected.

### Decision 2: How the not-held point answer is produced

Resolved inline.

Points named after a grant, or one of the three short names, must answer
`person`, author exclusion `on`, source `holds <held>; needs <authority>`
when the live grant lacks the authority, in the gate's exact text.
`internal/gate` imports `internal/authority`, so the reverse import is a
cycle.

Key assumptions:

- `rec.Grant`, as `bindToRecord` sets it, is the grant the gate's `Held` list
  is built from (`BindingFromCheck`: grant order, known authorities only).
- No caller relies on `merge`, `close` or `release` staying level-only for a
  session that lacks the matching grant.

#### Chosen: A closed name table and a shared text helper in authority

`internal/authority/vocab.go` gains `PointAuthority(name string) (Authority,
bool)`, an exact-match table of six names: `merge-pr`, `close-issue`,
`cut-release`, and `merge`, `close`, `release` mapped to them. It also gains
`NotHeldText(held []Authority, a Authority) string`, which returns `holds
<held, comma-joined, or none>; needs <a>`. `CheckBound` asks `PointAuthority`
for each point; when it maps and the authority isn't in the known-held list,
the point answers `person`, `on`, `NotHeldText(...)`, keeping the point name
as asked. Otherwise it calls `Decide` as today. The gate's `notHeldReason`
becomes `NotHeldText(held, a) + " (" + kind + ")"`, so the text has one owner.

#### Alternatives Considered

- **Put the rule in the gate and call it from the check.** Import cycle.
  Rejected.
- **Copy the gate's text into authority.** Two copies of one string drift,
  which is what the issue is about. Rejected.
- **Map operation names through the workspace's gate policy.** Needs the gate
  policy in the check's path, and an operation mapped to a fixed verdict has
  no decider to report. Rejected in the PRD as well.

## Decision Outcome

Both fixes land in the bound lookup, which is the only place the check, the
gate hook, gate explain and observe-unstick meet. `bindToRecord` narrows the
record's level from the live ceiling (issue #930), and `CheckBound` answers
not-held grant points from the live grant (issue #787). The gate needs one
edit, to take its not-held text from authority, and its verdict table doesn't
move.

Which side moves for each issue: for #787 the check moves to the gate. The
gate already refuses a not-held grant with `holds ...; needs ...`; the check
now answers `person` with that same text. For #930 both move together. The
shared lookup narrows the level, so the check's `level` line and point answers
and the gate's level-settled verdicts change at the same moment.

Narrowing applies only on the bound path. A not-dispatched session already
answers from `NoRecordLevel`, the live level, and a record-unusable session
already answers strict.

The two choices compose without conflict. Decision 1 changes only `rec.Level`
and `rec.LevelSource`, and Decision 2 reads only `rec.Grant` and the point
name. A not-held point keeps its grant source even when the level is also
narrowed, because Decision 2's branch runs before `Decide`.

## Solution Architecture

### Overview

The change is two small additions to the bound lookup and one reuse in the
gate. Nothing about how a session binds, how its record is stored, or how
the gate chooses a verdict changes.

### Components

- `internal/authority/bind.go`, `bindToRecord`: after `r.Grant`, calls
  `r.NoRecordLevel(inst.WorkspaceRoot)`; when the returned level is stricter
  than `rec.Level`, sets `rec.Level, rec.LevelSource` to it and its layer.
  `BindReader`'s interface doesn't change; the comment on `NoRecordLevel`
  gains that the bound path narrows with it too.
- `internal/authcheck/bind.go`, `BindReader`: when built without a
  policy, it memoizes the first `loadPolicy` result per directory for the
  life of the reader, so `Grant` and `NoRecordLevel` in one lookup share one
  load and one error. `EffectivePolicy` returns autonomous from `built-in`
  when no layer sets a level; that is never stricter than a record, so
  nothing is narrowed. The loader already rejects a level value outside
  `autonomous`, `supervised` and `strict`, so no unknown level reaches the
  comparison.
- `internal/authority/vocab.go`: `PointAuthority(name)` (the six-name table),
  `KnownHeld(grant []GrantEntry) []Authority` (the grant's known
  authorities in grant order) and `NotHeldText(held, a)`.
- `internal/authority/check.go`, `CheckBound`: for each point, a mapped point
  whose authority isn't in `KnownHeld(rec.Grant)` answers
  `CheckPoint{Point: p, Decider: "person", AuthorExclusion: "on", Source:
  NotHeldText(held, a)}`, with `p` as asked and nothing of `p` in the source;
  every other point is `PointAnswer(Decide(...))` as today.
- `internal/gate/decide.go`, `BindingFromCheck`: builds `Held` with
  `authority.KnownHeld`'s rule over the document's grant, so the check and
  the gate use one definition of the held list.
- `internal/gate/reasons.go`, `notHeldReason`: `authority.NotHeldText(held,
  a) + " (" + kind + ")"`.
- Help text: `niwa authority check` (`authority_check.go`), `niwa authority
  show` and `niwa authority decide` (`authority_show.go`), and
  `docs/guides/authority-grants.md`.

### Key Interfaces

```go
// vocab.go
func PointAuthority(name string) (Authority, bool)
func KnownHeld(grant []GrantEntry) []Authority
func NotHeldText(held []Authority, a Authority) string
```

`PointAuthority` matches names exactly: `Release`, `merges` and
`release-create` don't map. `NotHeldText` renders an empty list as `none`
and joins with commas and no spaces, which is what the gate's
`authorityList` does today. The JSON encoder escapes every string it writes,
as it does now.

### Data Flow

1. A reader calls `Bind(sessionID, inst, points, reader)`.
2. `bindToRecord` reads the record, replaces `rec.Grant` with the live grant,
   and narrows `rec.Level` from `NoRecordLevel` when the ceiling is stricter,
   both from one policy load.
3. `CheckBound` builds the document: `level` and `level_source` from the
   narrowed record, the grant list from the live grant, and each point either
   from the not-held branch or from `Decide` at the narrowed level.
4. `niwa authority check` prints the document. The gate hook and gate explain
   build `gate.Binding` from it: `Held` from the grant, `Points` keyed by
   authority name, `Level` from the narrowed level. The verdict table checks
   `Held` first and refuses with `NotHeldText(...) + " (kind)"`, never
   reading the point for a not-held authority. For a held authority it reads
   the point, which now carries the narrowed decider, and the level-settled
   reason names the narrowed level.

## Implementation Approach

### Phase 1: Live level in the bound lookup

Narrow in `bindToRecord` from `NoRecordLevel`, and memoize the policy load in
the check's `authcheck.BindReader`. Add tests for lowering through the machine,
overlay and workspace, for both tie orders, for raising, and for every
record level against every machine level. Add gate tests showing `gh pr
merge` denied with `level strict; merge-pr settled by person` after the
machine is lowered, and a policy that fails to load denying.

Deliverables:
- `internal/authority/bind.go`, `internal/cli/authority_check.go`, tests in
  `internal/authority/bind_test.go`, `internal/cli/gate_test.go` and the
  check's tests.

### Phase 2: Not-held grant points

Add `PointAuthority`, `KnownHeld` and `NotHeldText`, use them in
`CheckBound`, build the gate's `Held` with `KnownHeld`, and rebuild
`notHeldReason` on `NotHeldText`. Add tests for each not-held case the PRD
lists (including the out-of-order grant and the dispatcher-narrowed grant),
the short names, the near-miss names, the not-held-and-narrowed case, the
gate's verdict for a not-held authority being the same whatever the point
answer says, and gate explain agreeing with the hook.

Deliverables:
- `internal/authority/vocab.go`, `internal/authority/check.go`,
  `internal/gate/decide.go`, `internal/gate/reasons.go`, their tests.

### Phase 3: Help and guide

Rewrite the help of `niwa authority check`, `show` and `decide`, and the
three passages in `docs/guides/authority-grants.md` the PRD names, adding a
warning in the guide that `show` and `decide` print the record and can be
wider than the gate after a lowering.

Deliverables:
- `internal/cli/authority_check.go`, `internal/cli/authority_show.go`,
  `docs/guides/authority-grants.md`.

The three phases fit one pull request. Phase 2 doesn't depend on phase 1's
code; they ship together so the check and the gate change in one release.

## Security Considerations

This change sits on an authorization path: the gate hook decides gated
commands from the bound lookup's answer. It downloads and runs nothing, adds
no dependency, and exposes nothing new; the not-held source names authorities
the same document already lists in its grant, and the point name as asked is
never written into a source.

**Widening by mistake.** The main risk is a bug that makes a session wider,
for instance replacing the record's level with a looser ceiling. The record
is replaced only when the ceiling is strictly stricter. Tests cover every
record level against every machine level, lowering through the overlay and
the workspace, both tie orders and the not-held-and-narrowed case, and assert
that no answer's decider becomes `session` where it wasn't before.

**Disagreeing held lists.** If the check's held list differed from the
gate's, the check could misreport. That can't widen the gate, which checks
`holds` itself and never reads a not-held authority's point, and a test pins
that the gate's verdict for a not-held authority doesn't change with the
point answer. Both sides build the list with one function, `KnownHeld`.

**Failing closed, on one snapshot.** A configuration that can't load,
including one with a level value the loader doesn't know, already fails the
bound lookup: the check exits 1 and the gate denies. The level ceiling comes
from the same load as the grant, so the two can't come from different file
states, and a test pins that a failed load denies.

**Timing and self-editing.** The policy can change between a check and a
gated command. The gate re-reads it on every decision, so its verdict is the
authoritative one at the moment of the command. A session that can write a
configuration layer can't widen itself with it: raising or removing a level
leaves the ceiling at or below the record, and the record's level then
applies unchanged.

**Residual risk.** After a lowering, `niwa authority show` and `niwa
authority decide` still print the record, which can read wider than the gate.
That is accepted here because moving them would change what they are (record
readers, which later work on changing a running session's authority will
revisit). Their help and the guide
say so and point to `niwa authority check`. The three short names change
meaning for a session lacking the grant; shirabe's merge, release and posture
scripts check the grant before reading a point, so none relied on the old
answer.

## Consequences

### Positive

- The check, the gate hook, gate explain and observe-unstick answer a bound
  session from the same live grant and the same live level, by construction.
- A lowered machine, overlay or workspace level reaches running sessions on
  their next lookup, matching how the grant ceiling already behaves.
- The not-held text and the held list each have one owner, so the check and
  the gate can't drift.
- No `BindReader` method is added; the bound path reuses the one the
  not-dispatched path already calls.

### Negative

- `niwa authority decide` and `niwa authority show` still answer from the
  record, so after a lowering they disagree with the check.
- A caller that used `merge`, `close` or `release` as a free-form point name
  gets a narrower answer for a session lacking the grant.
- The check's reader gains a small memo it didn't need before.

### Mitigations

- The help of `show` and `decide` and the guide say they print the record
  and name `niwa authority check` as the answer the gate gives.
- The new answer is only ever narrower, and matches what the gate already did
  for those names; shirabe's readers check the grant first.
- The memo lives for one lookup and mirrors what the gate's reader already
  does with its preloaded policy.

