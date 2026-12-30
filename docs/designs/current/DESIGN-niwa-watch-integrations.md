---
schema: design/v1
status: Current
problem: |
  The watch pass in internal/cli/watch.go is built around one source: it polls
  review-requested pull requests, keys its dedup state on PR identities, and
  stages a PR-shaped record and prompt. Adding accepted documents as a second
  source needs a seam the two share (lock, preflight, cleanup, liveness, cap),
  a poll that reads document status from a forge without a YAML dependency,
  a staged session that runs a workflow to its acceptance question inside the
  review containment, and a decision command that records who decided, on
  what authority, and when.
decision: |
  Put both sources behind an in-process source interface. The pass keeps the
  lock, cleanup, liveness and budget and hands the budget to each source in
  order, reviews first. The document source checks each repository's tip
  with an ETag, and when it moved, lists the watched directories in one
  GraphQL query and reads each changed document in one more, taking only its
  status line and its merged pull request's head. Staging reuses the review
  path and adds one write path, a per-handle koto store outside the
  instance. `niwa watch decide` checks the caller, checks the store for
  tampering, stops the session, checks it again, copies the store out of
  the session's reach, and records the decision and the
  answer to the waiting question there. An eligible coordinator is found by
  matching the merged pull request's head against launch-record instances.
rationale: |
  The interface keeps the review source's state and behavior unchanged and
  gives a later source one thing to implement. The ETag and GraphQL reads
  meet the call budget without a YAML library or a fetch. A per-handle store
  is the only layout that lets a contained session write its workflow state,
  keeps that state after instance removal, and keeps koto's trust files and
  the developer's other sessions out of reach. Copying before recording means
  decide never runs koto against files the session could write. Matching on
  the head commit fails closed, which the PRD accepts.
upstream: docs/prds/PRD-niwa-watch-integrations.md
decision_provenance: inline-resolved
---

# DESIGN: niwa watch integrations

## Status

Current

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
   plus one per changed watched document when it has (R22). The PRD names
   the three as the tip read and two directory listings; any listing shape
   that stays within three calls meets it, and the next-stage check (R4)
   also needs the design and plan directories. It must tell a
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
   staging time by matching the merged pull request's head branch and commit against
   the clones of niwa's launched sessions (Decision 4) and taking that session's dispatcher. Any other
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
returning candidates or an error, `Decide(candidates, live, budget)`
returning plans against the source's own state together with the budget it
used, and `Stage(plan)` and `Commit(plan)` to record a staged or observed
item in that state. `runWatchPass` keeps the lock, preflight, scope, prune,
liveness and budget. It polls every enabled source, then hands the budget to
the sources in a fixed order: the review source first, then the document
source, which orders its own plans by repository and path. Each source's
`Decide` receives what the earlier sources left of the live cap and the
per-run bound and marks what doesn't fit as deferred. That's exactly how
today's `watch.Decide` already takes its bound, so the review source calls
it unchanged with the full budget. The pass then calls `Stage` and `Commit`
for each plan that fits. A deferred plan is reported and never committed, so
its source sees it again next pass. The review source wraps today's poll,
handled set, `Decide` and `stageReview` with no change to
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
more GraphQL query returns its text, capped at 64 KiB, and the path's
history between the previous pass's tip and the new tip (at most two
commits; GraphQL history can't stop at a commit, so the query asks for the
two newest commits touching the path and counts those newer than the
previous tip, which over-counts rather than under-counts), each with its associated merged pull request's head ref and head
oid. Decision 4 uses these only when exactly one commit in that range
touched the path, so the pull request is the one that made the change the
pass observed; with two or more, as when a later edit landed in the same
window, no coordinator is named and only the developer may decide. A
repository with no previous tip is on its baseline pass, which stages
nothing, so the case never reaches the lookup. A scanner reads the frontmatter block (a
first line of `---` up to the next `---`) and takes the first top-level
`status:` value, trimmed and unquoted. Anything else is unparseable and
reported, never staged (R2). Per document, the state keeps the last observed
status, blob oid, the commit at which it was seen Accepted, and the staged
handle. An observed move to Accepted from any other observed status is an
acceptance (R3), and so is a document first seen Accepted on a pass that
isn't a baseline pass, such as a BRIEF merged straight in as Accepted. The baseline pass of R5 records every current status
without staging.

An acceptance is recorded in the state as `pending` when the poll sees it,
and becomes `staged` (or `observed`, when a next-stage document exists) only
when the pass commits its plan. The document source plans every `pending`
entry on every pass, from its stored state, so a document deferred by the
cap or whose launch failed is staged on a later pass even though the
repository's tip and the document's blob oid no longer change. That retry
costs no forge call, which keeps R22's counts as they are. A poll that
reads a `pending` document again replaces what was stored: if it's no
longer Accepted, or its status is unparseable, the entry stops being
`pending` and records the status seen, so nothing is staged and a later
Accepted is a new acceptance (R3); if it's still Accepted with changed
text, it stays `pending` and its document commit moves to the new tip.

Staging runs in a fixed order: the source writes the entry as `launching`
with the handle it minted; staging writes the staged record with
`launched` unset; it launches the session; it sets `launched` on the
record; the pass commits the entry as `staged`. The next pass recovers
from a crash at any point by what it finds:

- a `launching` entry whose record has `launched` set: the launch
  happened, so it commits the entry as `staged` and launches nothing;
- a `launching` entry whose record has `launched` unset: it checks the
  jobs directory for a session under that handle. A live one is adopted
  (it sets `launched` and commits `staged`); with none, it removes the
  record, the instance and the `live/` store, and plans the entry again;
- a `launching` entry with no record: it plans the entry again.

Prune skips records whose entry is still `launching`; the pass above
handles them. So no crash leads to a second session for one acceptance or
to an acceptance lost with no session.

A new acceptance of a document whose earlier draft is still live or
undecided stays `pending`: the source plans it as deferred, reported as
waiting on the earlier draft, until that draft is decided or cleaned up,
and then stages it. The state holds one handle per document at a time.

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
  If it doesn't, decide refuses rather than run koto against a store the
  session could write. A check before staging is built settles this
  (Implementation Approach).
- Hooks the staged session launches inherit `KOTO_HOME` from the
  environment niwa sets.
- The workflow plugin addresses the acceptance question to a session name
  niwa passes as an identifier (a change listed in R23).

#### Chosen: A per-handle koto store outside the instance, split into `live/` and `decided/`

niwa creates `~/.niwa/w-<key>/watch-koto/<handle>/live/` and launches the
staged session with `KOTO_HOME` pointing there. It adds that directory alone
to the session's sandbox write allowance, with koto's trust and identity
files inside it denied (`config.toml`, `trust.toml`, `owner/`, `host-id`,
`.host-id.*`, `home-id.json`, `prompt-uses/`). The workflow runs there, so its state
survives instance removal. `niwa watch decide` checks the caller first. It
refuses on any sign of tampering (a symlink, a hard link, or a file type
other than a regular file) before it stops the session for good, and again
after. Next it
copies the session directories into a fresh `decided/` store, so no koto
verb runs against a store the session could write. Even the waiting check
runs `koto status` on a snapshot of `live/`, never on `live/` itself. There it records a
decision (`--by person:<name>`, the developer's koto person name or the coordinator's session, the outcome
`accepted` or `discarded`, repository, path, commit, with the authority in
the reason) and
the answer to the waiting question, citing that decision. It pins both
sessions so koto never removes them, then makes `live/` read-only. A decide
that crashed after recording is finished by the next decide on the handle,
as step 1 of the decision command describes; it records no new decision
and reports `already-decided`. Under the current koto release, a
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
- **The per-handle store answered in place.** Rejected, and not kept as a
  fallback: decide would run uncontained koto against a store the session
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

The three workflow-plugin changes the PRD names are needed before the live
criteria can pass, not before niwa's code lands. Until they ship, the
criteria that need them run against a stub of the plugin side.

## Solution Architecture

### Overview

One pass, two sources. `runWatchPass` takes the pass lock, runs the
preflight and scope, asks each enabled source to poll, prunes staged
records of both kinds, checks liveness and computes the budget. Poll stays
before prune, as today, because the review prune reads the review poll's
requested set. It hands
the budget to each source's decide step in a fixed order, reviews first,
and stages the plans that fit. The review source is today's code behind the interface. The document
source is new, and so are the per-handle koto store and the `niwa watch
decide` command.

### Components

- **`watch.Source` (internal/watch/source.go).** The interface from Decision
  1, plus a `Plan` type carrying the source name, a stable item key, a
  kind and an ordering key. The kinds are today's review kinds (fresh,
  no-op, deferred, continue). The document source uses only fresh, no-op
  and deferred: a document never continues an earlier session, because a
  staged draft that is still live already holds that document's handle.
- **Handle.** The staged record's existing handle, an id niwa mints at
  staging. For a document it names the instance, the koto store directory
  and the staged record, and it's the argument `niwa watch decide` takes.
- **Review source (internal/watch/source_review.go).** Wraps the existing
  poll, handled set, `Decide` and `stageReview`. No behavior change.
- **Document source (internal/watch/source_documents.go).** Implements the
  poll of Decision 2 and the observed-acceptance rule. It owns
  `.niwa/watch/documents.json` with a schema version, a per-repository ETag
  and tip oid, and per-document entries keyed by `owner/repo:path`. The file
  exists only while the source is enabled. A pass with the source off
  removes it if present and makes no forge call, so its state matches a
  workspace from before this feature (AC11). A pass with the source on that
  finds no file is the baseline pass of R5, which is how "the previous pass
  ran with it disabled" is detected without a disabled pass writing
  anything. The baseline is kept per repository: each repository entry
  carries `baselined`, set only when that repository's listing and reads
  succeed on a pass. A repository with no entry or with `baselined` unset,
  whether its baseline poll failed or it was added to the workspace later,
  gets a baseline pass of its own on its next successful poll, recording
  its Accepted documents as observed and staging none. Each per-document
  entry also keeps the merged pull request's head ref and oid, so a
  document retried after a deferral or a failed launch still gets its
  eligible coordinator.
- **Frontmatter scanner (internal/watch/frontmatter.go).** Reads only the
  `status:` value from a bounded byte slice. It never evaluates anything.
- **GitHub GraphQL calls (internal/github/docs.go).** Two queries: the
  directory listing at a commit, and a document read that returns the text
  and the path's history as Decision 2 describes: up to two commits that
  touched the path since the previous pass's tip, each with its associated
  merged pull request's head ref and oid.
- **Document staging (internal/cli/watch_documents.go).** Provisions the
  instance and writes the root share and review settings exactly as
  `stageReview` does. It checks the installed koto's version against the
  range the store's deny list was written for and refuses to stage outside
  it. It creates the per-handle koto store, adds its write allowance and
  denies to the settings, gives the file guard hook the same allowed root
  and the same denied names, looks up the eligible coordinator, writes a
  staged record with `kind: document`, and launches detached with
  identifiers only.
- **Prune of document records (internal/watch/prune.go).** Extends today's
  prune. A decided record's `live/` store is removed and `decided/` is kept.
  A discarded record's instance is removed with it. An accepted record's
  instance is kept, because the draft the decider publishes lives there
  (R17); prune removes that record only once the developer has removed the
  instance with `niwa destroy`. A session waiting on its question is
  live, so prune leaves it alone. An undecided record whose session has
  ended (closed from the agent view without an answer) is cleaned up as a
  review's is: the record, the instance and the `live/` store are removed,
  no decision record is written, and the document stays `staged` in the
  source's state, so it isn't staged again (R21). Prune skips the
  pull-request freshness check for document records.
- **Coordinator lookup (internal/watch/coordinator.go).** Decision 4 against
  the launch store and authority records. A clone may have been written by a
  session, so the lookup never runs git there. It first checks the
  forge-supplied head ref against git's ref-name rules and refuses one with
  `..`, a leading `/` or `-`, or a control character. It reads the branch's ref
  file and `packed-refs` directly, opening each without following links,
  and compares the oid. It walks only launch records of dispatched
  sessions; instances that `niwa watch` staged, review or document, are
  skipped, so a staged session can't plant a branch that makes its own
  dispatcher eligible.
- **Read guard hook.** A PreToolUse hook on Read, Glob and Grep, beside
  the file guard hook on Write and Edit, refusing the developer's default
  koto home, every other handle's store and this handle's `decided/`. It
  resolves symlinks before matching, as the file guard does. It refuses a
  path, search root or glob pattern that equals, lies inside, or contains a
  denied path, so a Grep rooted at the home directory or `~/.niwa`, or an
  absolute Glob pattern reaching a denied path, is refused too. Hook tests
  cover ancestor roots and absolute patterns.
- **Decision command (internal/cli/watch_decide.go).** `niwa watch decide
  <handle> accept|discard`. It runs these steps in order:
  1. Check the caller (below), then take the pass lock. If `decided/`
     holds a decision for this handle, an earlier decide got that far, and
     this run finishes it instead: it answers the waiting question in
     `decided/` if it's still open, citing that decision; sets `decided`;
     pins and seals if not yet done; records no new decision; and reports
     `already-decided`. Each of those steps checks before it writes, so
     repeating them is safe. If `decided/` exists with no decision (a crash
     during step 6 or 7), it and any export for the handle are removed and
     the run goes on as a fresh one.
  2. Print the repository, path and commit from niwa's own staged record,
     never from the store.
  3. Refuse `not-waiting` unless the session is waiting (below). The check
     copies `live/` into a scratch snapshot with the same rules as step 6
     (no links followed, regular files only, 4096 files or 64 MiB), then
     runs `koto status`, which is read-only and runs no gate, on the
     snapshot in the same fixed environment as step 7, with a 10-second
     timeout. koto never touches `live/`, and a premature decide leaves a
     draft that's still being written running. The snapshot is removed
     afterwards.
  4. Stop the session and confirm no process remains that has its working
     directory or any open file inside the instance or `live/`, killing the
     session's whole process group first; when that can't be confirmed,
     refuse (`stop-unconfirmed`) and record nothing. Before the stop, the
     step 5 check runs once on the running session, so tampering already
     there refuses (`store-tampered`) with the session left running and
     nothing recorded.
  5. Check the store for tampering, on the stopped session.
  6. Copy `live/` to `decided/`, opening each file without following links
     and stopping at 4096 files or 64 MiB, then run the tamper check again
     on the copy, the existing-answer refusal included, so nothing changed
     in `live/` during the copy reaches a recorded decision. For `accept`,
     this step also exports the draft (below); an export past its caps
     stops with `copy-limit` like the store copy. So every refusal comes
     before anything is recorded, and a recorded acceptance always has its
     export.
  7. Run koto there with a fixed environment: an absolute path to the koto
     niwa resolved, `HOME`, `KOTO_HOME` set to `decided/`,
     `KOTO_WORKFLOWS_DIR` set to a niwa scratch directory, and nothing else.
  8. Record the decision and the answer, with the time decide takes from
     the clock in UTC.
  9. Set the staged record's `decided`, then pin the sessions and seal
     `live/`.

  Decide holds the pass lock from step 1 to step 9, so no pass prunes the
  draft between the stop and the `decided` mark. When a pass holds the
  lock, decide waits up to 60 seconds for it, then refuses (`busy`) and
  records nothing. Prune checks `decided/` for a decision before cleaning
  up an undecided record, so a decide that crashed after recording leaves
  a decided draft, not a cleaned-up one. A refusal after step 4
  (`store-tampered`, `copy-limit` or `koto-failed`) records no decision,
  removes any partial `decided/` and export, and leaves the record undecided with its
  session ended, so the next pass cleans it up as a draft closed without an
  answer (R21). `stop-unconfirmed` records nothing and leaves the record
  as it is, but not always the session: its message says what the stop did
  before it gave up (claude stop, and how many of the session's processes it
  killed), so a partial kill round isn't reported as a session left
  untouched. Prune treats it by liveness like any other record. The document stays `staged`,
  so it isn't staged again; the refusal is printed.

  `accept` records outcome `accepted`, and the waiting question gets the
  answer that ends the staged workflow accepted. That answer goes into the
  copy in `decided/`; the stopped session isn't resumed, and the draft stays
  in the staged instance (R17). At step 6 `accept` exports the draft: it copies
  the instance clone's `docs/` tree to
  `~/.niwa/w-<key>/watch-drafts/<handle>/`, opening each path component
  without following links, copying regular files only (a file with more
  than one hard link is refused, and copies get the developer's default
  mode, not the session's), and stopping with
  `copy-limit` past the same size and count caps as the store copy. It
  runs no git and reads nothing outside `docs/`. The export's path is
  printed with the record, and the decider publishes from it. The staged
  instance's `.git/config`, hooks and agent settings were written by the
  session, so decide's output and the guide say not to run git or an agent
  in that instance; it's kept only so the developer can look at it. The
  export is the developer's to delete, like `decided/`; no pass removes it,
  and the staged session can't write it, since it's outside the instance. `discard` records outcome `discarded`, and
  the
  question gets the answer that ends the draft unaccepted. Both cite the
  same record. `decide --json` prints that record. niwa never writes into a
  coordinator's session: when the decider is a coordinator, its workflow
  records the printed record as its milestone verdict, which is the third
  workflow-plugin change under Dependencies. The session is waiting when koto's status for the session
  name niwa supplied shows an open question addressed to that name; when no
  such question is open, decide refuses with `not-waiting`.

  **Caller check.** It runs in this order, and the first rule that matches
  decides:
  1. A process carrying the staged-session marker, or with a working
     directory inside any staged instance, is refused (`not-eligible`).
  2. A process that `niwa authority check` binds to a niwa-launched session
     is a session, never the developer. It's accepted only when that session
     is the staged record's eligible coordinator, and refused
     (`not-eligible`) otherwise, so a coordinator that isn't eligible can't
     pass as the developer.
  3. A process is the developer only on a positive answer that it belongs
     to no session: `niwa authority check` reports `not-dispatched` with
     reason `no-mapping`. Every other answer is refused (`not-eligible`):
     `record-unusable`, `not-dispatched` with `hook-mapping` or
     `other-instance`, and any error or unreadable result. The check fails
     closed, so a worker whose binding is damaged or predates the binding
     can't pass as the developer; the developer whose agent chat carries a
     hook mapping runs decide from a plain terminal instead.

  These are second lines. The first is containment: the staged
  session's sandbox can't write `decided/`, the staged record or the watch
  state, so a decide it starts fails on its first write.
- **Config (internal/config).** `[watch] documents = true` in the workspace
  config. Its one other key is `reviews`, which defaults to on; a
  documents-only workspace sets `reviews = false` so the pass stages no
  review sessions. Nothing in the table names a document type or a stage.

### Key Interfaces

```go
type Source interface {
    Name() string
    Poll(ctx context.Context, scope Scope) ([]Candidate, error)
    Decide(cands []Candidate, live Liveness, budget Budget) ([]Plan, Budget) // returns plans and the budget left
    Stage(ctx context.Context, p Plan) (StagedRecord, error)
    Commit(p Plan, rec *StagedRecord) error // record observed/staged in the source's state
}
```

The staged record for a document carries `kind: "document"`, `repo`,
`path`, `commit`, `topic`, `koto_root`, `eligible_coordinator` (a session
name and dispatch id, or empty), and `decided` (empty until decide succeeds).
Document records are keyed by handle, not by pull request number, in the
live map and in the cap count, so they never collide with review records.

The launch prompt is fixed text plus four identifiers: `/scope <topic>`,
the repository, the path and the commit. The topic comes from the watched
document's file name and must match `^[a-z0-9][a-z0-9-]{0,63}$`. The
repository must match the forge's owner/name form, the path one of the
watched directories plus that file name, and the commit a 40-character hex
oid. Anything else is reported and not staged. No document text is placed
in the prompt.

The staged-session marker is one environment variable,
`NIWA_STAGED_SESSION`, set to the session name niwa supplies for the
acceptance question. The workflow plugin reads it to run the
draft-then-wait mode and to address its question. Its exact name is part of
the plugin change R23 lists.

`niwa watch decide` exits 0 on a recorded decision. It exits non-zero with a
refusal word on a refused caller (`not-eligible`), a draft already decided
(`already-decided`), a held pass lock (`busy`), a stop it couldn't confirm
(`stop-unconfirmed`), a
store showing tampering (`store-tampered`), a copy over the file or size
limit (`copy-limit`), koto failing on the copy (`koto-failed`), or a
session not yet waiting on its question (`not-waiting`).

### Data Flow

1. The timer fires `niwa watch --once --scheduled`, which takes the pass
   lock.
2. The review source polls as today. The document source checks each
   watched repository's tip with its ETag and, for each moved repository,
   lists the documents and reads the changed ones.
3. The pass prunes both kinds of staged record and computes liveness and
   the budget.
4. Each source decides. The document source plans `fresh` for an observed
   acceptance with no next-stage document and `no-op` otherwise. A baseline
   pass plans no `fresh` at all.
5. The review source decides first with the full budget, and the document
   source decides with what remains. Plans that don't fit are marked
   deferred, reported, and not committed.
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
   later pass removes a discarded draft's instance; an accepted draft's
   instance stays until the developer removes it, so the decider can
   publish the draft from it.

## Implementation Approach

The order follows risk. The seam comes first because it's a refactor with
no behavior change. The two assumptions Decision 3 rests on are checked
before any staging code is built on them. Then come the poll, staging and
decide, each testable on its own.

### Phase 0: Check Decision 3's assumptions

- Check, with a throwaway settings document and a sandboxed Bash call,
  that Claude Code allows writes to one added path outside the working
  directory and honors deny entries inside it.
- Check that koto reads a session directory copied into a fresh store and
  can record a decision and an answer there.
- Check that none of the koto verbs decide runs (`decisions record`,
  `decisions answer`, `session` pinning, and the `status` read of the
  waiting check's snapshot) evaluates a gate or runs a
  command named in the copied session's template: plant a command gate in a
  copied session and confirm it never runs. Decide never runs `koto next`,
  `init`, `rewind` or `cancel` on the copy.
- Check where koto reads the key it signs an answer with, and that the
  sandboxed session can't read it: the developer's default koto home, every
  other handle's store and this handle's `decided/` are read-denied for Bash and refused by the read guard hook for Read, Glob and Grep, and a
  sandboxed Bash read and a Read tool call on each both fail.
- If any check fails, stop and revisit Decision 3 before Phase 3. Phases
  1 and 2 don't depend on these checks.

### Phase 1: The seam, with no behavior change

- Add `watch.Source`, `Plan` and the ordered hand-off of the budget.
- Move the review path behind the interface. The existing review tests and
  the characterization tests must pass unchanged.
- Add the optional `kind` field to the staged record and teach prune and
  liveness to walk both kinds.

### Phase 2: The document poll and state

- Add the frontmatter scanner, the two GraphQL calls and a fake forge that
  counts calls per pass.
- Add the document state file, the baseline rule, observed-acceptance
  detection and next-stage existence, behind a test-only switch. The poll
  produces plans that nothing stages yet.

### Phase 3: Staging a contained document session

- Add document staging on the review settings path, the per-handle koto
  store and its write allowance and denies, the matching guard-hook root,
  the koto version check, identifier validation and the identifiers-only
  prompt, and the read guard hook on Read, Glob and Grep.
- Add the `[watch] documents` key here, so the switch a user turns on
  always leads to working staging.
- Add prune of document records.
- Add the coordinator lookup with launch-record and authority fixtures,
  including a clone with a planted git config and hook that must not run,
  and a staged instance holding a look-alike branch that must be skipped.
- Add pre-release checks: hook tests with synthetic tool input for fetch,
  `curl`, out-of-instance writes, tool-server calls and `gh` writes; a
  settings check that the koto store is the only allowed path outside the
  instance; and a canary test for the prompt.

### Phase 4: The decision command

- Add `niwa watch decide` with handle validation (the form niwa mints handles in,
  checked before the handle is joined into any path), the caller check, the stop check, tamper
  checks, the bounded `live/`-to-`decided/` copy, koto recording with a
  fixed environment, pinning and sealing. Tests run against a stub of the
  workflow-plugin side until its changes ship.
- Add a `@critical` functional scenario for decide: a staged record and a
  stub store lead to a recorded accept, and a second decide refuses with
  `already-decided`.

### Phase 5: Documentation and staging coverage

- Extend `docs/guides/watch-reviews.md` (or add a sibling guide) to cover
  the document source, its config key, the decide command and its refusal
  words.
- Add a `@critical` functional scenario: an accepted BRIEF in a local bare
  repository with a fake forge leads to one staged record, and a second pass
  stages nothing.

### Dependencies outside niwa

Three workflow-plugin changes are needed before the live criteria pass:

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

**The identifiers in the prompt are validated.** The topic comes from the
document's file name and must match a strict slug pattern. The repository,
path and commit must each match their own fixed form. A value that doesn't
is reported and never staged. The session does read the untrusted document
itself, which is the same exposure a staged review has to a pull request.
Containment, not the prompt, is what bounds what that text can make it do.

**Permission scope.** The staged session runs with the developer's
credentials and root share, as a review does. The sandbox denies network
egress, so `gh` writes and `git push` fail there. The tool hooks deny web
fetch, tool-server calls and session commands, and catch `gh` writes as a
second line meant for accidents, not as the boundary. The review settings
keep unsandboxed commands disallowed. The session's one write path outside
the instance is its own per-handle koto store, with koto's trust and
identity files (`config.toml`, `trust.toml`, `owner/`, `host-id`,
`.host-id.*`, `home-id.json`, `prompt-uses/`) denied inside it. The file guard hook carries
the same root and the same denied names, so Write and Edit match the
sandbox. Without those denies the session could forge a verified answer to
its own question.

**Key custody.** A write allowance doesn't stop reads, so the sandbox also
read-denies the developer's default koto home, every other handle's store
and this handle's `decided/`. The OS sandbox covers Bash only, and Read,
Glob and Grep run outside it, so a read guard hook on those three tools
refuses the same paths, the way the file guard hook mirrors the write
denies for Write and Edit. The key koto signs an answer with stays in
the developer's koto home and is never placed in `live/`; Phase 0 confirms
where koto reads it and that the session can't. As a further line, the
tamper check refuses (`store-tampered`) a copied store that already holds
a decision record, or an answer, reversal or settlement for the waiting
question, so an answer
the session wrote for itself, signed or not, is never carried into
`decided/`.

**Koto on a copy the session wrote.** The copy holds the session's
workflow template and state, which the session could have changed. Decide
runs only koto verbs that record (`decisions record`, `decisions answer`
and pinning), never one that advances the workflow or evaluates its gates,
so a command planted in the template doesn't run as the developer. Phase 0
plants one and checks. The deny list names koto's files as they are today, so
staging refuses when the installed koto falls outside the version range the
list was written for.

**Self-approval.** Containment is what stops a staged session from deciding
its own draft. Its sandbox can't write `decided/`, the staged record or the
watch state, so a `niwa watch decide` it starts fails at its first write.
The caller check is the second line. It refuses a process carrying the
staged-session marker or running inside a staged instance, and it accepts a
coordinator only when `niwa authority check` binds the caller to the
recorded eligible coordinator. A decide also prints the document identity
from niwa's own record, so the person deciding sees what they're
accepting.

**The decision command trusts nothing the session wrote in place.** `niwa
watch decide` runs uncontained as the developer. It checks the caller
against the staged record before anything else. It refuses on a symlink,
a hard link or any non-regular file in the store while the session still
runs, so tampering already there doesn't stop it. Then it stops the
session and confirms no process is left in the instance, so nothing can
swap a file between the check and the copy, and refuses on the same signs
again. It copies regular files without
following links, up to 4096 files and 64 MiB, into a fresh `decided/` store
and runs koto there with a fixed environment, so a session-planted koto
config or workflow file can't change what decide executes. If koto can't
read the copy, decide refuses. It never falls back to the live store.

**Dependencies and data.** No library is added. State files hold
repository names, paths, oids, commits and handles. Decision records hold
the decider, authority, outcome, document identity and time. No credential
is written anywhere.

**Residual risk, escalated.** Two items need attention before release. The
sandbox write allowance for the koto store isn't verified on a live host:
Phase 0 checks it, and if it fails the design is revisited rather than
shipped with a weaker store. Self-approval rests first on that same
sandbox, so the same check covers it, along with the read denies on the
signing key. Decide's koto run on session-written state is safe only if
its recording verbs never evaluate gates, which Phase 0 also checks. With
the OS sandbox off, containment and self-approval protection are gone, so
staging refuses to stage a document session on a host whose sandbox isn't
active, whatever the `watch_sandbox` posture, as R16 states. Hard links into `live/` aren't
verified on macOS, so `required` isn't claimed there until they are.

**Residual risk, accepted.** A forged coordinator match needs writes to the
developer's launch records under `~/.niwa`. The staged session's sandbox
denies those writes, so a hostile document can't plant one. Another local
process running as the developer could, but it already holds the
developer's authority. One route needs no such write: a dispatched worker
can create a branch in its own clone at the public head commit. When the
real authoring instance still exists, that gives two matches and no
coordinator. When it's gone, the worker's dispatcher becomes the single
match and may decide. That coordinator already holds dispatch authority in
the workspace, and the developer can still decide. The PRD's known
limitations state this.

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
- Prune removes a decided handle's `live/` and keeps `decided/`; it removes
  a discarded draft's instance and keeps an accepted one's until the
  developer removes it. A draft still waiting on its question is live and kept; one
  closed without an answer is cleaned up like a review, as the PRD asks.
- The fail-closed lookup is in the PRD's known limitations, and the
  developer can always decide.
- The GraphQL calls sit behind the same client, auth and fake-server test
  harness as the REST calls.
