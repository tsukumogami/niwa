---
schema: design/v1
status: Draft
problem: |
  The watch pass in internal/cli/watch.go is built around one source: it polls
  review-requested pull requests, keys its dedup state on PR identities, and
  stages a PR-shaped record and prompt. Adding accepted documents as a second
  source needs a seam the two share (lock, preflight, cleanup, liveness, cap),
  a poll that reads document status from a forge without a YAML dependency,
  a staged session that runs a workflow to its acceptance question inside the
  review containment, and a decision command that records who decided, on
  what authority, and when.
upstream: docs/prds/PRD-niwa-watch-integrations.md
---

# DESIGN: niwa watch integrations

## Status

Draft

## Context and Problem Statement

`niwa watch --once` runs one pass, `runWatchPass` in
`internal/cli/watch.go`, and `niwa watch --once --scheduled` runs the same
pass behind a per-workspace lock from an OS timer. The pass is written for a
single source. In order it runs a preflight, scopes the workspace's
repositories, polls the forge for pull requests that request the developer's
review, prunes staged records whose sessions are gone, loads the handled set
(`.niwa/watch-handled`, lines of `owner/repo#N@sha`), checks liveness against
the jobs directory, reads PR heads, applies a staging budget (a live cap and a
per-run bound), and hands everything to a pure `watch.Decide` that returns a
fresh, no-op, deferred or continue plan per item. `stageReview` then
provisions a full instance, writes the authority root record, applies the
review settings (deny hooks and, under `watch_sandbox = "required"`, the
no-egress OS sandbox), builds a prompt that carries identifiers only, and
launches the session detached. None of that has a source boundary: the poll,
identity type, state file, staged record and prompt are all PR-shaped, and
`isHandledIdentity` accepts PR identities only.

The PRD asks for a second source: a watched document
(`docs/briefs/BRIEF-<topic>.md` or `docs/prds/PRD-<topic>.md` in a declared
repository) whose frontmatter `status` turns `Accepted` on the default branch
should get one staged session that runs the workflow plugin's `/scope <topic>`
entry point, drafts the next stage, runs the workflow's review, raises an
acceptance question and waits. A pass that sees nothing new, a Draft or
unparseable document, or a document whose next-stage document already exists
stages nothing (requirements R1 to R6). The trigger stays inside the existing
pass and lock, with no new resident process, and the source is off unless the
workspace sets `[watch] documents = true` (R7, R8). When the source is first
enabled, or re-enabled after a pass that ran with it off, the pass records
every document already Accepted as observed and stages nothing (R5).

That sets five technical problems:

1. **A source seam.** The pass has to own one lock, one preflight, one prune,
   one liveness check and one staging cap, while each source owns its poll,
   its item identity, its dedup state and what it stages (R9). Review requests
   and documents share the same live cap and per-run bound, offered in a fixed
   order (reviews first, then documents by repository and path), and an item
   held back is reported as deferred and not recorded as observed (R10). A
   poll failure in one source is reported and fails the exit status without
   stopping the other source; a launch failure leaves the document unobserved
   so a later pass retries it (R11). The review source moves onto the seam
   with no observable change.
2. **Reading document status cheaply.** niwa has no YAML parser and no YAML
   dependency. For each watched repository the document source may spend one
   forge call when the default branch's tip hasn't moved, and at most three
   (the tip read and one listing each of `docs/briefs/` and `docs/prds/`) plus
   one per changed watched document when it has (R22). It must tell a
   document that stayed Accepted from one a pass saw leave and come back (R3).
3. **The staged session.** It runs as the developer, under the same root share
   as a staged review (R15), with the same containment: web fetch and egress
   denied, writes outside the instance denied, tool-server calls denied, and
   no staging under `required` on a host without the OS sandbox (R16). Its
   launch instructions carry only identifiers (R14), invoke `/scope <topic>`
   with no type-to-stage table in niwa (R12), and it publishes nothing (R17).
   The workflow's state, its decision record included, has to land somewhere
   containment allows and instance removal doesn't delete. Today koto keeps
   sessions under `~/.koto/sessions`, outside the instance.
4. **The decision.** `niwa watch decide <handle> accept|discard` is the only
   way to decide a staged draft (R18). The developer may decide any draft; a
   coordinator may decide one only when the staged record names it, found at
   staging time by matching the merged pull request's head branch against
   niwa's launch records and taking that session's dispatcher. Any other
   caller, the staged session included, and a second decision, are refused
   with nothing recorded. Each decision records decider, authority (`owner`
   or `dispatcher:<dispatch id>`), outcome, repository, path, commit and an
   RFC 3339 UTC time, in the staged workflow's own decision record and, for a
   coordinator, also as a milestone verdict in the coordinator's session
   record; niwa keeps no decision store of its own (R19, R20). Closing a
   session without deciding leaves no record (R21).
5. **Work that belongs to the workflow plugin.** A forward move from an
   accepted PRD, the draft-then-wait mode, and an authority field on the
   coordinator's verdict record are shirabe changes tracked in that
   repository; niwa depends on them and doesn't copy them (R23). Until they
   ship, the criteria that need them are met against a stub of the plugin
   side.

## Decision Drivers

- **No observable change to the review source.** Its tests pass unchanged
  and its state file keeps its format (PRD AC11, AC19).
- **Containment is reused, not reinvented.** The document session gets the
  review session's settings document and hooks, so a containment fix lands
  once for both.
- **Identifiers only cross the boundary.** Nothing from a document's body
  reaches a prompt, a state file or a log line.
- **Bounded forge cost.** One call per unmoved repository per pass, and a
  fixed small count when it moved (R22).
- **No new dependency for a narrow parse.** Reading one frontmatter key
  shouldn't pull a YAML library into the binary.
- **Level-triggered, restart-safe state.** A pass that crashes midway, or two
  passes the lock serializes, never stage a document twice or lose one.
- **Live checks can't run on this host yet.** Every containment-dependent
  criterion needs a pre-release check that runs in CI with synthetic tool
  input and a fake forge.
- **Plugin changes stay in the plugin.** niwa calls one entry point and passes
  identifiers; the stage order and the question procedure are shirabe's.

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
