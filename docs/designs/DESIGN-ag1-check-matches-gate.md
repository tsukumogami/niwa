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

### Decision 1: Where the live level is applied

Resolved inline.

A bound session's level has to be narrowed by the current effective level
ceiling for every reader at once: the check, the gate hook, gate explain and
the observer's observe-unstick lookup. They all reach `CheckBound` through
`bindToRecord`, which already re-resolves the grant from the live policy and
fails the lookup when that policy can't load.

Key assumptions:

- The CLI reader answers the level ceiling from the same `loadPolicy` and
  `EffectivePolicy` it uses for the grant, so a policy that loads for one
  loads for the other.
- `EffectivePolicy`'s tie rule (machine, then overlay, then workspace) is the
  one the PRD asks for.
- Levels order autonomous, supervised, strict, so `Narrower` is the maximum.

#### Chosen: Narrow the record in bindToRecord from a new BindReader.LevelCeiling

`BindReader` gains `LevelCeiling(root string) (Level, Layer, error)`, beside
`Grant`. `bindToRecord` calls it after `Grant` and, when the ceiling is
strictly stricter than `rec.Level`, sets `rec.Level` and `rec.LevelSource` to
the ceiling and its layer before calling `CheckBound`. Every level-answered
point, the `level` line and the gate's level-settled reason then read the
narrowed level with no other change. When the ceiling isn't stricter the
record is passed through untouched, so the output is byte-identical. An
error from `LevelCeiling` fails the lookup the way an error from `Grant` does.

#### Alternatives Considered

- **Narrow in each CLI caller after Bind.** Three call sites in `internal/cli`
  would each repeat the rule, and observe-unstick, which calls `Bind` too,
  would be missed. Rejected: it reintroduces the per-reader drift this fix
  removes.
- **Pass the policy into CheckBound.** `CheckBound` would take a policy only
  for one field, and its tests and the record-unusable path would need one
  too. Rejected as a wider signature change for the same effect.
- **Re-resolve only in the gate.** The check would keep answering from the
  record and disagree with the gate, the failure #787 reports. Rejected.
- **Return the level from Grant.** Changing `Grant`'s signature touches every
  fake for no gain over a sibling method. Rejected.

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
  `r.LevelCeiling(inst.WorkspaceRoot)`; when the returned level is stricter
  than `rec.Level`, sets `rec.Level, rec.LevelSource` to it and its layer.
- `internal/authority/bind.go`, `BindReader`: new method `LevelCeiling(root
  string) (Level, Layer, error)`, documented as the current effective level
  ceiling and the layer that set it, with no narrowing (autonomous) when no
  layer sets a level.
- `internal/cli/authority_check.go`, `cliBindReader.LevelCeiling`: loads the
  policy through `loadPolicy` and returns `EffectivePolicy(p).LevelCeiling`
  and `LevelCeilingSource`. When no layer sets a level, `EffectivePolicy`
  returns autonomous from `built-in`, which is never stricter than a record,
  so nothing is narrowed.
- `internal/authority/vocab.go`: `PointAuthority(name)` (the six-name table)
  and `NotHeldText(held, a)`.
- `internal/authority/check.go`, `CheckBound`: for each point, a not-held
  mapped point answers `CheckPoint{Point: p, Decider: "person",
  AuthorExclusion: "on", Source: NotHeldText(held, a)}`, where `held` is the
  known authorities of `rec.Grant` in grant order; every other point is
  `PointAnswer(Decide(...))` as today.
- `internal/gate/reasons.go`, `notHeldReason`: built from
  `authority.NotHeldText`.
- Help text: `niwa authority check` (`authority_check.go`), `niwa authority
  show` and `niwa authority decide` (`authority_show.go`), and
  `docs/guides/authority-grants.md`.
- Test fakes implementing `BindReader` gain `LevelCeiling`, returning
  autonomous from `built-in` unless a test sets it.

### Key Interfaces

```go
// BindReader, new method.
LevelCeiling(root string) (Level, Layer, error)

// vocab.go
func PointAuthority(name string) (Authority, bool)
func NotHeldText(held []Authority, a Authority) string
```

`PointAuthority` matches names exactly: `Release`, `merges` and
`release-create` don't map. `NotHeldText` renders an empty list as `none`
and joins with commas and no spaces, which is what the gate's
`authorityList` does today.

### Data Flow

1. A reader calls `Bind(sessionID, inst, points, reader)`.
2. `bindToRecord` reads the record, replaces `rec.Grant` with the live grant,
   and narrows `rec.Level` from `LevelCeiling` when the ceiling is stricter.
3. `CheckBound` builds the document: `level` and `level_source` from the
   narrowed record, the grant list from the live grant, and each point either
   from the not-held branch or from `Decide` at the narrowed level.
4. `niwa authority check` prints the document. The gate hook and gate explain
   build `gate.Binding` from it: `Held` from the grant, `Points` keyed by
   authority name, `Level` from the narrowed level. The verdict table checks
   `Held` first and refuses with `NotHeldText(...) + " (kind)"`. For a held
   authority it reads the point, which now carries the narrowed decider, and
   the level-settled reason names the narrowed level.

## Implementation Approach

### Phase 1: Live level in the bound lookup

Add `BindReader.LevelCeiling`, implement it on `cliBindReader`, narrow in
`bindToRecord`, and update the test fakes. Add tests for lowering through the
machine, overlay and workspace, for the tie rule, for raising, and for the
record-level by machine-level matrix. Add a gate test showing `gh pr merge`
denied with `level strict; merge-pr settled by person` after the machine is
lowered.

Deliverables:
- `internal/authority/bind.go`, `internal/cli/authority_check.go`, fakes in
  `internal/authority` and `internal/cli` tests.

### Phase 2: Not-held grant points

Add `PointAuthority` and `NotHeldText`, use them in `CheckBound`, and rebuild
the gate's `notHeldReason` on `NotHeldText`. Add tests for each not-held
case the PRD lists (including the out-of-order grant and the
dispatcher-narrowed grant), the short names, the near-miss names, the
not-held-and-narrowed case, and gate explain agreeing with the hook.

Deliverables:
- `internal/authority/vocab.go`, `internal/authority/check.go`,
  `internal/gate/reasons.go`, their tests.

### Phase 3: Help and guide

Rewrite the help of `niwa authority check`, `show` and `decide`, and the
three passages in `docs/guides/authority-grants.md` the PRD names.

Deliverables:
- `internal/cli/authority_check.go`, `internal/cli/authority_show.go`,
  `docs/guides/authority-grants.md`.

The three phases fit one pull request; phase 2 doesn't depend on phase 1's
code, only on landing in the same release so the check and gate change
together.

## Security Considerations

This change sits on an authorization path: the gate hook decides gated
commands from the bound lookup's answer. It downloads and runs nothing, adds
no dependency, and exposes nothing new; the not-held source names authorities
the same document already lists in its grant.

**Widening by mistake.** The main risk is a bug that makes a session wider,
for instance replacing the record's level with a looser ceiling. The record
is replaced only when the ceiling is strictly stricter, using the existing
`Narrower`, and a test over every record level and every machine level
asserts no answer's decider becomes `session` where it wasn't before.

**Disagreeing held lists.** If the check's held list differed from the
gate's, the check could misreport. It can't widen the gate, which checks
`holds` itself, but it would bring back the disagreement this design removes.
The check builds its list from the same live grant `BindingFromCheck` reads,
known authorities only, in grant order, and tests compare the check's source
with the gate's reason for the same session.

**Failing closed.** A configuration that can't load, including one with an
unknown level value, already fails the bound lookup: the check exits 1 and the
gate denies. Reading the level ceiling goes through the same loader, so it
fails in the same place and the same way.

**Timing.** The policy can change between a check and a gated command. The
gate re-reads it on every decision, so its verdict is the authoritative one
at the moment of the command, and the check is advisory. A session that can
write a configuration layer can only narrow itself with it: raising a level
never widens a record.

## Consequences

### Positive

- The check, the gate hook, gate explain and observe-unstick answer a bound
  session from the same live grant and the same live level, by construction.
- A lowered machine, overlay or workspace level reaches running sessions on
  their next lookup, matching how the grant ceiling already behaves.
- The not-held text has one owner, so the check and the gate can't drift.

### Negative

- `niwa authority decide` and `niwa authority show` still answer from the
  record, so after a lowering they disagree with the check.
- A caller that used `merge`, `close` or `release` as a free-form point name
  gets a narrower answer for a session lacking the grant.
- When the policy isn't cached, the lookup loads it twice, once for the
  grant and once for the level.

### Mitigations

- The help of `show` and `decide` says they print the record and names
  `niwa authority check` as the answer the gate gives.
- The new answer is only ever narrower, and matches what the gate already
  did for those names.
- Both loads read the same files through the same loader and fail the same
  way; the gate's own path reuses its loaded policy.
