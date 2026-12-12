---
schema: design/v1
status: Draft
problem: |
  niwa resolves and records a dispatched session's grant, level and parent
  before launch, but nothing it writes carries a reason, and nothing about
  authority reaches the session's context: the launch prompt holds only the
  keep-alive prefix and the instance's session-start context lists repos and
  worktree rules. shirabe's coordinate skill reads the grant through
  `niwa authority check` and then caps it by settings text and hook text,
  seals the reading at start, and treats inferred brief rows as holds.
upstream: docs/prds/PRD-session-grant-knowledge.md
---

# DESIGN: A dispatched session knows its grant and why

## Status

Draft

## Context and Problem Statement

The PRD asks for two things that live in different repositories. niwa must
record a reason beside each held authority and put an authority block into
what every dispatched session receives (PRD R1 to R8). shirabe's coordinate
skill must then act on the grant it holds: a grant decides the steps it
covers unless an explicit settings rule or a narrowing brief line holds them,
and a step goes to a person only when no session in the chain may take it
(PRD R9 to R18). Neither side may change a gate, a workspace hook, a settings
file or a permission (R22), and shirabe must keep working where niwa is
absent (R19).

On the niwa side the facts already exist; they just never reach the model.
`niwa dispatch` resolves the grant in `resolveDispatchAuthority`
(`internal/cli/dispatch_authority.go`) and writes `niwa.authority.record/v1`
to `<instance>/.niwa/authority.json`, plus a root copy under
`.niwa-lineage-authority/`, before it launches the worker
(`internal/workspace/authority_record.go`). The record holds the principal,
the parent session and dispatch, the level and its source, and the grant as
`[{authority, sources}]`. It has no reason field, and the record schema
allows additive growth only. The permission mode is derived at launch
(`derivePermissionMode` in `internal/cli/dispatch.go`) and lands only in the
launch record under `.niwa-launch/`. The launch prompt is a prefix plus the
operator's body (`dispatch_launcher.go`); today the prefix holds only the
keep-alive instruction. The instance root installs a SessionStart hook,
`niwa instance context`, matched on startup, resume, clear and compact; it
reaches background Claude workers (the launch-record lookup it does by
session id depends on that) but prints no authority. Codex has no hook: it
gets the prompt argument, a static root context document and environment
variables.

`niwa authority check` answers with a `niwa.authority.check/v1` document whose
top-level `reason` is already the state's reason (why the state is `bound`,
`record-unusable` or `not-dispatched`). The grant is resolved live: the role
is re-read from the current config and capped by the ceiling and the
dispatcher's live grant. Any grant reason therefore has to sit inside each
grant entry, and a role-sourced reason should resolve live the same way.

The role table in the workspace config rejects unknown keys
(`internal/authority/config.go`), so a reason key in a role declaration makes
older niwa refuse the config. That is the cost D1's recommended route carries,
and one reason the reason's input is left to the owner.

On the shirabe side, `skills/coordinate/scripts/posture-read.sh` computes a
posture per finishing step as the stricter of the grant lookup and its own
reading of settings permission lists and hook text; it treats a silent
`defaultMode` as confirm. `board-lib.sh`'s `bl_merge_posture` seals the start
posture so later reads can only tighten it. Teardown has no niwa decision
point and `need-check.sh` reserves it for a person. Brief intake splits
trailing citations into their own rows and turns brief sentences into
inferred standing rules that hold steps. The lookup is skipped entirely when
`CLAUDE_CODE_SESSION_ID` is unset, which another unit is fixing
(tsukumogami/shirabe#2622, #1744); this design sequences its posture changes
after that work rather than overlapping it.

Two choices are the owner's and stay open: where a grant's reason is written
(PRD D1) and how it reaches a successor (PRD D2). This design covers
everything else and marks each place a choice plugs in.

## Decision Drivers

- **The session must see the grant without looking (R3, R4).** The block has
  to sit in context on the first turn, for Claude and Codex, with no flag and
  no brief text.
- **It has to come back after compaction (R6).** A Claude session's first
  prompt can be summarised away; the block must be delivered again at each
  session start event.
- **One source of truth (R5, R7).** The block, `niwa authority show` and
  `niwa authority check` must agree, and the block must be rendered from the
  record and launch facts only, never from brief text.
- **Additive record growth only.** `niwa.authority.record/v1` and
  `niwa.authority.check/v1` readers must keep working; new data goes in new
  keys.
- **The reason input is open (D1, D2).** Storage, rendering and transport must
  work for any input route the owner picks, so the plugging-in is a small,
  separable change.
- **No enforcement change (R22).** No gate script, hook script, settings file
  or permission changes. Re-delivery must ride the existing
  `niwa instance context` entry.
- **shirabe never requires niwa (R19).** Every niwa call from shirabe is
  guarded the way `/release`'s grant check is, and falls back to the settings
  reading.
- **Policy keyed by grant names (R21).** Nothing reads a token or account to
  decide whether a step is the session's.
- **Sequenced, not overlapped.** shirabe changes that touch `posture-read.sh`,
  `bl_merge_posture` and the teardown posture must be ordered against the
  other unit's session-id work.
- **Cheap (R23).** Rendering reads local files only; no network call; the
  dispatch adds no more than 100 ms at the median.

## Considered Options

### Decision 1: How the authority block reaches the session

Resolved inline.

The block has to be in context on a session's first turn for Claude and
Codex (PRD R3), come back after a Claude session's context is compacted,
cleared or resumed (R6), and do so without a new settings entry (R22). Three
surfaces reach a dispatched session today: the launch prompt (both agents,
once), the instance-root SessionStart command `niwa instance context`
(Claude only, on startup, resume, clear and compact), and environment
variables (both agents, never read unless the model looks).

Key assumptions:

- The instance-root SessionStart hook reaches background Claude workers. The
  launch-record lookup `niwa instance context` already does by session id
  depends on it; this design adds a live check rather than relying on that
  alone.

#### Chosen: one renderer, two delivery points

`internal/authority` gains one renderer that turns the dispatch record and
the launch facts into the block. `niwa dispatch` puts its output in the
launch prompt prefix, beside the keep-alive instruction, for Claude and Codex
alike. `niwa instance context` prints the same block, re-rendered from the
same record and launch record, at every session start event it already
handles. Codex has no hook, so its block also names `niwa authority check`
as the way to read the grant back. The settings document is untouched: only
what an existing command prints grows.

#### Alternatives Considered

- **Environment variables only.** Rejected: a model doesn't see a variable
  unless it decides to look, which is the failure the PRD describes.
- **`--append-system-prompt`.** Rejected: Claude-only, not carried through
  `niwa resume` (which sends only the new prompt), and one more launch option
  that resume and retask would have to keep in step.
- **A new SessionStart hook entry.** Rejected: it changes the settings
  document, which R22 forbids.
- **Codex's static root context document.** Rejected: it is shared by every
  session in the instance and is truncated silently when long.

### Decision 2: How a reason is stored and reported

Resolved inline.

Every held authority must carry a reason and the reason's source, marked as
not given when absent, and never change what is held (R1). `niwa authority
show` and `niwa authority check` must report both in text and JSON without
changing existing fields (R2), and a successor must read them from its first
check (R8). Where the reason is written (D1) and how it reaches a successor
(D2) are open, so the storage has to accept any route.

Key assumptions:

- The owner picks among a dispatch flag, the role's declaration and the
  brief. The first two feed the seam directly; the brief yields no reason,
  since niwa doesn't parse briefs.

#### Chosen: reason fields inside each grant entry, with one input seam

Each grant entry in `niwa.authority.record/v1` grows two keys, `reason` and
`reason_source`; each grant entry in `niwa.authority.check/v1` grows the same
two. The check document's top-level `reason` already means the state's
reason, so the grant reason can't live there. A reason from a role resolves
live, the way the grant already does under the role-change decision, so a
successor dispatched under the same role reads the role's current reason
with nothing carried. A reason from a dispatch flag is stored in the record
at dispatch, like every other dispatch fact. Until D1 is settled the only
source is `none`, and every authority still reads as held.

The input is one seam in `resolveDispatchAuthority`: a function that, given
the resolved grant and the dispatch request, returns a reason and source per
authority. D1 fills it in. That is the whole D1 plug-in point on the niwa
side; nothing downstream of the seam changes when D1 is settled.

#### Alternatives Considered

- **A separate reasons map beside the grant.** Rejected: two lists to keep in
  step, and every reader has to join them.
- **A new record schema version.** Rejected: the record grows additively
  only, and a version change breaks every v1 reader.
- **Reasons only in the launch record.** Rejected: neither `show` nor `check`
  reads it, so a session couldn't read its reason back.

### Decision 3: How the coordinate skill decides a covered step

Resolved inline.

For a bound session the grant must decide the merge, close and release steps
it covers. Only an explicit deny or ask rule for the step's command, or a
brief line that narrows the grant, holds such a step; a missing allow rule,
any `defaultMode` and hook text don't (R9). The posture at a finishing step
comes from a read at that step, in both directions (R10). A lookup that can't
run falls back to today's settings reading and says so (R19, R20).

Key assumptions:

- The other unit's session-id fix (tsukumogami/shirabe#2622, #1744) lands
  first. This change edits the stricter-of rule and the silent-`defaultMode`
  rule in `posture-read.sh`, not the session-id lookup that unit owns.

#### Chosen: grant-first posture read, read fresh at each step

`posture-read.sh` keeps its interface and changes its rule. When the lookup
answers `bound` with decider `session` and author exclusion off for a held
authority, the step is the session's unless the settings files carry an
explicit deny or ask rule for the step's command or the run record carries a
narrowing row for it. Hook text and `defaultMode` are no longer read for a
bound step. Decider `dispatcher` or exclusion on sends the step to the
escalation target; decider `person` reserves it. Any other answer (a state
other than `bound`, a non-zero exit, a timeout, output that doesn't parse)
runs today's settings reading unchanged and stamps the posture `grant lookup
skipped: <reason>`, where the reason is `niwa not found`, `no session id`,
`no instance root` or `niwa error`.

`bl_merge_posture` in `board-lib.sh` stops sealing the start posture: each
finishing step calls the posture read itself. The start read stays, for the
start report.

#### Alternatives Considered

- **Keep stricter-of and feed the grant in as an allow rule.** Rejected: hook
  text and a silent `defaultMode` would still hold granted steps, which is
  the bug tsukumogami/shirabe#2669 reports.
- **Hold every step when the lookup is skipped**, as shirabe's coordinator
  authority-settled-steps PRD does. Rejected: most sessions would keep
  today's interruptions while the session-id fix is pending, and a skipped
  lookup would still read like a real reservation.
- **A second posture script beside `posture-read.sh`.** Rejected: two
  sources of posture for the same step.

### Decision 4: How brief intake separates narrowing lines

Resolved inline.

Only a brief line that narrows a grant may hold a covered step; inferred
rows, one-time steps, citations and snapshots never do (R11). A trailing
citation stays with its sentence and a citation-heavy brief passes intake
(R12). Inferred rows carry a kind and are listed for review (R13).

Key assumptions:

- The narrowing test is applied by the agent at intake, guided by the PRD's
  examples in the skill text. There is no parser.

#### Chosen: a narrowing row type, row kinds, and splitter fixes

The run record gains a `narrowing` row type. Intake writes one only for a
line that names a covered step and says the session doesn't take it or sends
it elsewhere, and stores the line as its source quote. The posture read in
Decision 3 consults narrowing rows only. Inferred rows gain a `kind` field
(`standing`, `one-time` or `snapshot`), the start report lists the ones no
person has confirmed, and a recorded confirm, change or retire action marks
a row so it isn't listed again. In `state-schema.jq`, the splitter attaches a
trailing parenthesised citation to the sentence before it as that row's
source, and the row cap counts rows after that merge.

#### Alternatives Considered

- **Keep inferred rows as holds and ask the owner to confirm each.**
  Rejected: that is the interruption this feature removes.
- **Drop inferred rows altogether.** Rejected: it loses the human review step
  the open request about inferred rules asks for.

### Decision 5: How steps are routed instead of reserved

Resolved inline.

A coordinator tears down workers it dispatched unless an explicit rule or a
narrowing line holds the teardown, and a failed teardown goes to its
escalation target, never to a person as reserved (R15). A lease force push
to a pull request's own non-default branch is the session's step, and a hook
stop becomes a report item (R16). A need reaches a person only after every
session above has passed it up, and its condition is checked before it is
shown (R17). Every "Blocked on you" row is backed by a recorded question or
need, and a wedged run has a recorded way forward (R18).

Key assumptions:

- Questions and needs are already recorded in koto where `shirabe pending`
  reads, so the progress table can look each row up by identity.

#### Chosen: fix each misrouting where it happens

- `need-check.sh` refuses a reserved-step need for a step the session's grant
  holds, sends a step the session doesn't hold to its escalation target, and
  re-checks a need's condition before it is shown. Its link check accepts a
  comment URL on a pull request or issue in any repository the run's scope
  lists.
- The teardown posture reads as the session's for its own workers under the
  Decision 3 rule (explicit deny or ask rule, or a narrowing row, holds it).
  `teardown-handoff.sh` seals a verdict-only worker with such a comment link,
  and a refused teardown becomes an item in the next report to the
  escalation target.
- A lease force push to a pull request's own non-default branch is posted as
  the session's step. A hook stop is recorded as a report item for the
  escalation target, with the hook's message.
- The progress table refuses a "Blocked on you" row whose identity doesn't
  resolve to a recorded question or need. `classify_report` sends a blocked
  report the coordinator can resolve within its grant back to its work
  instead of to the person-facing surface.
- A wedged run (every next step refused by the engine) gets a recorded way
  forward that names the step it skips. Any question it puts to the owner
  asks for an outcome.

#### Alternatives Considered

- **A teardown named authority in niwa.** Rejected: it needs gate changes,
  which are out of scope.
- **Filtering "Blocked on you" rows on the owner's side.** Rejected: it hides
  the inconsistency instead of preventing it.

## Decision Outcome

niwa gains reason fields inside each grant entry of its record and check
answer, one input seam for the reason, and one renderer for the authority
block. The renderer's output goes into the launch prompt for both agents,
and `niwa instance context` prints it again at every Claude session start.
shirabe's coordinate skill reads its posture grant-first: a bound grant
decides the steps it covers, only an explicit deny or ask rule or a
narrowing brief row holds them, each finishing step reads fresh, and a
skipped lookup falls back to today's settings reading and says it was
skipped. Brief intake writes narrowing rows apart from inferred rows. Steps
the session can't take go to its escalation target, and every "Blocked on
you" row resolves to a recorded question or need.

The parts fit because they share one fact: the grant as `niwa authority
check` answers it. The block renders the same grant the check answers (R7),
and the skill decides from that answer. On a host without niwa, the
fallback is the posture read shirabe has today, so nothing there changes
(R19).

### Where the owner's choices plug in

- **D1 (where the reason is written)** plugs into the reason seam in
  `resolveDispatchAuthority`. If the owner picks the role's declaration, the
  role table gains a `reason` key: the config loader and its unknown-key
  check change, and the workspace config needs a niwa new enough to accept
  it. If the owner picks a dispatch flag, `niwa dispatch` gains a reason flag
  paired with `--grant`. If the owner picks the brief, the seam stays at
  `none` and no niwa code changes. Storage, rendering, `show`, `check` and
  the shirabe side are the same in every case.
- **D2 (how the reason reaches a successor)** plugs into two places. A role
  reason needs nothing, because it resolves live. If reasons pass at
  dispatch, the coordinate skill's successor dispatch, which already passes
  `--grant` from its own check answer, also passes each reason through the
  D1 flag. If they ride the handoff brief, nothing in niwa changes and the
  successor's block shows `none`.

### Relationship to shirabe's coordinator authority-settled-steps PRD

That PRD agrees with this design on reading the posture at the step and on a
record never widening a grant. It differs in three places: any record row
holds a step there, a skipped lookup holds every step, and teardown follows
the settings posture. The plan carries an amendment to that PRD for those
three rules, so the two documents don't disagree once this lands.

## Solution Architecture

### Overview

Two repositories change. niwa computes and delivers what a session holds and
why. shirabe's coordinate skill uses it. The only interface between them is
`niwa authority check --json`, which shirabe already calls behind a presence
guard.

### Components

- **Reason seam** (`internal/cli/dispatch_authority.go`). Returns `{reason,
  source}` per held authority from the dispatch request and the resolved
  grant. Until D1 is settled it returns `none` for every authority.
- **Record and check fields** (`internal/authority/record.go`,
  `internal/authority/check.go`, `internal/authority/current.go`). Each grant
  entry gains `reason` and `reason_source`. Live resolution in the check
  re-reads a role reason with the role.
- **Block renderer** (new `internal/authority/block.go`). A pure function
  from a record, a check answer and launch facts (permission mode, agent) to
  the block text. It quotes and flattens each reason: one line, newlines
  collapsed, cut at 200 characters, marked as operator text. It emits each
  fact on a labelled line and the five rule statements verbatim.
- **Launch delivery** (`internal/cli/dispatch.go`, `dispatch_launcher.go`,
  `agentplan/dispatch.go`). The prompt prefix gains the block, beside the
  keep-alive instruction, for Claude and Codex. `niwa resume` and `niwa
  retask` add the block to the prompt they send.
- **Re-delivery** (`internal/cli/instance_context.go`). After the repo list
  and worktree rule, `niwa instance context` finds the session's launch
  record by session id, reads the dispatch record, and prints the block.
- **Show and check output** (`internal/cli/authority_show.go`,
  `authority_check.go`). Text output gains a reason line per authority; JSON
  gains the two keys.
- **Posture read** (shirabe `skills/coordinate/scripts/posture-read.sh`). The
  grant-first rule from Decision 3, with the settings reading kept as the
  fallback branch.
- **Unsealed land steps** (shirabe `board-lib.sh` `bl_merge_posture` and its
  callers in `land-check.sh` and `land-merge.sh`). Each finishing step reads
  fresh.
- **Intake** (shirabe `state-schema.jq` and the coordinate skill's intake
  text). Narrowing rows, row kinds, the citation splitter and the cap.
- **Routing** (shirabe `need-check.sh`, `teardown-handoff.sh`, the progress
  table template, `classify_report`). Decision 5's fixes.
- **Manager role text** (shirabe coordinate skill references). States the
  standing procedure: report to the person who started it when nothing
  dispatched it, review for fit with the roadmap item and sibling pull
  requests, merge what passes when the grant covers it, and tear down
  finished workers.

### Key Interfaces

Check answer, one grant entry (the last two keys are new):

```json
{"authority": "merge-pr", "sources": ["role:coordinator"],
 "reason": "lands its lane's reviewed pull requests",
 "reason_source": "role"}
```

`reason_source` is one value per route D1 adopts, or `none`, in which case
`reason` is empty.

Block, as both agents receive it:

```text
niwa authority (read again with: niwa authority check)
Principal: <name, or none recorded>
Escalation target: <parent session name, or the person who ran the dispatch>
Level: <autonomous|supervised|strict>
Permission mode: <mode, or none passed>
Authority: merge-pr -- reason: "<reason, or not given>"
Authority: close-issue -- reason: "<reason, or not given>"
1. You take on your own every step your grant covers.
2. A brief narrows your grant only by a line that says so; quote that line when you route a step because of it.
3. A brief or settings file that says nothing about a covered step leaves the step to you.
4. A step you can't take goes to your escalation target, named above.
5. niwa authority check reads your grant again, and its answer wins over this block.
```

With no grant, the authority lines are replaced by `Authority: none`. When
the record can't be read, the block says so and names `niwa authority check`.

Posture read output per step (shirabe), unchanged in shape: `permit`,
`escalate`, `reserve`, now with an optional `grant lookup skipped: <reason>`
note.

### Data Flow

1. `niwa dispatch` resolves the grant, asks the reason seam for each
   authority's reason, and writes the record with the new keys.
2. It renders the block from the record and the launch facts and puts it in
   the prompt prefix. The worker starts with the block in context.
3. On compaction, clear or resume, the instance-root SessionStart hook runs
   `niwa instance context`, which re-renders the block from the record and
   the current check answer and prints it.
4. When the coordinate skill reaches a finishing step, `posture-read.sh` asks
   `niwa authority check --json` (only where niwa, a session id and an
   instance root are present), applies the grant-first rule, and returns the
   posture.
5. A step the session can't take goes to its escalation target in its next
   report; the target runs the same read for itself.

## Implementation Approach

### Phase 1: Reason fields and seam (niwa)

- `internal/authority/record.go`, `check.go`, `current.go`: add `reason` and
  `reason_source` to grant entries; live role reason resolution.
- `internal/cli/dispatch_authority.go`: the reason seam, returning `none`.
- `authority_show.go`, `authority_check.go`: text and JSON output.
- Tests: record round-trip, old-reader parse, mixed reasons, `none`.

### Phase 2: Block renderer and launch delivery (niwa)

- New `internal/authority/block.go` with golden tests: each labelled line,
  the five statements, no-grant, unreadable record, reason flattening.
- `dispatch.go`, `dispatch_launcher.go`, `agentplan/dispatch.go`: prefix for
  Claude and Codex; resume and retask add it.
- Functional scenario: dispatch with no prompt text shows the block; a level
  change alters only the `Level:` line; a brief marker never appears.

### Phase 3: Re-delivery (niwa)

- `instance_context.go`: print the block after the existing context.
- Functional scenario and a live check under a background Claude worker:
  block after compact, clear and resume; the settings entry is unchanged.

### Phase 4: Guide (niwa)

- `docs/guides/authority-grants.md`: the block, the reason fields, the
  `reason_source` values, and where D1 and D2 plug in.

### Phase 5: Posture read and unsealing (shirabe)

Lands after the session-id unit's changes to `posture-read.sh`.

- `posture-read.sh`: grant-first rule; skipped-lookup note.
- `board-lib.sh` `bl_merge_posture`, `land-check.sh`, `land-merge.sh`:
  remove the seal.
- Tests with a fake niwa: each R9 and R10 case, and niwa absent.

### Phase 6: Intake (shirabe)

- `state-schema.jq`: narrowing row type, `kind` field, citation splitter, cap
  counted after merging; skill text with the narrowing examples.
- Start report: unconfirmed inferred rows, confirm, change and retire.

### Phase 7: Routing (shirabe)

- `need-check.sh`: held-step refusal, escalation routing, condition
  re-check, comment URL links.
- `teardown-handoff.sh` and the teardown posture; force-push routing.
- Progress table template and `classify_report`: record-backed rows, grant
  resolution back to work; wedged-run way forward.
- Manager role text.

### Phase 8: Amend the settled-steps PRD (shirabe)

- Amend the three conflicting rules in shirabe's coordinator
  authority-settled-steps PRD to match this design.

### Phase 9: Owner choices (both, after D1 and D2)

- D1's input route into the reason seam (role key or flag).
- D2's successor path in the coordinate skill, when it isn't role-live.

### Sequencing against the session-id unit

Phase 5 touches `posture-read.sh` and `bl_merge_posture`, and Phase 7 touches
the teardown posture. The session-id unit (tsukumogami/shirabe#2622, #1744)
owns the session-id lookup in `posture-read.sh`. Phase 5 starts only after
that unit merges. Phase 7's teardown work touches neither the lookup nor
`bl_merge_posture`, so it can run beside that unit; Phases 6 and 8 touch
neither.

## Security Considerations

The feature describes authority and grants none. The workspace hook decides
what runs, before and after this change, so the risks below are about what a
session believes and what it reveals, not about what it can do.

**Reason text reaches a model.** A reason is operator input, from the
workspace config or a dispatch flag that a dispatching agent may write, and
it lands in a session's context. Instruction-like text in a reason could try
to steer the session. The renderer flattens each reason to one line, cuts it
at 200 characters, quotes it, labels it as operator text, and prints the five
rule statements after the authority lines, so a reason can't add, remove or
reorder them. A reason never changes what is held.

**A block that claims more than the gate allows.** A stale role or an edited
instance record could make a block list an authority the gate refuses. The
block renders from the same record and live check answer the gate's lookup
uses, the check is capped live by the ceiling and the dispatcher's live
grant, and the block itself says a fresh `niwa authority check` wins. The
residual case is a misleading block whose step the gate still refuses.

**The coordinate skill holds less on its own.** It stops reading hook text
and a silent `defaultMode`, so it attempts granted steps it used to hold.
The hook still runs on the command, and explicit deny or ask rules and
narrowing brief lines still hold. Operators who relied on hook text to hold
merges in the skill must write an explicit rule; the guide and release notes
say so.

**Untrusted lookup output.** shirabe parses `niwa authority check --json`.
Output that doesn't parse, a non-zero exit or a timeout takes the settings
fallback and is marked skipped. A niwa planted earlier on `PATH` could answer
with a wide grant; that exposure exists today, and the gate enforces
regardless.

**Data in transcripts.** The block puts the principal's name, the parent
session's name, the level, the permission mode and the reasons into the
prompt, and so into transcripts and telemetry. None is a credential, and the
names are already in the record and the lineage. An operator could still
write a secret into a reason, so the guide says reasons are visible to the
session and its transcript and must never hold credentials. Nothing reads or
prints a token, a login or `gh auth` state.

There is no new dependency, download or executable: niwa adds code to its own
packages and shirabe edits existing scripts.

Residual risks: a misleading block after record tampering (the gate still
refuses), and a reason holding a secret despite the guide.

## Consequences

### Positive

- A dispatched session knows from its first turn what it holds and why, and
  keeps knowing after compaction, without the operator writing it into a
  brief.
- A granted manager stops sending merges, teardowns and branch updates to the
  owner, which is most of the interruptions the PRD lists.
- The block, `show` and `check` can't disagree: one record, one renderer, one
  live grant.
- The owner's two choices touch one seam in niwa and one dispatch path in
  shirabe; nothing else waits on them.

### Negative

- The block adds roughly a dozen lines to every dispatched prompt and to
  every Claude session start.
- Codex gets the block once; after its context is summarised it depends on
  reading the grant back.
- The coordinate skill's rule changes for every niwa host at once, including
  sessions whose operators relied on hook text to hold merges.
- Until D1 is settled every reason reads `not given`, so the "why" half of
  the feature waits on the owner.

### Mitigations

- The block is short and fixed in shape; R23's 100 ms budget is checked in
  CI.
- Codex's block names the read-back command, and the skill re-reads the grant
  at each finishing step anyway.
- An operator who wants a merge held writes an explicit ask rule or a brief
  line, both of which still hold. The guide and the release notes say so.
- The reason seam lands first with `none`, so D1's route is a small change
  whenever the owner decides.
