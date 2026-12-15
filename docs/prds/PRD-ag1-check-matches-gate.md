---
schema: prd/v1
absorbed:
  - docs/briefs/BRIEF-ag1-check-matches-gate.md
status: In Progress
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
source_issue: 787
---

# PRD: ag1-check-matches-gate

## Status

In Progress

Absorbed [BRIEF](docs/briefs/BRIEF-ag1-check-matches-gate.md); carried in Absorbed Brief.

## Absorbed Brief

niwa gives two answers about what a dispatched session may do: the one
`niwa authority check` prints and the one the gate hook enforces. They can
disagree, so a session or its coordinator is told an action is the session's
to decide and then the gate refuses it. The people affected are the
coordinator deciding where to send work, the worker spending an attempt on an
action that was never going to pass, and the machine owner whose lowered level
doesn't reach sessions already running.

The outcome wanted: whatever the check says a session decides, the gate lets
it do; whatever the gate refuses, the check already said the session doesn't
decide, and names the missing grant in the gate's words. Lowering the
machine's level reaches running sessions on their next check and gated
command, and raising it never widens a session past its record. The answers
stay in words the gate and shirabe's readers already parse. Re-granting a
running session, peer dispatch and passing authority on are separate, later
work.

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

The Absorbed Brief section above frames who is affected and why it matters;
this PRD sets the requirements.

## Goals

The outcome in the Absorbed Brief section carries forward unchanged: a check answer about an
action the gate checks is one the gate honors, and names the missing grant
when that is why the session doesn't decide; a lowered level reaches running
sessions on their next check and next gated command; a raised level never
widens a session past its record; and the answer stays inside the words the
gate and shirabe's readers already parse.

## User Stories

The first four are the framing's journeys, as stories; the fifth is the script
reader the framing's outcome names.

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
5. As a shirabe script (the merge, release and coordinator posture readers)
   parsing the check's JSON, I want every value I read to stay inside the
   closed sets I already accept, so that the corrected answers reach me
   without a parser change.

## Requirements

### Functional

**R1. Live level for bound sessions.** For a session in the `bound` state,
the level niwa answers and decides with is the stricter of the level in its
record and the current effective level ceiling. The ceiling is the narrowest
of the machine's `[global] authority_level`, the overlay's `[authority]`
level and the workspace's `[authority]` level, read from configuration at
every lookup, not cached; a layer that doesn't set a level takes no part.
When no layer sets a level the ceiling is autonomous, which narrows nothing.
Levels order autonomous, supervised, strict, from widest to strictest, and
the level maps to a decider as it does today: autonomous to `session`,
supervised to `dispatcher`, strict to `person`.
These are the same layers the grant ceiling is already re-applied from at
every lookup.

**R2. One lookup, every reader.** R1 and R4 apply in the bound lookup that
`niwa authority check`, the gate hook and `niwa gate explain` share, so the
three can't disagree about a bound session. The gate's level-settled reasons
(`level <level>; <authority> settled by <decider>`) name the narrowed level.

**R3. Narrowing is reported, raising is invisible.** When the ceiling is
strictly narrower than the record's level, the answer's `level` is the
ceiling's level, and `level_source`, and the `source` of every point
answered from the level, is the layer that set the ceiling: `machine`,
`overlay` or `workspace`. When two or more layers set the same narrowest
level, the first of machine, overlay, workspace in that order is named.
A point R4 answers keeps R4's source even when the level is also narrowed.
When the ceiling is equal to or wider than the record's level, the answer is
byte-for-byte what it is today.

**R4. Points named after a grant the session lacks.** For a bound session, a
point whose name is `merge-pr`, `close-issue` or `cut-release` (or a short
name under R5) and whose authority is not in the session's grant as the
check resolves it now (the live grant: the recorded grant kept only inside
the current grant ceiling and, for a session with a dispatcher, inside what
that dispatcher holds now, as the grant line already resolves it) answers decider `person`,
author exclusion `on`, source `holds <held>; needs <authority>`. `<held>` is
the live grant's authorities in the order `merge-pr`, `close-issue`,
`cut-release`, joined by commas with no spaces, or `none` when it holds
nothing: the same text the gate's refusal uses.

**R5. Short names for the gated actions.** The point names `merge`, `close`
and `release`, matched exactly, are answered as `merge-pr`, `close-issue` and
`cut-release` respectively, including R4. The answer's `point` keeps the
name as asked. No other point name gains a meaning: every other name,
including `teardown`, `observe-unstick` and operation names such as
`release-create`, is answered from the level alone as today. A caller who
uses `merge`, `close` or `release` as a free-form name today gets the
narrower answer for a session lacking the matching grant, and the same answer
as today for one holding it.

**R6. Held grants unchanged.** A point for an authority (or its short name)
that the session holds answers exactly as it does today, from the level as R1
narrows it.

**R7. Gate verdicts unchanged for not-held grants.** The gate's verdict
table is not changed. For a not-held authority the gate continues to refuse
on the grant before it reads the point, with its existing reason.

**R8. Record readers stay record readers.** `niwa authority show` and
`niwa authority decide` keep printing the record as stored. Each one's help
text says it prints the level as recorded at dispatch and names
`niwa authority check` as the answer a gate gives.

**R9. Documentation.** The `niwa authority check` help text and
`docs/guides/authority-grants.md` state that a bound session's level is the
stricter of its record and the current configured level, re-read on every
check and gate decision, and that the points `merge-pr`, `close-issue`,
`cut-release`, `merge`, `close` and `release` answer `person` with author
exclusion on when the session doesn't hold the grant. They no longer say the
level isn't re-resolved, that bound points come from the record's level, or
that no point maps to an authority.

### Non-functional

**R10. No new vocabulary.** The check's output uses only words its readers
already accept: decider `session`/`dispatcher`/`person`, author exclusion
`on`/`off`, the level names `autonomous`/`supervised`/`strict`, the existing
layer words, and the gate's existing reason wording. No JSON field is added
or removed, and the schema string stays `niwa.authority.check/v1`.

**R11. No new failure mode.** Applying R1 reads nothing the bound lookup
doesn't already read; a bound lookup still fails only where it fails today
(for instance a configuration that can't be loaded, including one whose
level value isn't `autonomous`, `supervised` or `strict`, still fails the
check with exit 1).

**R12. Never wider.** No change in this PRD lets any session decide anything
it can't decide today. Every change is a narrowing or a no-op.

## Acceptance Criteria

The scenarios run in a throwaway workspace whose grant ceiling allows
`merge-pr`, `close-issue` and `cut-release`, with sessions dispatched at the
autonomous level unless a criterion says otherwise.

Grant (R4 to R7):

- [ ] A session dispatched with `--grant merge-pr --grant close-issue` asked
  `niwa authority check --point release` prints `point release: decider
  person, author exclusion on (holds merge-pr,close-issue; needs
  cut-release)`; with `--json` the point is `{"point": "release", "decider":
  "person", "author_exclusion": "on", "source": "holds
  merge-pr,close-issue; needs cut-release"}`.
- [ ] The same session's `gh release create --draft` is refused by the gate
  with a reason containing `holds merge-pr,close-issue; needs cut-release`.
- [ ] The same session asked `--point cut-release` gets the same decider,
  author exclusion and source as `--point release`, with `point`
  `cut-release`.
- [ ] The same session asked `--point merge-pr`, `--point merge`, `--point
  close-issue` and `--point close` gets decider `session`, author exclusion
  `off`, with the record's level source, for each, as today.
- [ ] A session dispatched with `--grant cut-release` asked `--point merge`
  and `--point merge-pr` gets `person`, `on`, `holds cut-release; needs
  merge-pr` for both, and its `gh pr merge` is refused by the gate with a
  reason containing `holds cut-release; needs merge-pr`.
- [ ] A session dispatched with `--grant cut-release --grant merge-pr` asked
  `--point close` gets `person`, `on`, `holds merge-pr,cut-release; needs
  close-issue`, whatever order the grants were given in.
- [ ] A session dispatched by a coordinator holding `merge-pr` and
  `close-issue`, with `--grant merge-pr --grant close-issue`, after the
  coordinator's own grant loses `merge-pr`, asked `--point merge` gets
  `person`, `on`, `holds close-issue; needs merge-pr`.
- [ ] A session dispatched with no grant asked `--point close` gets `person`,
  `on`, `holds none; needs close-issue`, and its `gh issue close` is refused
  by the gate with a reason containing `holds none; needs close-issue`.
- [ ] A session dispatched with `--grant merge-pr --grant cut-release`, after
  the workspace's grant ceiling is narrowed to `merge-pr` alone, asked
  `--point release` gets `person`, `on`, `holds merge-pr; needs
  cut-release`.
- [ ] A bound session lacking every grant asked `--point teardown`, `--point
  observe-unstick`, `--point release-create`, `--point Release` and `--point
  merges` gets, for each, the answer
  `niwa authority decide` gives for that name from the same record.
- [ ] `niwa gate explain` for the `--grant merge-pr --grant close-issue`
  session and `gh release create --draft` gives the same verdict and reason
  as the gate hook.

Level (R1 to R3, R6):

- [ ] A session dispatched under an autonomous record holding `merge-pr`,
  after the machine's `authority_level` is set to strict with no new
  dispatch, gets `level: strict from machine` and `point merge-pr: decider
  person, author exclusion on (machine)` from the check, and the gate denies
  its next `gh pr merge` with a reason containing `level strict; merge-pr
  settled by person`; `niwa gate explain` for the same command gives the same
  verdict and reason.
- [ ] The same narrowing applied through the overlay's level instead
  (machine and workspace unset) gives `level: strict from overlay`; through
  the workspace's level set to supervised gives `level: supervised from
  workspace` and `point merge-pr: decider dispatcher, author exclusion on
  (workspace)`.
- [ ] With both the machine and the workspace set to strict, the answer names
  `machine`; with the overlay and the workspace both set to strict and the
  machine unset, it names `overlay`.
- [ ] A session dispatched with `--grant merge-pr` only, after the machine is
  set to strict, asked `--point release` gets `person`, `on`, `holds
  merge-pr; needs cut-release` (the grant source, not `machine`).
- [ ] In one workspace, a check taken after the machine is set to strict
  answers `level: strict from machine`, and a check taken after the machine
  setting is removed again answers the record's level and source, with no
  process restart between them.
- [ ] After the machine is set to strict, a held `close-issue` and
  `cut-release` point and a `teardown` point each answer `person`, `on`,
  source `machine`.
- [ ] A session dispatched under a supervised record, with the machine's
  level then set to autonomous, keeps `level: supervised` with the record's
  source, and its point answers and gate verdicts for `gh pr merge`,
  `gh issue close` and `gh release create` are the same as before the
  machine was raised.
- [ ] For a record at each of autonomous, supervised and strict, crossed
  with a machine level unset, autonomous, supervised and strict, the
  answered level is the later of the two in the order autonomous,
  supervised, strict (an unset machine leaves the record's level), and no
  answer's decider is `session` where the same answer before the change was
  `dispatcher` or `person`.
- [ ] With the configured level equal to or wider than the record's level,
  the plain and `--json` output of `niwa authority check` for a bound session
  holding every grant is byte-identical to the output of the build before
  this change, for the same workspace, record and point list.

Readers and failures (R8, R10, R11):

- [ ] After the machine is lowered to strict, `niwa authority show --json`
  for an autonomous record still prints `"level": "autonomous"`, and `niwa
  authority decide merge-pr` in that instance still answers decider
  `session`.
- [ ] Every check document produced by the criteria above has schema
  `niwa.authority.check/v1` and the same set of top-level and point fields as
  before the change, and each `decider`, `author_exclusion`, `level` and
  `level_source` value is in the sets R10 lists.
- [ ] Shirabe's `merge-exec.sh`, at the version on shirabe's main branch when
  this change's pull request opens, fed the not-held `merge-pr` answer and
  the machine-narrowed answer as its check document, refuses each without a
  parse error.
- [ ] With the machine configuration made unparseable, or its
  `authority_level` set to `lenient`, the check for a bound session exits 1 with nothing on stdout, as it does today, and the gate
  denies a gated command for that session.
- [ ] A not-dispatched session's and a record-unusable session's answers for
  `--point release` and `--point merge-pr` are unchanged.

Documentation (R8, R9):

- [ ] The `niwa authority check` help and the authority guide each contain
  the words `stricter of` with `record`, and name `merge-pr`, `close-issue`
  and `cut-release` as points answered `person` when not held; neither
  contains `The level isn't re-resolved`, `from its record's level` or `maps
  no point to an authority`.
- [ ] The `niwa authority show` and `niwa authority decide` help each say they
  print the level as recorded at dispatch and name `niwa authority check`.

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

**The gate's wording as the source.** The framing's outcome needs the answer to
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

**Resolved from the framing's open question.** Which point names beyond the
three grant names count: the three short names above, and no others.
