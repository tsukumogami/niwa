---
schema: design/v1
status: Planned
problem: |
  niwa stores one parent link per dispatched session and reads it in two
  senses: as the cap on what the session may hold, and as the session it
  reports to. A peer needs the cap and not the reporting line, so the link has
  to stay where the cap readers find it while a mark tells the five
  reports-to readers to stop following it, in a record an older niwa still
  reads safely and a later rewrite can't strip.
decision: |
  `niwa dispatch --peer` writes the parent link exactly as for a child and
  adds one optional member, `relation: "peer"`, to the two root records (the
  authority record and the lineage entry). The cap readers never consult it,
  so a peer stays capped by its launcher. One predicate, true only when both
  root copies say peer, makes the five reports-to readers drop the launcher:
  the check names no dispatcher and decider person, the caller subtree skips
  the peer, no koto dispatcher is set, and the orphan and review-coordinator
  paths see no parent. Every later rewrite of the authority record goes
  through one helper that keeps unowned members, and options are checked
  before the policy so mistakes are usage errors.
rationale: |
  Keeping the link and adding a mark that defaults to child means an older
  niwa, and any reader that forgets the mark, still caps the peer; clearing
  the link or bumping the schema would have read a peer as uncapped or
  unreadable. Filtering inside the subtree helper covers mode set, wait,
  retire and the later authority-change command at once. Reusing the
  existing no-dispatcher path keeps the check's vocabulary closed, and the
  rewrite helper settles record growth before the first rewrite exists.
upstream: docs/prds/PRD-peer-dispatch.md
decision_provenance: inline-resolved
---

# DESIGN: Peer dispatch

## Status

Planned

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
- on every later read, `dispatchersCap`, a method on `grantResolver` in
  `internal/cli/grant_resolve.go`, walks the lineage `parent_dispatch` chain, so narrowing a launcher's role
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

### Decision 1: How a peer is marked in the records

Resolved inline.

A peer has to keep its launcher where the cap readers look, and every reader
that means "reports to" has to be able to tell it apart from a child. The mark
lives in records an older niwa on the same host also reads, so its placement
decides what that older niwa sees.

Key assumptions:

- No niwa rewrites an authority record after launch today, so no older niwa
  can drop a new field by rewriting it.
- The root copies (`.niwa-lineage-authority/` and `.niwa-lineage/` at the
  workspace root) are the ones a workspace keeps out of an agent's write
  reach. The ephemeral-session guide lists the workspace root directory
  among the places to deny an agent writes to, and this feature names the
  two lineage directories there explicitly.

#### Chosen: a top-level `relation` member, parent fields filled as for a child

The authority record (both copies) and the lineage entry each gain one
optional top-level member, `relation`, written as `"peer"` for a peer
dispatch and left out for a child. Absent, and any value other than
`"peer"`, read as child. The parent fields (`parent_session_id`,
`parent_dispatch_id`, `parent_dispatch_source` in the record;
`parent_session` and `parent_dispatch` in the lineage entry) are filled
exactly as they are for a child. The session mapping also gets `relation`,
so `niwa list --json` can show it, but that copy is display only: no
decision reads it, because any process running as the same user can write
mapping files.

The requirements ask that a peer record its launcher through the same parent
link a child uses (R2) and that it stay capped by it on every read (R5). With
the parent fields untouched, every cap reader keeps capping without knowing
about peers, so the cap can't be lost by a reader that forgets the mark. A
reader that doesn't know `relation` reads a child: the record's parser decodes
into a map and ignores unknown keys, and the lineage parser keeps them in
`Parsed.Unknown`. That is what the requirements accept from an older niwa
(R13): capped, with the launcher as director. A child's records gain nothing,
so they stay byte-identical to today's (R23).

A reader that needs the mark takes `peer` only when every copy it reads says
`peer`. If the record and the lineage entry disagree, the session reads as a
child. Reading as a child never widens the session's authority; it only
restores the launcher's direction, which is the state before this feature.

#### Alternatives Considered

**Clear the parent fields and add `launcher_*` fields.** Readers that mean
"reports to" would stop following the link for free. Rejected: an older niwa
would read the peer as parentless and so uncapped by its launcher, which is
the one outcome the requirements rule out (R6, R13).

**A marker entry inside `grant`.** Rejected: existing readers count `grant`
entries as held authority, and the requirements forbid placing a new field
where a reader counts entries as held (R15).

**A `niwa.authority.record/v2` schema.** Rejected: an older niwa reads a newer
version as `LayerNewerVersion` and stops reading the grant, which breaks
reading a peer without error (R13) and buys nothing a v1 optional field
doesn't.

### Decision 2: Where the reports-to readers drop a peer's launcher

Resolved inline.

Five readers mean "reports to": the dispatcher seat in `niwa authority
check`, the caller subtree for `mode set`, `wait` and `retire`, the koto
dispatcher, the watcher's orphan path, and the review coordinator lookup in
`niwa watch`. Each has to stop treating the launcher as the peer's director
(R7 to R11), while the cap walk and `niwa lineage show` keep the link (R12).

Key assumptions:

- The authority-change command a later milestone adds will check its caller
  through `callerplace.Subtree`, as `mode set`, `wait` and `retire` do.

#### Chosen: one predicate, applied at each reader's entry point

`internal/workspace` gains `IsPeer(root, dispatchID string) bool`, beside
`ReadLineageEntry` and `ReadAuthorityRecord`. It goes there, not in
`internal/authority`, because `workspace` owns the root paths and readers,
and both `internal/lineage` and `internal/workspace` import `authority`, so
`authority` can't read either file without an import cycle. It reads
`relation` from the two root copies for that dispatch, the authority record
at `<root>/.niwa-lineage-authority/<dispatchID>.json` and the lineage entry
at `<root>/.niwa-lineage/<dispatchID>.json`, and answers true only when both
parse and both say `peer`. A missing file, a parse failure or a disagreement
answers false, which is a child. It never reads the instance copy or the
session mapping. Each reports-to reader calls it once, with the dispatch id
of the session it's about to treat as a dependant, at the point where it
takes the parent link:

- the check's dispatcher seat reads a peer as having no dispatcher. Today
  `WithoutDispatcher` is applied only on the never-dispatched path
  (`bindNotDispatched`, `internal/authority/bind.go`); a dispatched session
  goes through `CheckBound` (`internal/authority/check.go`), which calls
  `Decide` directly. So `BindReader.Parent` changes to return a launcher
  beside the `*CheckParent`. Its CLI implementation, `cliBindReader.Parent`
  in `internal/cli/authority_check.go`, which hands off to `checkParent`,
  calls `workspace.IsPeer` and, for a peer, returns no parent and the
  launcher. `CheckBound` takes the launcher and gains a new step in its
  per-point loop (it wraps nothing today): when the launcher is set, it
  wraps each `Decide` answer in `WithoutDispatcher`, so decider
  `dispatcher` becomes `person` with the existing ` (no dispatcher)` suffix,
  and the answer gains a separate `launcher` object. `CheckDoc.Text()`
  gains a `Launcher` branch beside its existing `Parent` one, which runs only
  when `Parent` is set. The peer fact is
  computed in `internal/cli` and passed in, because `authority` can't import
  `workspace`;
- `callerplace.ReadLinks` skips a lineage edge whose child is a peer, so
  `Subtree` and `Children` from the launcher, and from every session above
  it, don't hold the peer. `NamedChildren` also reads edges built from the
  session mapping's `parent_session_id`; for each of those it looks up the
  child's dispatch id and asks `IsPeer`, so the skip rests on the root
  copies, never on a mapping field. A mapping whose dispatch id is missing
  or invalid can't be asked about, so it stays a child. `NamedChildren`
  backs the hold refusal in `niwa wait` (`liveDependants` in
  `internal/cli/wait.go`), whose doc comment says a missed child would be
  stranded behind its parent's hold. A peer is the one dependant that
  refusal should miss: it reports to a person, so its launcher may hold or
  finish while it runs. The doc comments on `NamedChildren` and on `liveDependants` are
  rewritten to say peers are left out and why;
- dispatch writes no koto dispatcher for a peer (Decision 5);
- the orphan path and `FindEligibleCoordinator` treat a peer as having no
  parent session. The orphan path follows the parent link in two places:
  `parentEntry` for the session's own parent, and the ancestor veto walk
  (`ancestors` in `internal/cli/observe_orphan.go`), which climbs through
  each entry's `ParentSession` and `ParentDispatch`. The walk asks
  `IsPeer` for each entry before following its parent link, and a peer ends
  the walk with no ancestor found, so a live launcher never vetoes the
  orphan of a peer's child.

Filtering inside the subtree helpers covers every command that checks its
caller against the subtree, including the later authority-change command, so
a launcher can't change a peer's authority later (R16) without that command
having to know about peers. This feature tests `mode set`, `wait` and
`retire` against a peer; the authority-change milestone carries the same
refusal on a peer in its own acceptance criteria.

#### Alternatives Considered

**Record a second "director" link beside the parent link, empty for a peer.**
Rejected: two links that must agree, a field every older reader ignores, and
the five readers still change to read it.

**Drop the peer's edge when lineage is parsed.** Rejected: the cap walk in
`dispatchersCap` and `niwa lineage show` read the same edges and would lose
the launcher.

**Patch `mode.go`, `wait.go` and `retire.go` separately.** Rejected: a later
command that checks the subtree would miss the peer unless its author
remembered.

### Decision 3: How the authority record grows without loss

Resolved inline.

The record's writer rebuilds the file from a typed struct, so a rewrite drops
every key the writer doesn't know. Nothing rewrites the record after launch
today, but a later milestone will let a person or a dispatcher change a
session's authority, and other features will add fields too. The requirements
ask that a rewrite keep every field it doesn't own, including two features'
fields at once (R14), and that every new field read as no more authority when
ignored (R15).

Key assumptions:

- The later authority-change milestone adopts the helper this feature adds.

#### Chosen: one read-modify-write helper that keeps unowned members

`workspace.RewriteAuthorityRecord(root, instancePath, dispatchID, change)`,
where `change` is a `func(*authority.Record) error`, is the only way to rewrite a record after launch. It sits in
`internal/workspace` beside `writeRecordAt` and `ErrNewerVersionRecord`,
for the same import reason as `IsPeer`. `writeRecordAt` takes a typed
`Record` and marshals it, so the helper adds a byte-level atomic write of
the merged object beside it. It:

1. takes an exclusive lock on `<root>/.niwa-lineage-authority/<dispatchID>.lock`,
   beside the root copy, which it holds across both writes;
2. reads the root copy as a raw JSON object and refuses a newer-version
   record with `ErrNewerVersionRecord`, as launch does;
3. parses the typed record, applies `change` to it, and marshals only the
   members the rewrite owns: every typed member except `relation`, which it
   leaves as read;
4. merges those over the raw object, so every member the writer doesn't own
   keeps its bytes;
5. writes the same merged bytes to the root copy, then to the instance copy,
   each atomically on its own (temporary file and rename), and releases the
   lock.

The helper is the one write path for a record, at launch as well as after
it. Today three places write a record, all at launch: dispatch writes the
instance record and the root copy (`internal/cli/dispatch.go`), and `niwa
watch` writes its review's record (`internal/cli/watch_authority.go`).
`WriteAuthorityRecord` and `WriteAuthorityCopy` keep their names for those
callers but write through the helper's merge-and-write function, which with
no file on disk merges over an empty object and so writes today's bytes; the
child golden fixtures prove it. A guard test parses the module's non-test Go
files and fails if any function outside that write path both names the
record's location (`AuthorityRecordPath`, `AuthorityCopyPath`,
`AuthorityRecordFile`, `AuthorityCopyDirName`) and calls a file write, so a
later writer that bypasses the helper fails CI instead of quietly dropping
fields.

`relation` is written only at launch. The rewrite doesn't own it, so a
rewrite that fails between the two copies can't change whether the session
is a peer.

Atomicity is per file. A failure after the root copy is written leaves the
two copies differing only in members the rewrite owns.

Two rules go with it. A new field enters `v1Optional` with a default that
reads as no more authority than when the field is absent. And no new field is
placed inside `grant` or any other list a reader counts as held. An older
niwa has no rewrite path at all, so it can't strip a newer field.

#### Alternatives Considered

**A schema version per added field.** Rejected: every older niwa would read
newer records as newer-version and stop reading the grant, and each feature
would carry a migration.

**One sidecar file per feature beside the record.** Rejected: the cap would
read several files that can't be replaced together, and a missing sidecar
would be ambiguous between "not set" and "lost".

**Leave the rule to the later milestone, with only a round-trip test now.**
Rejected: a test of today's writer can't stop the next milestone from writing
through `MarshalJSON`, and the peer mark would be the first field its first
rewrite dropped. The helper is small, and landing it with its tests now means
that milestone starts from a writer that already keeps unowned members.

### Decision 4: The option, and how option mistakes are reported

Resolved inline.

`niwa dispatch` needs one way to ask for a peer (R1). Separately, it loads the
workspace's authority policy before it parses its own options, so a mistyped
option can surface as a policy error, and some option mistakes report reason
`failed` rather than `usage` (niwa#876). The requirements ask that every
option mistake report `usage`, name the option and launch nothing (R17), and
that options be checked before the policy (R18).

Key assumptions:

- No third kind of dispatch relation is planned; if one comes, a valued
  option can be added with `--peer` kept as its short form.

#### Chosen: a boolean `--peer`, with options checked first

`niwa dispatch --peer` starts a peer; leaving it out starts a child. It takes
no value, and no role or workspace key restricts it, matching the decision
that any session allowed to dispatch may start a peer.

Dispatch parses and checks every option before `resolveDispatchAuthority`
(`internal/cli/dispatch_authority.go`) calls `config.AuthorityPolicy`:
`parseDispatchRequest`, `parseMCPServerFlags`, the
`--no-mcp-server` conflict, the `--parent-from` shape check (`checkParentFrom`,
today reached later through `dispatchParent`, so it moves ahead of the policy
read) and the one `--peer`
conflict described at the end of this section. Every one of those mistakes goes through `dispatchUsage`.
That includes an empty `--mcp-server` entry, an invalid server name, too many
servers, and an empty or relative `--parent-from`. An unknown option is a
cobra error raised before `RunE`, and dispatch already routes it through
`documentingFlagError` (`internal/cli/json_refusal.go`), which emits a
`niwa.refusal/v1` document only when the parsed `--json` flag is set. When
parsing stops at the unknown option, a `--json` after it was never parsed, so
no document is printed. The change is to that function: since cobra hands a
flag-error function only the command and the error, it also reads the raw
arguments after the verb from `os.Args` and treats a literal `--json` among
them as set. Resume and retask share the function, so they gain the same
document for the same mistake, and the document carries
reason `usage` and names the option. A value given to the boolean
(`--peer=maybe`) is a cobra parse error and takes the same path. Nothing is
created on any of these paths. `--peer` with `--no-dispatch` is refused as a
usage error, since that dispatch records no relation.

#### Alternatives Considered

**`--relation=child|peer`.** Rejected: a value to validate and more to type
for a two-way choice.

**`--report-to=person`.** Rejected: it reads as if the caller could name any
recipient.

**An environment variable.** Rejected: it doesn't appear in `niwa dispatch
--help`, which is how shirabe's worker dispatch detects what the host's niwa
supports.

### Decision 5: Where a peer's workflow questions go

Resolved inline.

niwa sets `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` for a
dispatched worker from its caller, which routes the worker's koto questions
to the caller. The requirements ask that a peer's questions reach a person
and that resume, retask and the session-start correction never restore the
launcher (R9).

Key assumptions:

- koto with no dispatcher anchor routes a question to the owner, which is the
  path a session nobody dispatched takes today. This is inferred from how
  niwa and shirabe use it; the build's acceptance test checks it.

#### Chosen: no koto dispatcher for a peer

For a peer, dispatch sets neither variable, removes both from the settings
environment and the process environment it passes on (so the launcher's own
values aren't inherited), and records neither in the launch record. Resume
and retask re-apply what the record holds, which is nothing. The
session-start correction already does nothing when the launch record names no
dispatcher.

#### Alternatives Considered

**An explicit person anchor.** Rejected: koto has no anchor kind for a person
today, so this would need a koto change for the same result.

**The launcher's own dispatcher.** Rejected: that is still a session, not a
person.

## Decision Outcome

The five choices make one rule: the parent link stays exactly as it is for a
child, and one mark, read in one place, tells the reports-to readers to stop
following it.

Because the link is untouched, the cap needs no change. A peer dispatch goes
through `CapByDispatcher` against the launcher's grant like a child, and every
later read walks `parent_dispatch` through `dispatchersCap` like a child, so
narrowing the launcher's role narrows the peer, and a peer's own children and
peers are capped through it in turn. An older niwa, which doesn't know the
mark, reads the same link and gets the same cap; it just keeps treating the
launcher as director, which is the accepted cost.

Because the mark is read through one predicate, the readers that mean
"reports to" change in five small places, and the subtree change covers every
present and future command that checks its caller against the subtree. The
check answer for a peer uses the words the gate and shirabe already know:
no dispatcher, decider `person`, the existing no-dispatcher suffix, and a
new `launcher` key no existing reader looks at.

Because every later rewrite goes through one helper that keeps unowned
members, the mark survives the authority-change milestone, and so does any
other feature's field. Because options are checked before the policy, a typo
in `--peer` or any other option is a usage error that names it.

The peer is a narrower thing than its name might suggest. It is still capped
by its launcher; it only stops answering to it. The person is the seat for
its reserved steps, its questions and its retirement.

## Solution Architecture

### Overview

```
niwa dispatch --peer
  |-- options checked (usage refusals)        [cli/dispatch_authority.go]
  |-- policy loaded, request resolved
  |-- caller found (cwd, --parent-from, key)  [unchanged]
  |-- CapByDispatcher(launcher grant)         [unchanged: peer is capped]
  |-- records written: parent link + relation:"peer"
  |     authority record (instance + root), lineage entry,
  |     mapping (display copy only)
  |-- launch env: no KOTO_DISPATCHER_* (removed if inherited)
  '-- worker starts

later reads
  cap:        dispatchersCap walks parent_dispatch   -> unchanged
  lineage:    niwa lineage show                      -> "started as a peer by"
  check seat: IsPeer -> no dispatcher, decider person, "launcher" key
  subtree:    ReadLinks/NamedChildren skip peer edges
  orphan:     parentEntry -> none for a peer; ancestors walk stops at a peer
  watch:      FindEligibleCoordinator -> none for a peer
```

### Components

- **`internal/cli/dispatch.go`, `dispatch_authority.go`**: the `--peer` flag;
  option checks moved ahead of `config.AuthorityPolicy`; `dispatchUsage` for
  every option mistake; `documentingFlagError` finding a `--json` that
  parsing never reached.
- **`internal/authority/record.go`**: `relation` in `v1Optional` with
  default `""`, and `Record.Relation` marshalled with `omitempty`, so a
  child's record stays byte for byte as today.
- **`internal/workspace`**: `IsPeer(root, dispatchID)`, reading the two root
  copies; `RewriteAuthorityRecord`.
- **Session mapping**: `relation` as a display copy for `niwa list --json`;
  no decision reads it.
- **`internal/lineage/entry.go`**: `relation` as a typed member of the entry;
  `niwa lineage show` text adds `started as a peer by: session <name>` in
  place of `directed by`.
- **`internal/authority/check.go`, `decide.go`**: for a peer, the seat reads
  as no dispatcher through `WithoutDispatcher`; the check document gains
  `launcher`.
- **`internal/callerplace/subtree.go`**: `ReadLinks` and `NamedChildren`
  skip peer edges.
- **`internal/cli/koto_dispatcher.go`, `dispatch_env.go`**: no dispatcher for
  a peer; inherited values removed.
- **`internal/cli/observe_orphan.go`**, **`internal/watch/coordinator.go`**:
  a peer has no parent for these two; in `observe_orphan.go` both
  `parentEntry` and the `ancestors` walk ask `IsPeer`.
- **`internal/workspace/rootskills/dispatch/SKILL.md`**: when to start a peer
  and when a child; the `--profile` bullet.
- **Guides**: `docs/guides/authority-grants.md` and
  `docs/guides/dispatch-lineage.md`.
- **shirabe (outside this repo)**: `dispatch-worker.sh` refuses to downgrade.

### Key Interfaces

**The authority record.** One new optional member:

```json
{
  "record": "niwa.authority.record/v1",
  "parent_session_id": "<launcher session>",
  "parent_dispatch_id": "<launcher dispatch>",
  "parent_dispatch_source": "keyed",
  "relation": "peer",
  "...": "every other member unchanged"
}
```

**The lineage entry.** The same member, `"relation": "peer"`, beside
`parent_session` and `parent_dispatch`.

**`niwa authority check` for a peer.** Text:

```
dispatcher: none (started as a peer by session <name>; reports to a person)
```

JSON: `parent` is absent, as it is today for a dispatch with no parent
session (`CheckDoc.Parent` is `json:"parent,omitempty"`), and a new member
carries the link. `CheckDoc` gains `Launcher *CheckLauncher` with
`json:"launcher,omitempty"`, so a child's answer is byte for byte unchanged,
and `CheckDoc.Text()` gains the branch that prints the line above when
`Parent` is nil and `Launcher` is set:

```json
"launcher": {"session_id": "...", "session_name": "...", "dispatch_id": "...", "relation": "peer"}
```

Each point that would name decider `dispatcher` names `person`, with the
existing ` (no dispatcher)` suffix on its source. No state, decider or
author-exclusion word is added. The authority-show JSON (`niwa authority show
--json`) gains the same `relation` member; its version doesn't change, since
the member is optional.

**`niwa list --json`.** `parent_session_id` stays; a `relation` member is
added beside it for a peer.

**Refusals.** No new wording. From the launcher or any session above it,
`niwa mode set`, `niwa wait` and `niwa retire` on a peer give today's
outside-the-subtree refusals:

- `--<flag> names a session outside the ones this session dispatched,
  directly or through the sessions it dispatched, so it can't act on it; ask
  a person to do it`
- `cannot retire <unit>: its session isn't in the dispatch subtree of
  session <id>, which runs this; ask a person to retire it; no mark was
  written`

**Option errors.** `niwa dispatch --json --peeer ...` prints a
`niwa.refusal/v1` document with reason `usage` and text naming `--peeer`;
no instance, record or job is created.

### Data Flow

At dispatch, the caller is found as today. `--peer` changes two writes: the
records gain `relation: "peer"`, and the launch environment gets no koto
dispatcher. When `--peer` is given from a plain terminal with no caller, the
records hold no parent link and `relation: "peer"`. No reader's answer changes
there, since there was no launcher to stop following (R3). The check takes the
peer form only when `IsPeer` is true and the parent fields name a launcher;
with empty parent fields `checkParent` returns no launcher, so the check
prints today's answer for a dispatch with no parent session (no `dispatcher:`
line, deciders as today, `dispatcher` included) with no peer clause and no
`launcher` key, `niwa lineage show` prints no "started as a peer
by" line, and `niwa list --json` shows only the `relation` member.

On a later read, the cap readers never consult `relation`. The reports-to
readers consult it through `IsPeer` on the root copies, and take child on
any disagreement or read failure.

### Amendments to niwa draft PR #827

niwa draft PR #827 (head `f02f0894`) plans an authority block that names each
session's escalation target, derived from niwa's record. For a peer that
target is a person, and the launcher is named only as the session that
launched it. This design doesn't edit #827; the holder of that work lands
these amendments. Each entry names the line as it stands and the change.

**PRD (`docs/prds/PRD-session-grant-knowledge.md`):**

1. Terms, the first sentence of the escalation-target entry, which reads
   in #827 exactly as:

   > - The **escalation target** is where a session sends a step it can't take:
   >   the session that dispatched it (its parent), named by its session name, or,
   >   for a dispatch run outside any session, the person who ran it.

   Replace that sentence with: "The **escalation target** is where a session sends a
   step it can't take: the session that dispatched it (its parent), named by
   its session name; or a person, for a session started as a peer or for a
   dispatch run outside any session. A peer's launcher is never its
   escalation target." The rest of the entry is unchanged.
2. R3, the clause that reads in #827 exactly as:

   > escalation target, as the parent's session name or as "the person who ran
   > the dispatch";

   Change it to:

   > escalation target, as the parent's session name, as "the person who ran
   > the dispatch", or, for a session started as a peer, as "a person (started
   > as a peer by session <name>)";

   The launcher name goes through the same sanitiser as the
   parent's session name.
3. R4, statement 4, "A step the session can't take goes to its escalation
   target, named again here." No text change to the statement. Add as a new paragraph after R4:
   "For a session started as a peer, the escalation target statement 4 names
   is a person, never the launching session."
4. R9, "With decider `dispatcher`, or author exclusion on, the step goes to
   the escalation target." Add as a new sentence right after that one: "A peer's check answer never names decider
   `dispatcher`; its dispatcher points read as `person`."
5. R14, the sentence that reads in #827 exactly as:

   > - **R14. A manager's role states its standing procedure.** With no
   >   dispatching coordinator, a manager records the person who started it as
   >   its escalation target without inferring the row or asking.

   Replace its second sentence (from "With no dispatching coordinator" to
   "or asking.") with: "With no dispatching coordinator, or when
   started as a peer, a manager records the person who started it as its
   escalation target without inferring the row or asking."
6. Acceptance criteria. Insert a new criterion immediately after the one
   that reads "A dispatch with `--role coordinator` and no prompt text, run
   from a parent session, launches a Claude session whose received context
   names its principal, its parent's session name as escalation target, its
   level, its launch permission mode and each held authority with its reason
   (R3)." The new criterion: "A dispatch with `--peer` and `--role
   coordinator`, run from a parent session, launches a session whose received
   context names a person as escalation target and the launching session's
   name only as the session that started it (R3)."
7. Acceptance criteria, the criterion that reads in #827 exactly as:

   > - [ ] A dispatch run from a plain shell, outside any session, yields a block
   >   whose escalation target is "the person who ran the dispatch" (R3).

   No change.

**PLAN (`docs/plans/PLAN-session-grant-knowledge.md`):**

1. Issue 2, the clause of the first criterion that reads "Escalation target
   shows the parent's session name, or `the person who ran the dispatch` when
   there is no parent session (a plain-shell dispatch);". Replace that clause
   with: "Escalation target shows the parent's session name; `a person
   (started as a peer by session <name>)` when the check answer has no
   `parent` and carries `launcher`; or `the person who ran the dispatch` when
   there is no parent session and no `launcher` (a plain-shell dispatch);".
2. Issue 2, criterion "Every interpolated value (reason, principal name,
   parent session name) goes through one sanitiser". Change to: "(reason,
   principal name, parent session name, launcher session name)".
3. Issue 2. Insert a new criterion immediately after the one beginning "A
   dispatch with `--role coordinator`, run from a parent session, delivers a
   block naming the principal, the parent's session name as escalation
   target". The new criterion: "A dispatch with `--peer` and
   `--role coordinator` delivers a block whose escalation target is a person
   and whose launcher name appears only in the started-as-a-peer clause."
4. Issue 2. Insert a new criterion immediately after the one beginning "A
   hostile-input golden test feeds quotes, newlines, ANSI escapes". The new
   criterion: "The golden
   test also feeds a hostile launcher session name and shows it rendered
   through the sanitiser in the started-as-a-peer clause."
5. Issue 2. Insert a new criterion immediately after the one beginning
   "The hostile-input fixture is exported from the test package". The new
   criterion: "An answer with no `parent` and a `launcher` member renders the
   escalation target as `a person (started as a peer by session <name>)`,
   never the launcher's name as target; an answer with no `launcher` member
   renders as today." The renderer then needs no dependency on peer dispatch.
6. Issue 3 (`niwa instance context`). Insert a new criterion immediately
   after the one beginning "The hostile-input golden case (quotes, newlines,
   ANSI and bidirectional-override characters": "Renders the
   escalation target with the same rule as Issue 2, including the
   started-as-a-peer form."
7. Issue 4 (the guide). Insert a new criterion immediately after the one
   beginning "The section states the five rule statements in the block's own
   order" (whose fourth statement is "a step the session can't take goes to
   its escalation target"). The new criterion: "For a session started as a
   peer, that target is a person; the session that launched it is named only as the
   session that started it, and takes no steps for it."
8. Issue 6, "Decider `dispatcher` or author exclusion on sends the step to
   the escalation target". No change: a peer's answer never carries decider
   `dispatcher`, and author exclusion goes to the escalation target, which
   for a peer is a person.
9. Issue 7, criterion "routed to its escalation target (the dispatcher's
   instance, or the person who started a manager that nothing dispatched)".
   Change to: "(the dispatcher's instance; or a person, for a manager that
   nothing dispatched or that was started as a peer)".
10. Issue 7, criterion "The manager role text states the standing procedure:
    when nothing dispatched it, report to the person who started it".
    Change to: "when nothing dispatched it, or it was started as a peer,
    report to a person".

## Implementation Approach

The phases below group the work by technical area. The PLAN cuts the same
work into steps, each its own pull request, so that every step leaves a
working peer behind it. A step follows its PLAN entry, and the phases here
say what each piece involves:

| PLAN step | Work from the phases |
|-----------|----------------------|
| 1 | Phase 1's mark, `IsPeer` and child golden fixtures; Phase 2's `--peer` option and its `--no-dispatch` refusal; Phase 3's check seat |
| 2 | Phase 3's subtree skip |
| 3 | Phase 3's koto dispatcher |
| 4 | Phase 3's orphan path, watch coordinator, `niwa lineage show`, `niwa list --json` and the sanitising of the launcher name in those listings |
| 5 | Phase 1's `workspace.RewriteAuthorityRecord` |
| 6 | Phase 2's option checks before the policy and `documentingFlagError` |
| 7 | Phase 4 |

`RewriteAuthorityRecord` has no caller until the authority-change milestone,
so nothing in steps 1 to 4 needs it. Between step 1 and steps 3 and 4 a
peer's check already names a person while its koto questions and the
watcher still follow the launcher; the build lands those steps before peer
dispatch is announced in the guides (step 7).

### Phase 1: Record growth and the mark

- `workspace.RewriteAuthorityRecord` with its lock, raw-object merge and
  per-file atomic writes, root copy first; tests that two simulated features' unknown members survive two
  rewrites byte for byte, and that a newer-version record is refused.
- The three launch writers (dispatch's instance record and root copy, and
  `niwa watch`'s review record) moved onto the helper's write path, and a
  guard test that fails when any code writes the record another way.
- `relation` in `v1Optional`, `Record.Relation`, the lineage member, and
  `IsPeer` (both copies must say peer; disagreement or a read failure reads
  child).
- Golden fixtures of a child's records from the commit before this phase;
  a test that a child's records still match them.

### Phase 2: The option and its errors

- Options checked before `config.AuthorityPolicy`; every option mistake
  through `dispatchUsage`; `documentingFlagError` finding a `--json` that
  parsing never reached.
- `--peer` writes `relation` in all records; `--peer` with `--no-dispatch`
  refused.
- Tests: each mistake in R17 gives reason `usage`, names the option, and
  creates nothing; an option mistake is reported over an invalid policy.

### Phase 3: The reports-to readers

- Check seat, `launcher` key and text line; subtree skip; no koto dispatcher;
  orphan path (`parentEntry` and the `ancestors` walk, with a test where a
  peer's child loses the peer while the launcher is alive and the launcher
  doesn't veto); watch coordinator; `niwa lineage show`; `niwa list --json`.
- The launcher name sanitised at every site that prints it.
- A subtree test where the mapping names the launcher as parent and the root
  copies say peer: the peer stays out of the launcher's subtree.
- Tests listed under Acceptance evidence below.

### Phase 4: Skill text, guides and shirabe

- The `/dispatch` skill gains a short section before "Launch the worker":
  start a child for work you'll direct and read the result of; start a peer
  (`--peer`) when your person asked you to start work that isn't yours, such
  as a manager for another lane, so it reports to them. The launch step gains
  a `--profile` bullet: pass it when your session has a role the workspace
  declares a profile for; leaving it out applies the workspace's default
  profile, if one is set (niwa#601).
- The authority guide adds a peer section (how to start one, that its
  launcher still caps it, which commands a launcher can no longer run on it,
  where its questions go, how an older niwa reads one); the lineage guide
  says how `niwa lineage show` marks a peer. The ephemeral-session guide names
  the two root lineage directories among the places to deny an agent writes
  to.
- shirabe's `dispatch-worker.sh`, asked for a peer, probes `niwa dispatch
  --help` for `--peer` and, when it's missing, exits non-zero saying the
  host's niwa is too old to start a peer, without running a dispatch. It
  never drops the option and starts a child. This change lands in shirabe.

### Acceptance evidence

Each item below is a test the build adds; the PRD lists the full set.

- In a peer started under level `supervised`, `niwa authority check` names
  no dispatcher, every point names decider `person`, the JSON has no
  `parent` member and `launcher` names the launching session.
- `niwa lineage show` for the peer names the launching session and says it
  was started as a peer.
- From the launcher, `niwa mode set`, `niwa wait` and `niwa retire` on the
  peer are refused with the outside-the-subtree wording, and each succeeds on
  a child the launcher dispatched beside it; a person at a terminal succeeds
  on the peer. The later authority-change command checks its caller through
  the same subtree helper and repeats this refusal in its own tests.
- A peer dispatch asking for a level, named authority or tool server the
  launcher doesn't hold is refused as wider than its dispatcher.
- After the launcher's role is narrowed to drop `merge-pr`, with no new
  dispatch, `niwa authority check --point merge-pr` in the peer reports it
  not held.
- A question the peer raises with `shirabe question raise` shows on the
  person's pending list and the launcher receives no message about it; the
  peer's launch record and settings hold no koto dispatcher, even when the
  launcher's environment had one.
- `niwa dispatch --json --peeer` prints a refusal with reason `usage` naming
  `--peeer`, and nothing is launched.

## Security Considerations

**External artifact handling.** Nothing new is downloaded or executed. The
one new input is `relation`, read from niwa's records as a closed value:
`"peer"` means peer, and absent, any other value, or a record that doesn't
parse means child. A child is the state before this feature, so no input can
put a session into a state niwa doesn't already handle.

**Permission scope.** The feature adds no permission. A peer is capped by its
launcher exactly as a child is, at dispatch and on every read, because the
cap readers never consult the mark and the parent link stays in place. A
peer started from inside a session always has a launcher recorded: `--peer`
changes the relation, never whether the parent link is written. A peer
started from a plain terminal is recorded as a parentless dispatch is today.

The mark decides who may direct a session, so it is worth tampering with in
both directions.

- *Child to peer.* A session that could write `relation: "peer"` into both
  of its root copies would stop its launcher, and every session above it,
  from setting its mode, waiting on it or retiring it, and would stop naming
  the launcher as its dispatcher seat. It would gain no authority: the cap
  ignores the mark, and decider `person` is stricter than `dispatcher`.
  `IsPeer` reads only the two root copies and needs both to agree; it never
  reads the instance copy or the session mapping, which an agent in the
  instance can write. The ephemeral-session guide lists the workspace root
  directory among the places to deny an agent writes to, and this feature
  names `.niwa-lineage/` and `.niwa-lineage-authority/` there explicitly.
  niwa can't enforce that denial itself; where it isn't in place, a session
  can escape direction but still can't widen its grant.
- *Peer to child.* Deleting or editing one root copy, or a read failure,
  makes a peer read as a child, which gives the launcher its direction back.
  That is the fail-safe direction for authority, and it's the state before
  this feature. It shows in the peer's own `niwa authority check`, which
  names a dispatcher again.
- *Mapping edges.* The subtree helpers build some edges from the session
  mapping, which any process running as the same user can write. The peer
  skip never reads a mapping field: for each mapping edge the helper asks
  `IsPeer` with the child's dispatch id. A test covers a mapping that names
  the launcher as parent while the root copies say peer.

Any session allowed to dispatch can start a peer, and a peer leaves every
ancestor's subtree, so only a person can set its mode, wait on it or retire
it. The owner chose that, with a role-level switch to follow if peers are
misused. `niwa retask` doesn't check its caller today, for a peer or for a
child, so a launcher can still retask a peer by name. A caller check for
retask, reusing the subtree helper, is listed under Open follow-ups below.

`RewriteAuthorityRecord` refuses a newer-version record and never writes a member it
doesn't own, so a rewrite can't turn an unknown field into held authority. It
doesn't own `relation`, which only launch writes, so a rewrite that stops
between the two copies can't change whether the session is a peer. Its lock
is taken by niwa itself, under the root that agents are denied, which is the
intended place for it. New fields default to no more authority when absent.

**Supply chain or dependency trust.** No new dependency. shirabe's worker
dispatch decides from `niwa dispatch --help` whether the host's niwa offers
`--peer`; when it doesn't, shirabe refuses rather than starting a child, so
an old niwa can't turn a requested peer into a session its launcher directs.
That refusal lands in shirabe; until it does, an older shirabe never asks for
a peer, so it can't downgrade one either. The koto routing a peer's questions
rely on is checked by an acceptance test the release waits on.

**Data exposure.** The check answer, `niwa list --json` and `niwa lineage
show` carry the launcher's session id and name for a peer. The lineage entry
already held them, so no new fact is recorded, but the name now reaches more
outputs, and another session chose it. Every site that prints it (the
`dispatcher:` line, the `launcher` object, the lineage text) passes it
through a sanitiser that strips control and format characters and cuts it to
one line, and the #827 amendments route it through the block's sanitiser
too.

## Consequences

### Positive

- A person can have a session start work on their behalf that answers to
  them, without giving up the cap.
- The cap code doesn't change, so it can't regress for peers or children.
- The record now has one rewrite path that keeps other features' fields,
  ready for the authority-change milestone.
- Option mistakes in `niwa dispatch` are always usage errors that name the
  option, reported before any policy error.

### Negative

- An older niwa on the same host treats a peer as a child: it names the
  launcher as dispatcher seat and lets the launcher set the peer's mode, wait
  on it or retire it.
- `niwa retask` doesn't check its caller, so a launcher can still retask a
  peer by name.
- The peer's koto routing to the owner rests on koto's no-dispatcher path,
  which this design reads from how niwa and shirabe use it rather than from
  koto's code.
- The authority block from #827 shows the wrong escalation target for a peer
  until its amendments land.

### Mitigations

- Mixed-version hosts are short-lived: the authority guide says to update
  every niwa on a host before starting peers, and shirabe refuses to start a
  peer on an old niwa.
- Each of the three gaps above is listed under Open follow-ups below, as
  proposed work with no issue filed.
- The build's acceptance test checks that a peer's question reaches the
  pending list, so a koto difference is caught before release.
- The #827 amendments are listed line by line above, so its holder can land
  them before or with its renderer.

### Open follow-ups

These are left open on purpose. This design proposes them and files no issue
for them; whoever takes the build decides when each is filed.

- **A caller check on `niwa retask`.** Retask checks no caller today, so a
  launcher can still retask its peer by name. The check would reuse the
  dispatch subtree helper the way `niwa mode set`, `niwa wait` and `niwa
  retire` do, and would give retask the same outside-the-subtree refusal.
- **A koto acceptance test for owner routing.** A peer's questions reach a
  person only because koto, with no dispatcher anchor, routes a question to
  the owner. This design infers that from how niwa and shirabe use koto. Step
  3's acceptance test checks it from niwa's side; a test in koto itself would
  pin the behaviour where it lives.
- **How an older niwa treats a peer.** An older niwa ignores `relation` and
  reads a peer as a child, so it names the launcher as dispatcher seat and
  lets the launcher set the peer's mode, wait on it or retire it. The guide
  tells people to update every niwa on a host before starting peers. Whether
  to go further, for example a version floor an older niwa refuses on, is
  open.
