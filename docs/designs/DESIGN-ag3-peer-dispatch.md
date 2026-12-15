---
schema: design/v1
status: Draft
problem: |
  niwa stores one parent link per dispatched session and reads it in two
  senses: as the cap on what the session may hold, and as the session it
  reports to. A peer needs the cap and not the reporting line, so the link has
  to stay where the cap readers find it while a mark tells the five
  reports-to readers to stop following it, in a record an older niwa still
  reads safely and a later rewrite can't strip.
upstream: docs/prds/PRD-ag3-peer-dispatch.md
---

# DESIGN: Peer dispatch

## Status

Draft

## Context and Problem Statement

Every dispatched session carries one parent link, written once at launch in
three places. The authority record (`niwa.authority.record/v1`, one copy at
`<instance>/.niwa/authority.json` and one at
`<root>/.niwa-lineage-authority/<dispatch_id>.json`) holds
`parent_session_id`, `parent_dispatch_id` and `parent_dispatch_source`. The
lineage entry (`niwa.lineage.entry/v1` at `<root>/.niwa-lineage/<id>.json`)
holds `parent_session` and `parent_dispatch`. The session mapping holds
`parent_session_id`, and the launch record's environment holds
`KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX`.

Two groups of code read that link. The cap readers must keep following it
for a peer, because the requirements say a peer is never wider than its
launcher, at launch or on any later read:

- at dispatch, `callerCap`, `dispatcherCap` and `sessionCap` in
  `internal/cli/dispatch_authority.go` feed `authority.CapByDispatcher`
  (`internal/authority/check.go`), which refuses anything wider than the
  dispatcher's grant;
- on every later read, `dispatchersCap` in `internal/authority/grant_resolve.go`
  walks the lineage `parent_dispatch` chain, so narrowing a launcher's role
  narrows everything under it.

The reports-to readers must stop following it for a peer, because a peer
reports to and asks a person:

1. the dispatcher seat in `niwa authority check` (the `dispatcher:` text line,
   the JSON `parent` object, and decider `dispatcher` from `fromLevel` in
   `internal/authority/decide.go`);
2. the caller subtree in `internal/callerplace/subtree.go` (`Subtree`,
   `ReadLinks`, `NamedChildren`) that `niwa mode set`, `niwa wait` and
   `niwa retire` check their caller against, and that a later
   authority-change command will use;
3. the koto dispatcher (`callerKotoDispatcher` in
   `internal/cli/koto_dispatcher.go`), set in the worker's settings and
   process environment, re-applied on retask and corrected at session start;
4. the session watcher's orphan path (`parentEntry` in
   `internal/cli/observe_orphan.go`, `DecideOrphan` in
   `internal/observe/orphan.go`);
5. the review coordinator lookup in `niwa watch`
   (`FindEligibleCoordinator` in `internal/watch/coordinator.go`), which
   takes the record's `parent_session_id` as the session eligible to decide
   what the worker stages.

Three constraints make this harder than adding a flag. First, the authority
record's writer rebuilds the file from a typed struct, so a rewrite drops any
key it doesn't know; today nothing rewrites the record after launch, but a
later milestone will let a person or a dispatcher change a session's
authority, and peer marks or other features' fields must survive that.
Second, an older niwa on the same host will read records a newer niwa wrote,
and it must read a peer as holding no more than the same dispatch as a child
(the requirements accept that it treats the peer as a child). Third, the
authority block niwa draft PR #827 plans renders "escalation target" from
the parent link, so the design has to say what that text becomes for a peer.

Two smaller pieces ride along. `niwa dispatch` reads the workspace's
authority policy before it parses its own options, so a typo can surface as a
policy error, and some option mistakes report reason `failed` rather than
`usage` (niwa#876). The `/dispatch` skill text says nothing about parent or
child and has no `--profile` bullet (niwa#601).

## Decision Drivers

- **The cap is never weakened.** The peer must be capped by the launcher at
  dispatch and on every later read, through the same code that caps a child
  (requirements R4 to R6). No option, field or command may produce a session
  started inside a session with no launcher recorded.
- **Fail narrow for old readers.** A niwa without this feature must read a
  peer's records without error and see no more authority than for a child
  (R13, R15). Treating the peer as a child is acceptable; reading it as
  uncapped or wider is not.
- **Closed vocabularies stay closed.** The workspace gate and shirabe's
  posture reader accept the states, deciders (`session`, `dispatcher`,
  `person`) and author-exclusion values they know today. A peer's check
  answer uses only those (R7).
- **Rewrites keep what they don't own.** Any later rewrite of the authority
  record keeps unknown fields byte for byte, including two features' fields at
  once (R14).
- **Child dispatch is unchanged.** A child writes the same fields as today,
  apart from fields whose absence means child (R23).
- **Room for later authority change.** A later milestone lets a person or the
  dispatching session change a session's authority after launch; the design
  must keep a launcher from changing a peer's authority there (R16) without
  building that command now.
- **Small surface.** One new option, one new mark, no new state or decider
  words, no new record kind.
- **Implementation-specific:** the change should reuse the existing
  no-dispatcher path in `decide.go` and the existing subtree helpers, so a
  reader that forgets the mark is caught by tests on a few shared functions
  rather than by review of every call site.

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
