---
schema: prd/v1
status: Draft
problem: |
  niwa answers "may this dispatched session do X?" twice: `niwa authority
  check` reports who decides each point, and the gate hook enforces a verdict
  on every gated command. The check's point answers ignore the session's grant,
  and both answers use the level recorded at dispatch rather than the level the
  machine allows now, so a session can be told it decides an action the gate
  refuses, and lowering the machine's level doesn't reach running sessions.
goals: |
  For every dispatched session, the check's answer and the gate's verdict
  agree: a point the gate would refuse for a missing grant is never answered
  as the session's to decide, and names the missing grant in the gate's words;
  and both narrow at once when the machine's (or workspace's) level is lowered,
  never widening past the session's record when it is raised.
upstream: docs/briefs/BRIEF-ag1-check-matches-gate.md
source_issue: 787
---

# PRD: ag1-check-matches-gate

## Status

Draft

## Problem Statement

A dispatched session, and the coordinator above it, learn what the session may
do by asking `niwa authority check`. The gate hook decides on every gated
command whether the session may actually run it. Both read the session's
authority record, the grant resolved against the current policy, and the
workspace and machine configuration. They disagree in two places, and in both
the check reports more than the gate allows.

First, a point answer for a bound session comes from the session's level alone
and never reads the grant. A session dispatched with `merge-pr` and
`close-issue` at the autonomous level asked `niwa authority check --point
release` and was told "decider session, author exclusion off". Its coordinator
sent it to cut a release, and the gate refused `gh release create --draft`
because the session doesn't hold `cut-release`. Two sessions spent an attempt
on an action the gate was always going to refuse (tsukumogami/niwa#787).

Second, the level. The grant is resolved live: narrowing the machine's grant
ceiling narrows running sessions at once, in both the gate and the check. The
level isn't: it's the one the session's record captured at dispatch. Setting
the machine's `authority_level` to strict leaves a running autonomous session
autonomous, so a session holding `merge-pr` keeps merging on its own after the
owner said a person must decide. Lowering the level does less than lowering
the ceiling, which breaks the rule that a session never runs wider than the
policy over it (tsukumogami/niwa#930).

The BRIEF upstream frames who is affected and why it matters; this PRD sets
the requirements.

## Goals

The BRIEF's User Outcome carries forward unchanged: a check answer about an
action the gate checks is one the gate honors, and names the missing grant
when that is why the session doesn't decide; a lowered level reaches running
sessions on their next check and next gated command; a raised level never
widens a session past its record; and the answer stays inside the words the
gate and shirabe's readers already parse.

## User Stories

These are the BRIEF's four journeys, as stories.

1. As a coordinator about to send a worker holding `merge-pr` and
   `close-issue` to cut a release, I want `niwa authority check --point
   release` to tell me the worker doesn't decide it and lacks `cut-release`,
   so that I route the release elsewhere instead of spending the worker's
   attempt.
2. As that worker running `gh release create --draft` without asking first, I
   want the gate's refusal to name the same missing grant the check names, so
   that whichever answer I or my coordinator read first, the other agrees.
3. As a machine owner who sets the machine's level to strict while sessions
   run, I want the next check and the next gated command of each running
   session to answer at strict, so that a merge waits for a person without my
   re-dispatching anything.
4. As that owner setting the level back to autonomous, I want a session
   dispatched under a supervised record to stay supervised, so that raising
   the machine's level never widens a session past what it was dispatched
   with.

## Requirements

### Functional

**R1. Live level for bound sessions.** For a session in the `bound` state,
the level niwa answers and decides with is the stricter of the level in its
record and the current effective level ceiling, the narrowest of the
machine's `authority_level`, the overlay's level and the workspace's level as
they stand when the lookup runs (the same layers, and the same moment, the
grant ceiling is already re-applied from).

**R2. One lookup, every reader.** R1 applies in the bound lookup that
`niwa authority check`, the gate hook and `niwa gate explain` share, so the
three can't disagree about a bound session's level. The gate's level-settled
reasons (`level <level>; <authority> settled by <decider>`) name the narrowed
level.

**R3. Narrowing is reported, raising is invisible.** When the current ceiling
is strictly narrower than the record's level, the answer's `level` is the
ceiling's level and `level_source` (and the `source` of each point answered
from the level) names the layer that set it, using the existing layer words
(`machine`, `overlay` or `workspace`; the machine wins a tie). When the
ceiling is equal to or wider than the record's level, the answer is
byte-for-byte what it is today.

**R4. Points named after a grant the session lacks.** For a bound session, a
point whose name is one of the known authority names (`merge-pr`,
`close-issue`, `cut-release`) and whose authority the session's current grant
doesn't hold answers decider `person`, author exclusion `on`. Its source is
the gate's own not-held wording, `holds <held list>; needs <authority>`, with
the held list written as the gate writes it (comma-joined in authority order,
`none` when empty).

**R5. Short names for the gated actions.** The point names `merge`, `close`
and `release` are answered as `merge-pr`, `close-issue` and `cut-release`
respectively, with R4 applying to them. The answer keeps the point name as
asked. No other point name gains a meaning: every other name, including
`teardown` and `observe-unstick`, is answered from the level alone as today.

**R6. Held grants unchanged.** A point for an authority (or its short name)
that the session holds answers exactly as it does today, from the level as R1
narrows it.

**R7. Gate verdicts unchanged for held grants.** The gate's verdict table is
not changed. For a not-held authority the gate continues to refuse on the
grant before it reads the point, with its existing reason.

**R8. Record readers stay record readers.** `niwa authority show` and
`niwa authority decide` keep printing the record as stored. Their help and the
authority guide say so, and point to `niwa authority check` for the answer a
gate gives.

**R9. Documentation.** The `niwa authority check` help text and
`docs/guides/authority-grants.md` describe R1 to R5, replacing the statements
that the level isn't re-resolved, that bound points come from the record's
level, and that no point maps to an authority.

### Non-functional

**R10. No new vocabulary.** The check's output uses only words its readers
already accept: decider `session`/`dispatcher`/`person`, author exclusion
`on`/`off`, the existing level names and layer words, and the gate's existing
reason wording. No JSON field is added or removed, and the schema string stays
`niwa.authority.check/v1`.

**R11. No new failure mode.** Applying R1 reads nothing the bound lookup
doesn't already read; a bound lookup still fails only where it fails today.

**R12. Never wider.** No change in this PRD lets any session decide anything
it can't decide today. Every change is a narrowing or a no-op.

## Acceptance Criteria

- [ ] In a throwaway workspace whose ceiling allows `merge-pr`, `close-issue`
  and `cut-release`, a session dispatched with `--grant merge-pr --grant
  close-issue` at the autonomous level gets `niwa authority check --point
  release` answering `point release: decider person, author exclusion on
  (holds merge-pr,close-issue; needs cut-release)`.
- [ ] The same session's `gh release create --draft` is refused by the gate
  with a reason containing `holds merge-pr,close-issue; needs cut-release`.
- [ ] The same session asked `--point cut-release` gets the same decider,
  author exclusion and source as `--point release`.
- [ ] The same session asked `--point merge-pr` and `--point merge` gets
  decider `session`, author exclusion `off`, as today.
- [ ] A bound session asked `--point teardown` or `--point observe-unstick`
  gets the level's answer, whatever its grant.
- [ ] A session dispatched with no grant asked `--point close` gets decider
  `person`, author exclusion `on`, source `holds none; needs close-issue`.
- [ ] With a session dispatched under an autonomous record holding `merge-pr`,
  setting the machine's `authority_level` to strict, with no new dispatch,
  makes `niwa authority check --point merge-pr` answer `level: strict from
  machine` and `point merge-pr: decider person, author exclusion on
  (machine)`, and makes the gate deny the session's next `gh pr merge` with a
  reason containing `level strict; merge-pr settled by person`.
- [ ] Setting the workspace's level to supervised (machine unset) narrows an
  autonomous bound session to supervised with `level_source` `workspace`.
- [ ] With a session dispatched under a supervised record, setting the
  machine's level to autonomous leaves `level: supervised` with the record's
  source and the point answers and gate verdicts unchanged.
- [ ] With the machine's level equal to the record's level, the check's JSON
  and plain output are byte-identical to the output before this change.
- [ ] `niwa gate explain` for a bound session after the machine is lowered
  gives the same verdict and reason as the gate hook.
- [ ] `niwa authority show` and `niwa authority decide` print the recorded
  level after the machine is lowered.
- [ ] Every value of `decider`, `author_exclusion`, `level` and
  `level_source` in the check's JSON across the criteria above is one
  shirabe's `merge-exec.sh`, `release-grant.sh` and `posture-read.sh` accept.
- [ ] Unit tests cover each direction of the level change (lowered narrows,
  raised doesn't widen) in both the check and the gate, and the not-held
  point answer.
- [ ] The check help text and the authority guide no longer say the level
  isn't re-resolved or that no point maps to an authority.

## Out of Scope

- Changing a running session's grants or recorded level, or giving a running
  session more than it was dispatched with.
- Dispatching between peer sessions, and passing a session's authority on.
- Any new decider, author-exclusion value, level name, layer word or JSON
  field.
- Changes to what the gate decides for a session that holds the grant.
- Answers for sessions niwa didn't dispatch and for record-unusable sessions,
  which already follow the policy as it stands or answer person with author
  exclusion on.
- Mapping operation names (`release-create`, `pr-merge` and so on) or any name
  beyond the three short names to an authority.
- Making `grant_ceiling_source` in the check's answer live.

## Known Limitations

- `niwa authority decide` with a record answers from the record's level, so
  after a machine lowering it can disagree with `check`. It already says it
  reads the record as stored; callers that need the gate's answer read
  `check`.
- A `level_source` of `workspace` can mean either that the session was
  dispatched at the workspace level or that the workspace narrowed it later.
  Both are true statements about where the level comes from.
- A not-held point answers `person`, while the gate denies a not-held merge
  or close outright in a session that doesn't prompt. Every reader checks the
  grant before the point, so `person` routes the action away from the session
  in both cases; no existing decider word means "nobody here".

## Decisions and Trade-offs

**Which side moves.** For the grant disagreement, the check moves: the gate's
verdict was right, and its table stays as it is (R4, R7). For the level, both
move together, because the gate and the check share one bound lookup and the
change is made there (R1, R2).

**Effective level ceiling rather than the machine's level alone.** The issue
names the machine's `authority_level`. The grant ceiling is re-applied from
all three layers, and a record's level is never wider than the effective
ceiling when it is written (dispatch refuses a wider `--level`, and the root
share and the dispatcher cap only narrow). Using the full ceiling therefore
narrows on a machine, overlay or workspace lowering and can never widen,
matching the grant. The machine alone would leave a workspace level change
stale while a workspace ceiling change follows at once.

**Person with author exclusion on for a missing grant.** It's the strictest
answer in the existing vocabulary, the one a record-unusable session already
gets. `dispatcher` would mislead for a release, which the gate asks a person
about.

**The gate's wording as the source.** The BRIEF's outcome needs the answer to
name the missing grant in the gate's words. The `source` field is free text no
reader parses, and `holds <list>; needs <authority>` is the gate's existing
reason, so it adds no new vocabulary.

**Three short names, closed.** The reported case asked `release`, and the
acceptance asks for that name to work. `merge`, `close` and `release` are the
gate's own three columns and the step names shirabe's coordinator already
maps to the three grants. Point names stay open otherwise, because
`observe-unstick` and caller-chosen names like `teardown` must keep their
level-only answer. Mapping operation names was rejected: it would need the
gate policy in the check's path, and an operation the workspace maps to a fixed
verdict has no decider to report.

**Resolved from the BRIEF's open question.** Which point names beyond the
three grant names count: the three short names above, and no others.
