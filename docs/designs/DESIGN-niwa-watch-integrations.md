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

### Decision 1: The shared source seam

Resolved inline.

The pass has to share one lock, preflight, prune, liveness check and cap
between review requests and documents (R9, R10), while the review source's
state file and behavior stay as they are.

Key assumptions:

- The existing pure `watch.Decide` remains the review source's decide step.
- Adding an optional field to the staged record's JSON is backward
  compatible for any reader of older records.

#### Chosen: An in-process source interface driven by one pass loop

`internal/watch` gains a `Source` interface: `Name()`, `Poll(ctx, scope)`
returning candidates or an error, `Decide(candidates)` returning plans
against the source's own state, `Stage(plan)` and `Commit(plan)` to record a
staged or observed item in that state. `runWatchPass` keeps the lock,
preflight, scope, prune, liveness and budget, calls each enabled source's
`Poll` and `Decide`, merges the plans in a fixed order (reviews first, then
documents by repository and path), applies the shared live cap and per-run
bound to the merged list, and calls `Stage` then `Commit` for the plans that
fit. A plan held back by the budget is reported as deferred and never
committed, so its source sees it again next pass. The review source wraps
today's poll, handled set and `stageReview` with no change to
`.niwa/watch-handled`. The document source keeps its own state in
`.niwa/watch/documents.json`. The staged record gains an optional `kind`
field (absent means review), so one prune and one liveness walk cover both.

#### Alternatives Considered

- **Generalize the handled-set identity to cover documents.** Rejected: it
  changes the review source's state format, which the PRD requires to stay
  the same.
- **Run each source as its own pass.** Rejected: two caps and two cleanups,
  which R9 and R10 rule out.
- **External source processes or a plugin protocol.** Rejected: a boundary
  to secure and version before a third source exists to justify it.

### Decision 2: Reading document status within the call budget

Resolved inline.

niwa has no YAML parser, and R22 allows one forge call per unmoved
repository and three plus one per changed document when it moved.

Key assumptions:

- A GraphQL request counts as one forge call.
- Watched documents carry a plain top-level `status:` line in their
  frontmatter, which the workflow plugin's validator already requires.

#### Chosen: ETag tip check, one GraphQL listing, one GraphQL read per changed document, and a line scanner

Call 1 is the existing `APIClient.HeadCommit` with the stored ETag; a 304 or
an unchanged oid ends that repository's poll. When the tip moved, call 2 is
one GraphQL query that returns the entries (name and blob oid) of
`docs/briefs`, `docs/prds`, `docs/designs`, `docs/designs/current` and
`docs/plans` at the new tip. That covers both the watched documents and the
next-stage check (R4). For each watched document whose blob oid changed, one
more GraphQL query returns its text, capped at 64 KiB, and the last commit
that touched the path with its associated merged pull request's head ref and
head oid (Decision 4 uses these). A scanner reads the frontmatter block (a
first line of `---` up to the next `---`) and takes the first top-level
`status:` value, trimmed and unquoted. Anything else is unparseable and
reported, never staged (R2). Per document, the state keeps the last observed
status, blob oid, the commit at which it was seen Accepted, and the staged
handle. An observed move to Accepted from any other observed status is an
acceptance (R3). The baseline pass of R5 records every current status
without staging.

#### Alternatives Considered

- **Add a YAML library.** Rejected: a new dependency to read one key.
- **Fetch through the host mirror and read files with git.** Rejected: a
  full fetch per moved repository is heavier, and the mirror may be off.
- **The recursive git trees REST call.** Rejected: it truncates on large
  repositories and its fallback falls outside the budget.
- **One REST listing per directory.** Rejected: five calls, over budget.

### Decision 3: Where the staged workflow's state and decision record live

Delegated to /decision.

The contained session must be able to write its workflow state under
`required`. The state must survive instance removal. And `niwa watch
decide`, running uncontained as the developer or a coordinator, must answer
the session's acceptance question in the workflow's own record without
niwa keeping a decision store of its own (R16, R19, R20).

Key assumptions:

- Claude Code's sandbox accepts an added write path for sandboxed Bash, with
  deny entries inside it. This isn't verified on this host. If it's false,
  no option meets R16 without a Claude Code change.
- koto reads a session directory copied into another store as that session.
  If it doesn't, decide answers in place under the same refusal rules.
- Hooks the staged session launches inherit `KOTO_HOME` from the
  environment niwa sets.
- The workflow plugin addresses the acceptance question to a session name
  niwa passes as an identifier (a change listed in R23).

#### Chosen: A per-handle koto store outside the instance, split into `live/` and `decided/`

niwa creates `~/.niwa/w-<key>/watch-koto/<handle>/live/` and launches the
staged session with `KOTO_HOME` pointing there. It adds that directory alone
to the session's sandbox write allowance, with koto's trust and identity
files inside it denied (`config.toml`, `trust.toml`, `owner/`, `host-id`,
`.host-id.*`, `prompt-uses/`). The workflow runs there, so its state
survives instance removal. `niwa watch decide` checks the caller first. It
then stops the session for good and refuses on any sign of tampering (a
symlink, a hard link, or a file type other than a regular file). Next it
copies the session directories into a fresh `decided/` store, so it never
runs koto against a store the session could write. There it records an
`accept` decision (`--by person:<handle>` or the coordinator's session,
outcome, repository, path, commit, with the authority in the reason) and
the answer to the waiting question, citing that decision. It pins both
sessions so koto never removes them, then makes `live/` read-only. Each step
can be re-run safely after a crash. Under the current koto release, a
person's answer can't be recorded from a terminal without a harness prompt.
That's why the workflow plugin addresses the question to a session name
niwa supplies, and decide answers as that session.

#### Alternatives Considered

- **The default koto store, with only the session's own directory
  allowlisted.** Rejected: koto can't create sessions with one directory
  writable, session names aren't known at launch, and widening the grant
  would expose the developer's other sessions and the owner signing key.
  That key would let the session forge an answer to its own question.
- **State inside the instance, copied out by decide.** Rejected: a reap
  before decide loses the provisional decisions, and every removal path
  would need a copy step.
- **Workflow state in the instance, decision in the developer's default
  store.** Rejected: the answer would sit beside the workflow instead of
  answering its question, and the state wouldn't survive removal.
- **One shared watch store per workspace.** Rejected: any staged session
  could rewrite its siblings' records.
- **The per-handle store answered in place.** Kept only as the fallback,
  because decide would run uncontained koto against a store the session
  wrote.

### Decision 4: Finding the eligible coordinator

Resolved inline.

R18 lets a coordinator decide only when niwa's own records tie it to the
session that authored the accepted document.

Key assumptions:

- A session's authority record names its dispatcher.
- A workflow run may rename its branch, so the match has to rest on the head
  commit, not on the branch name alone.

#### Chosen: Match the merged pull request's head against launch-record instances, then read the dispatcher

Decision 2's per-document read returns the merged pull request's head ref
and head oid. At staging, niwa walks the workspace's launch records. For
each one whose instance still exists, it checks whether that instance's
clone of the repository has a branch with the head ref's name whose tip is
the head oid. On exactly one match it reads that session's dispatcher from
its authority record and writes it, with the dispatch id, into the staged
record as the eligible coordinator. Zero matches, several matches, a removed
instance or a session with no dispatcher all name no coordinator, and only
the developer may decide. This fails closed, as the PRD's limitations
accept.

#### Alternatives Considered

- **Trust a marker in the pull request body or its commits.** Rejected:
  whoever wrote the pull request can forge it.
- **A push ledger recording each branch a session pushes.** Rejected: a new
  store and a new hook for one lookup.
- **Let any coordinator decide.** Rejected: R18 rules it out.

## Decision Outcome

The four decisions fit as one path through a pass. The seam (Decision 1)
keeps the pass as the single owner of lock, cleanup, liveness and the cap,
so the document source only polls, decides and stages. Its poll (Decision 2)
spends one cached call per quiet repository. When a repository moves, it
reads exactly what it needs: the watched documents' status, whether a
next-stage document exists, and the merged pull request behind each changed
document. That pull request head feeds the coordinator lookup (Decision 4)
at staging, so finding the decider costs no extra poll call.

Staging reuses the review path: a full instance, the root share, the review
settings and hooks, and a prompt of identifiers only, here an invocation of
`/scope <topic>` with the repository, path and commit. The one addition is
the per-handle koto store (Decision 3). It's the only path outside the
instance the session may write, and it holds the workflow's state and, later,
its decision. `niwa watch decide` is the one way to close the loop. It
checks the caller against the staged record, copies the finished session out
of reach of the session that wrote it, and records the decision there. niwa
keeps no decision content of its own, and when a coordinator decides, the
workflow plugin also records the milestone verdict in the coordinator's own
session.

The three workflow-plugin changes the PRD names are prerequisites. Until
they ship, the criteria that need them run against a stub of the plugin
side.

## Solution Architecture

### Overview

One pass, two sources. `runWatchPass` takes the pass lock, runs the
preflight and scope, prunes staged records of both kinds, checks liveness,
computes the budget, and then asks each enabled source to poll and decide.
It merges the plans in a fixed order, applies the budget, and stages what
fits. The review source is today's code behind the interface. The document
source is new, and so are the per-handle koto store and the `niwa watch
decide` command.

### Components

- **`watch.Source` (internal/watch/source.go).** The interface from Decision
  1, plus a `Plan` type carrying the source name, a stable item key, a
  kind (fresh, no-op, deferred, continue) and an ordering key.
- **Review source (internal/watch/source_review.go).** Wraps the existing
  poll, handled set, `Decide` and `stageReview`. No behavior change.
- **Document source (internal/watch/source_documents.go).** Implements the
  poll of Decision 2 and the observed-acceptance rule. It owns
  `.niwa/watch/documents.json` with a schema version, a `baseline` block
  (whether the last pass ran with the source enabled), a per-repository ETag
  and tip oid, and per-document entries keyed by `owner/repo:path`.
- **Frontmatter scanner (internal/watch/frontmatter.go).** Reads only the
  `status:` value from a bounded byte slice. It never evaluates anything.
- **GitHub GraphQL calls (internal/github/docs.go).** Two queries: the
  directory listing at a commit, and a document read that returns the text,
  the last commit touching the path, and the associated merged pull
  request's head ref and oid.
- **Document staging (internal/cli/watch_documents.go).** Provisions the
  instance and writes the root share and review settings exactly as
  `stageReview` does. It creates the per-handle koto store, adds its write
  allowance and denies to the settings, looks up the eligible coordinator,
  writes a staged record with `kind: document`, and launches detached with
  identifiers only.
- **Coordinator lookup (internal/watch/coordinator.go).** Decision 4 against
  the launch store and authority records.
- **Decision command (internal/cli/watch_decide.go).** `niwa watch decide
  <handle> accept|discard`. It checks the caller, takes the session out of
  service, checks for tampering, copies `live/` to `decided/`, records the
  decision and answer through koto with a fixed environment, pins the
  sessions, and seals `live/`.
- **Config (internal/config).** `[watch] documents = true` in the workspace
  config. It holds no other key, and nothing in it names a document type or
  a stage.

### Key Interfaces

```go
type Source interface {
    Name() string
    Poll(ctx context.Context, scope Scope) ([]Candidate, error)
    Decide(cands []Candidate, live Liveness) []Plan
    Stage(ctx context.Context, p Plan) (StagedRecord, error)
    Commit(p Plan, rec *StagedRecord) error // record observed/staged in the source's state
}
```

The staged record for a document carries `kind: "document"`, `repo`,
`path`, `commit`, `topic`, `koto_root`, `eligible_coordinator` (a session
name and dispatch id, or empty), and `decided` (empty until decide succeeds).

The launch prompt is fixed text plus four identifiers:
`/scope <topic>`, the repository, the path and the commit, with the
staged-session marker the workflow plugin reads to run the draft-then-wait
mode. No document text is placed in it.

`niwa watch decide` exits 0 on a recorded decision. It exits non-zero with a
refusal word on a refused caller (`not-eligible`), a draft already decided
(`already-decided`), a store showing tampering (`store-tampered`), or a
session not yet waiting on its question (`not-waiting`).

### Data Flow

1. The timer fires `niwa watch --once --scheduled`, which takes the pass
   lock.
2. The pass prunes both kinds of staged record and computes liveness and
   the budget.
3. The review source polls as today. The document source checks each
   watched repository's tip with its ETag and, for each moved repository,
   lists the documents and reads the changed ones.
4. Each source decides. The document source plans `fresh` for an observed
   acceptance with no next-stage document and `no-op` otherwise. A baseline
   pass plans no `fresh` at all.
5. The pass merges the plans in order and applies the cap. Deferred plans
   are reported and not committed.
6. For each plan that fits, its source stages it. Document staging creates
   the koto store and instance, resolves the coordinator, and launches
   detached. On success the source commits the plan. On a launch failure it
   reports the failure and doesn't commit, so the next pass retries.
7. The staged session runs `/scope <topic>` in the draft-then-wait mode.
   It drafts the next stage, reviews it, takes earlier choices provisionally,
   and raises the acceptance question addressed to the session name niwa
   gave it.
8. The developer or eligible coordinator runs `niwa watch decide`. The
   record lands in `decided/` and the staged record is marked decided. A
   later pass prunes the session as it does a finished review.

## Implementation Approach

### Phase 1: The seam, with no behavior change

- Add `watch.Source`, `Plan` and the merged-order budget application.
- Move the review path behind the interface. The existing review tests and
  the characterization tests must pass unchanged.
- Add the optional `kind` field to the staged record and teach prune and
  liveness to walk both kinds.

### Phase 2: The document poll and state

- Add the frontmatter scanner with table tests (quoted values, missing
  block, CRLF, size cap).
- Add the two GraphQL calls with a fake-server test that counts calls per
  pass (the call-count criteria).
- Add the document state file, the baseline rule, observed-acceptance
  detection, next-stage existence and the `[watch] documents` key.

### Phase 3: Staging a contained document session

- Add document staging on the review settings path, the per-handle koto
  store and its write allowance and denies, and the identifiers-only
  prompt.
- Add the coordinator lookup with launch-record and authority fixtures.
- Add pre-release checks: hook tests with synthetic tool input for fetch,
  `curl`, out-of-instance writes, tool-server calls and `gh` writes; a
  settings check that the koto store is the only allowed path outside the
  instance; and a canary test for the prompt.

### Phase 4: The decision command

- Add `niwa watch decide` with caller checks, tamper checks, the
  `live/`-to-`decided/` copy, koto recording with a fixed environment,
  pinning and sealing. Tests run against a stub of the workflow-plugin side
  until its changes ship.

### Phase 5: Documentation and functional coverage

- Extend `docs/guides/watch-reviews.md` (or add a sibling guide) to cover
  the document source, its config key, the decide command and its refusal
  words.
- Add a `@critical` functional scenario: an accepted BRIEF in a local bare
  repository with a fake forge leads to one staged record, and a second pass
  stages nothing.

### Dependencies outside niwa

Three workflow-plugin changes come first:

- the forward move from an accepted PRD;
- the draft-then-wait mode with the acceptance question addressed to a
  session name niwa passes;
- the authority field on the coordinator's milestone verdict.

Phases 1 and 2 don't need them. Phases 3 and 4 can land against the stub,
but the live criteria wait for the plugin changes.

## Security Considerations

**Document text is untrusted input.** A merge proves a reviewer accepted
the document, not that its text is safe to act on. The poll extracts only
the `status:` value, with a bounded scanner (64 KiB) that evaluates nothing.
The text never enters a prompt, a state file or a log line, and a canary
test holds that line. The staged session reads the document from its own
clone, under the same containment a staged review gets. The pull request
head ref and oid are used only in an exact comparison against local branch
tips and are never passed to a shell.

**Permission scope.** The staged session runs with the developer's
credentials and root share, as a review does. Web fetch, network egress,
tool-server calls and session commands are denied, so `gh` writes and
`git push` fail. Its one write path outside the instance is its own
per-handle koto store, with koto's trust and identity files (`config.toml`,
`trust.toml`, `owner/`, `host-id`, `.host-id.*`, `prompt-uses/`) denied
inside it. Without those denies the session could forge a verified answer
to its own question.

**The decision command trusts nothing the session wrote in place.** `niwa
watch decide` runs uncontained as the developer. It checks the caller
against the staged record before anything else. It stops the session, then
refuses on a symlink, a hard link or any non-regular file in the store. It
copies regular files into a fresh `decided/` store and runs koto there with
a fixed environment, so a session-planted koto config or workflow file
can't change what decide executes.

**Dependencies and data.** No library is added. State files hold
repository names, paths, oids, commits and handles. Decision records hold
the decider, authority, outcome, document identity and time. No credential
is written anywhere.

**Residual risk.** The sandbox write allowance for the koto store isn't
verified on a live host. The pre-release check asserts that the settings
carry it, and the live run is dogfood after release. Hard links into
`live/` aren't verified on macOS, so `required` isn't claimed there until
they are. A forged coordinator match needs write access to the developer's
local launch records, which puts it outside the threat a hostile document
poses.

## Consequences

### Positive

- The review source and the document source share one lock, cap, cleanup
  and liveness walk. A third source later is one more implementation of the
  interface.
- A quiet pass costs one cached call per repository, and a moved repository
  a small fixed count.
- The decision record lives in the workflow's own record and survives
  instance removal, with no niwa-owned decision store to reconcile later.
- Containment changes land once for reviews and documents.

### Negative

- The design depends on three workflow-plugin changes before its live
  criteria can pass.
- The per-handle koto store is a second place, besides the instance, that
  a staged session writes and that cleanup must handle.
- The coordinator lookup fails closed whenever the authoring instance is
  gone, so many coordinator-driven drafts can be decided only by the
  developer.
- Two GraphQL queries add a request shape the GitHub client didn't have.

### Mitigations

- Phases 1 and 2 ship without the plugin changes, and phases 3 and 4 land
  against a stub, so niwa's side is reviewable before the plugin's.
- Prune removes a decided handle's `live/` with its instance and keeps
  `decided/`. A reap that finds an undecided store keeps it, so nothing a
  person still has to decide is lost.
- The fail-closed lookup is in the PRD's known limitations, and the
  developer can always decide.
- The GraphQL calls sit behind the same client, auth and fake-server test
  harness as the REST calls.
