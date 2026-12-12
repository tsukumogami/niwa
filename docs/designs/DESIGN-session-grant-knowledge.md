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
