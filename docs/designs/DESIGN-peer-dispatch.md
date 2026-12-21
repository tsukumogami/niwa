---
schema: design/v1
status: Planned
problem: |
  niwa stores one parent link per dispatched session and reads it in two
  senses: as the limit on what the session may hold, at launch and on every
  later read, and as the session it reports to. A parentless session needs
  the limit at launch and neither sense afterwards, while its records still
  name the launcher and the session can't put itself in that state.
decision: |
  Dispatch takes the calling session, identified by its caller key wherever
  it runs, as the launcher, and `--parent-from` goes. `niwa dispatch
  --no-parent` writes the parent link exactly as for a child. Every new
  dispatch writes one optional member, `relation`, to the two root records
  (the authority record and the lineage entry): `"parentless"` with the
  option or from outside any session, `"child"` otherwise. The launch check
  runs against the launcher as for a child, reading the launcher's root
  record. One predicate reads a child only when both root copies say so or
  neither carries the member; anything else, a damaged or unknown mark
  included, reads as parentless. A parentless reading makes the live grant
  walk stop at the session and the reports-to readers drop the launcher: no
  dispatcher seat, no place in the launcher's subtree, no right to change its
  authority, no koto dispatcher, no orphan handling and no review
  coordinator. The session's own children stay capped by it.
rationale: |
  Keeping the link keeps the launcher on record. Reading a damaged or
  unknown mark as parentless makes the fault show, as the owner ruled.
  Stopping the walk where it lists a dispatch's dispatchers covers the
  grant, the level and grant bounds on a change and the pass-on right at
  once, and puts the session on the path a session a person dispatched
  already takes. Filtering inside the subtree
  helper covers mode set, wait, stop, retire, cleanup, destroy and reset
  together.
upstream: docs/prds/PRD-peer-dispatch.md
decision_provenance: inline-resolved
---

# DESIGN: Parentless dispatch

## Status

Planned

## Context and Problem Statement

Every dispatched session carries one parent link, written once at launch. The
authority record (`niwa.authority.record/v1`, one copy at
`<instance>/.niwa/authority.json` and one at
`<root>/.niwa-lineage-authority/<dispatch_id>.json`) holds
`parent_session_id`, `parent_dispatch_id` and `parent_dispatch_source`. The
lineage entry (`niwa.lineage.entry/v1` at `<root>/.niwa-lineage/<id>.json`)
holds `parent_session` and `parent_dispatch`. The session mapping holds
`parent_session_id`, and the launch record's environment holds
`KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX`.

Three groups of code read that link. The first reads it at launch, and a
parentless session needs it unchanged: `callerCap`, `instanceCap` and
`sessionCap` in `internal/cli/dispatch_authority.go` work out what the
launcher may give, and `authority.CapByDispatcher`
(`internal/authority/check.go`) refuses anything wider.

The second reads it again on every later read, and for a parentless session
that has to stop:

- `grantResolver` in `internal/cli/grant_resolve.go` resolves a session's
  grant by walking up the lineage. `dispatchersOf` lists the dispatches that
  started a session, `dispatchersCap` intersects what each of them holds now,
  and `authority.CurrentGrant` keeps only what that cap allows. The check, the
  gate, `niwa authority show` and a dispatch the session runs all read it.
- `dispatcherShare` and `rightDispatcherShare` in the same file bound what
  `niwa authority change` may add by the target's dispatchers, and `levelOf`
  bounds the level the same way. A person who adds an authority the launcher
  lacks is refused with `past-dispatcher`.
- `passable`, also there, holds a session's pass-on right inside what its
  dispatchers hold.

The third reads the link as "reports to", and has to stop as well:

1. the dispatcher seat in `niwa authority check` (the `dispatcher:` text line,
   the JSON `parent` object, and decider `dispatcher` from `fromLevel` in
   `internal/authority/decide.go`), the same decider in `niwa authority
   decide` (`printDecide` in `internal/cli/authority_show.go`), and the
   authority block rendered from the check's answer
   (`internal/authority/block.go`);
2. the caller subtree in `internal/callerplace/subtree.go` (`ReadLinks` and
   the methods on `Links`), which `niwa mode set`, `niwa wait`, `niwa stop`,
   `niwa retire`, `niwa cleanup`, `niwa destroy` and `niwa reset` check their
   caller against;
3. `checkTarget` in `internal/cli/authority_change.go`, which lets a session
   change a target whose root record names the caller's dispatch as parent. It
   reads the record itself and never asks the subtree helper;
4. the koto dispatcher (`callerKotoDispatcher` in
   `internal/cli/koto_dispatcher.go`), set in the worker's settings and
   process environment, re-applied on retask and corrected at session start;
5. the session watcher's orphan path (`parentEntry` and `ancestors` in
   `internal/cli/observe_orphan.go`, `DecideOrphan` in
   `internal/observe/orphan.go`);
6. the review coordinator lookup in `niwa watch`
   (`FindEligibleCoordinator` in `internal/watch/coordinator.go`), which
   takes the record's `parent_session_id` as the session eligible to decide
   what the worker stages.

Two constraints shape the answer. `niwa authority change` rewrites records
after launch, and
the mark has to survive that. And once the launcher is read only at launch, a
mistake or a forgery at that moment is never corrected by a later read, so the
launch check has to read only records the launcher can't write.

Two smaller pieces ride along. `niwa dispatch` reads the workspace's
authority policy before it parses its own options, so a typo can surface as a
policy error, and some option mistakes report reason `failed` rather than
`usage` (niwa#876). The `/dispatch` skill text says nothing about parent or
child and has no `--profile` bullet (niwa#601).

## Decision Drivers

- **Never more than the launcher may give, at launch.** The check runs through
  the code that caps a child's dispatch, pass-on right included (R4), and no
  option, field or command may skip it (R6).
- **The launcher isn't read afterwards.** No later read of the session's
  authority consults the launcher (R5). What bounds it is what bounds a
  session a person dispatched, through the same code (R5a).
- **Root records decide.** The session can write its own instance, so nothing
  there may make it parentless or widen what it hands on (R6a).
- **A damaged mark shows.** When this niwa can't tell which kind a session
  is, it reads it as parentless, so the session names no dispatcher and the
  fault is seen (R6a, R15).
- **The calling session is the launcher.** Dispatch identifies the session
  that runs it by its caller key, wherever it runs, never by the instance its
  working directory is in (R1).
- **Closed vocabularies stay closed.** The workspace gate and shirabe's
  posture reader accept the states, deciders (`session`, `dispatcher`,
  `person`) and author-exclusion values they know today. A parentless
  session's answer uses only those (R7).
- **Rewrites keep the mark.** Any later rewrite of the authority record keeps
  it and every other field the rewrite doesn't own (R14).
- **Child dispatch is unchanged**, including the children of a parentless
  session, which it caps and directs (R3a, R23).
- **Small surface.** One new option, one new mark, no new state or decider
  word, no new record kind.

## Considered Options

### Decision 1: How a parentless session is marked in the records

Resolved inline.

A parentless session has to keep its launcher on record, and every reader that
stops following the link has to be able to tell it apart from a child.

Key assumptions:

- Every niwa that can rewrite an authority record keeps members it doesn't
  know: `RewriteAuthorityRecord` was the first rewrite path and has merged
  over the raw object since it landed (Decision 3).
- The root copies (`.niwa-lineage-authority/` and `.niwa-lineage/` at the
  workspace root) are the ones kept out of an agent's write reach. The
  workspace gate counts a write to either as a guarded write, and the
  ephemeral-session guide lists both among the places to deny an agent writes
  to.

#### Chosen: a top-level `relation` member, parent fields filled as for a child

The authority record (both copies) and the lineage entry each gain one
optional top-level member, `relation`, written by every new dispatch:
`"parentless"` by a `--no-parent` dispatch and by any dispatch from outside
an identified session (Decision 2), and `"child"` otherwise. The parent
fields (`parent_session_id`,
`parent_dispatch_id`, `parent_dispatch_source` in the record;
`parent_session` and `parent_dispatch` in the lineage entry) are filled
exactly as they are for a child, so they name the launcher. The session
mapping also gets `relation`, so `niwa list --json` can show it, but that copy
is display only: no decision reads it, because any process running as the same
user can write mapping files.

A child's records gain the one member, `"relation": "child"`, and are otherwise
byte-identical to today's (R23).

A reader that needs the kind reads both root copies. A copy that isn't there
counts as carrying no member.

| Authority record | Lineage entry | Reads as |
|------------------|---------------|----------|
| `"child"` | `"child"` | child |
| no member | no member | child, dispatched before this feature |
| `"parentless"` | `"parentless"` | parentless |
| anything else: the two differ, either can't be parsed, or either holds another value | | parentless |

The last row is the owner's ruling. A session niwa can't place reads as
parentless rather than as a child because that makes the problem louder: it
names no dispatcher and its questions reach a person, where a child reading
would quietly put the launcher's cap and direction back. Sessions running
now carry no member, and some have no root authority copy at all, so they
land on the second row and keep reading as they do today. Security
Considerations says what the last row costs.

#### Alternatives Considered

**Clear the parent fields and add `launcher_*` fields.** Every reader would
stop following the link for free. Rejected: `niwa lineage show` and every
listing that names the parent would need a second set of fields, and a
record that lost them would read as a session nobody launched.

**Read an unknown kind as a child.** This was the first proposal: a damaged
copy would put the launcher's cap and direction back, the narrower reading.
Rejected by the owner: a fault would hide behind the launcher, and a session
started without a parent would quietly answer to its launcher again.

**Write the member only for a parentless session.** Rejected: a member lost
from one copy of a parentless session couldn't be told from a child that
never had one, so the damage would read as a child after all.

**A marker entry inside `grant`.** Rejected: existing readers count `grant`
entries as held authority, and the requirements forbid placing a new field
where a reader counts entries as held (R15).

**A `niwa.authority.record/v2` schema.** Rejected: it buys nothing a v1
optional member doesn't, and the readers and the rewrite path would each need
a migration.

### Decision 2: Where the launcher stops counting

Resolved inline.

The launcher has to bound the session at launch (R4) and at no later read
(R5), and the readers that mean "reports to" have to stop treating it as the
session's director (R7 to R11), while `niwa lineage show` keeps naming it
(R12).

Key assumptions:

- A session with no dispatchers in the live walk is already a supported case:
  it is every session a person dispatched from a plain terminal.

#### Chosen: one predicate, asked where each reader takes the link

`internal/workspace` gains `IsParentless(root, dispatchID string) bool`,
beside `ReadLineageEntry` and `ReadAuthorityCopy`. It goes there, not in
`internal/authority`, because `workspace` owns the root paths and readers, and
both `internal/lineage` and `internal/workspace` import `authority`, so
`authority` can't read either file without an import cycle. It reads
`relation` from the two root copies for that dispatch and answers by
Decision 1's table: false when both say `child` or neither carries the
member, true otherwise, a copy that can't be parsed or names another
dispatch included. It never reads the instance copy or the session mapping.

**The launcher is the calling session.** Today the instance the working
directory is in, or the one `--parent-from` names, picks a dispatch's
dispatcher, and only at the workspace root does the caller key pick it. The
owner ruled that "inside a session" means niwa identifies the calling session
itself, wherever it runs, the workspace root included. So for every dispatch,
child or parentless, the launcher is the session the caller key identifies
through its session mapping at the workspace root (`sessionCap`, link source
`keyed`), as a dispatch at the workspace root finds it today, and
`--parent-from` is removed. The instance the working directory is in no
longer picks the dispatcher or narrows its cap; a session that changes
directory into another instance gains nothing, since only its own dispatch
counts. An agent session niwa sees but can't identify by a key isn't inside
a session in the ruling's sense: its dispatch is parentless with or without
`--no-parent`, writes `relation: "parentless"`, records its link as
`stripped`, as today, and may give no named authority, only the roles the
machine configuration gives a session a person bound at the root of an
instance no dispatch made (see "First" below). A dispatch from a
plain terminal, outside any agent session, has no launcher: it makes a
parentless session whether or not it passes `--no-parent`, writes
`relation: "parentless"` with empty parent fields, and is capped by the root
share as today. A person at a terminal inside a worker's instance gets this
only if it falls out of the build for free; nothing here is designed for it
(PRD R3).

**At launch, the check stays and reads the launcher's root record.** A
`--no-parent` dispatch goes through `callerCap` and `CapByDispatcher`, then
through the recheck after provisioning. Five things differ from a child's
dispatch.

First, where the launcher's share comes from. Today `instanceCap` and
`sessionCap` read the launcher's record from its instance, which the launcher
can write.
For a child that is corrected later, because the child's own reads walk up to
the launcher's root copy. For a parentless session nothing reads the launcher
again, so a launcher that edited its own record could give away an authority
it never held, for good. For `--no-parent`, both take the launcher's grant,
level, roles, tool servers and right to dispatch from the copy of its record
at the workspace root. A dispatched launcher with no readable root copy may
give nothing. A session a person bound at the root of an instance no dispatch
made has no record at all: it keeps handing out the roles the machine
configuration gives it and no authority, as today, since a person wrote that
configuration.

Second, which root record is read. The launcher's instance record holds a
dispatch id the launcher can edit to name a wider session's dispatch, or
delete. That id is never used. The dispatch id comes from the session
mapping the caller key matched, kept at the workspace root, and it picks the
root copy and is the launcher dispatch recorded on the link, so an edited or
deleted instance record changes neither the check, a withheld right to
dispatch included, nor the launcher's name. A launcher whose dispatch has no
lineage entry may give nothing. A `niwa watch` review's mapping has origin
`watch` and no caller-key hash, and `callerplace.KeySession` matches only
mappings with origin `dispatch` that carry one, so niwa can't identify a
review by caller key: the session it starts is parentless and holds nothing.

Third, the recheck after provisioning. Today `recheckDispatchAuthority`
re-reads the policy and reuses the cap read before provisioning, which is
enough for a child, whose own reads follow the launcher. For `--no-parent` it
reads the launcher's root record again and rebuilds the cap. When the launcher
lost something the dispatch asked for while the instance was being made, the
dispatch is refused and the instance removed, as for a policy that changed.
`recheckDispatchAuthority` is given only the first check's result, so that
result carries the caller the launcher was found from.

Fourth, how the grant is recorded. `CapByDispatcher` marks an authority the
launcher only passes on with the single source `pass-on:dispatcher`, and one
the launcher itself holds through such a grant with `pass-on:lineage`.
`CurrentGrant` keeps those two sources only while a live dispatcher confirms
them, and never with no dispatcher, so a parentless session recorded that way
would hold nothing. Once the check has passed, a `--no-parent` dispatch
records each authority with the source it was asked for by, `dispatch` or
`role:<name>`, as a session a person dispatched does. The sources are rewritten
on the result of the first check and on the recheck's alike, before the two are
compared, so a passed-on grant doesn't read as a policy change and the
authority line dispatch prints matches the record.

Fifth, the pass-on right. Today `passOnCaller` in
`internal/cli/dispatch_authority.go` refuses `--pass-on` from an identified
session with `person-only`, and from an agent session niwa can't identify
with `caller-unplaced`, before any bound is read; `passOnDispatcher` then
checks each asked-for right against the dispatcher's `Held` only, since a
carrier can't pass the right itself on. For a `--no-parent` dispatch from an
identified launcher, `passOnCaller` lets the request through and
`passOnDispatcher` checks each right against `Held` plus `PassOn` from the
cap built from the launcher's root record: an authority it holds or may pass
on (R16a). Anything else is refused with `past-dispatcher`. A dispatch from an
agent session niwa can't identify is still refused `caller-unplaced`. A
session that received the right at launch holds it in its own root record's
`PassOn`, so its own `--no-parent --pass-on` dispatch passes the same check:
the right runs down a line of parentless successors, each launch bounded by
what the giver holds or may pass on, inside the ceiling, and this needs
nothing new. For a child dispatch the design neither blocks nor enables the
right: `passOnCaller`'s `person-only` refusal stays as it is today, the
simplest build, and the owner accepts that.

**After launch, the live walk stops at the session.** `dispatchersOf` in
`internal/cli/grant_resolve.go` is the one function that lists the dispatches
above a session. It asks `IsParentless` first and, when true, returns none.
Its three callers then behave as they do for a session a person dispatched:

- `dispatchersCap` returns no cap, so `CurrentGrant` keeps the session's
  recorded grants and its roles as configured now, inside the current grant
  ceiling, and consults nothing above it;
- `targetDispatcherShare`, behind `dispatcherShare` and
  `rightDispatcherShare`, returns the root share and its level as the bound on
  a change, so the launcher's grant and the launcher's level (`levelOf`) drop
  out together and a person can add an authority the launcher lacks. Its
  refusal text says the root share "bounds a session no other session
  dispatched", which becomes "a session with no parent session", since a
  session did dispatch this one;
- `passable`, with no dispatchers, today bounds the right by the root share.
  For a parentless session whose link names a launcher it keeps the right
  inside the current grant ceiling only, as `CurrentGrant` keeps its grants,
  so a right given at launch stays (R5, R16a). A right a person adds later was
  held to the root share when it was added, by `rightDispatcherShare` above.
  A parentless session with no launcher, from a plain terminal or with a
  stripped link, keeps today's root-share bound, so R3's "no reader's answer
  changes" holds.

The mark is read for the dispatch id in the lineage entry, from the root, and
never from the record the caller passed in, which on some paths is the
instance copy. The session's own children are untouched: their walk reaches
the parentless session, reads what it holds through `held`, and stops there,
because the parentless session has no dispatchers of its own. `held` passes
over a retired dispatch that has no root record to that dispatch's own
dispatchers. A new dispatch always writes a root copy, so only records from
before this feature reach that pass-over. Only a dispatch that reads as a
child is passed over. One that
reads as parentless with no root record holds nothing, so its children get
nothing from it, where passing it over would leave them capped by the ceiling
alone (R15).

**The reports-to readers drop the launcher.**

- The check's dispatcher seat. Today `WithoutDispatcher` is applied only on
  the never-dispatched path (`bindNotDispatched`,
  `internal/authority/bind.go`); a dispatched session goes through
  `CheckBound` (`internal/authority/check.go`), which calls `Decide` directly.
  `BindReader.Parent` changes to return a launcher beside the `*CheckParent`.
  Its CLI implementation, `cliBindReader.Parent` in
  `internal/cli/authority_check.go`, which hands off to `checkParent`, calls
  `workspace.IsParentless` and, when it's true, returns no parent and the
  launcher. `CheckBound` takes the launcher, and when it is set wraps each
  `Decide` answer in its per-point loop in `WithoutDispatcher`, so decider
  `dispatcher` becomes `person` with the existing ` (no dispatcher)` suffix,
  and the answer gains a separate `launcher` object. The fact is computed in
  `internal/cli` and passed in, because `authority` can't import `workspace`.
  `niwa authority decide` calls `Decide` on the record by itself, so
  `printDecide` asks the same question, under the same condition on the
  parent link (see Data Flow), and wraps its answer the same way.
- The authority block. `RenderBlock` reads the same answer. With no `parent`
  it would already print `the person who ran the dispatch`, which is wrong
  here, since a session ran it. `parentText` and `escalationText` gain one
  case for an answer carrying `launcher` (see Key Interfaces).
- The caller subtree. `callerplace.ReadLinks` skips every link whose child is
  parentless: those built from lineage entries, those built from a launch
  record's parent dispatch, and those built from a mapping's
  `parent_session_id`, which only `NamedChildren` returns. `Subtree`,
  `SubtreeDispatches`, `Children` and `NamedChildren` of the launcher, and of
  every session above it, then leave it and everything under it out, and
  `HasDispatcher` and `DispatchHasDispatcher` answer false for it, so a
  refusal says a person runs the command. For a link from a mapping the helper
  asks `IsParentless` with the child's dispatch id; a mapping whose dispatch
  id is missing or invalid can't be asked about, so it stays a child.
  `NamedChildren` backs the hold refusal in `niwa wait` (`liveDependants` in
  `internal/cli/wait.go`), whose doc comment says a missed child would be
  stranded behind its parent's hold. A parentless session is the one that
  refusal should miss: it reports to a person, so its launcher may hold or
  finish while it runs. Both doc comments are rewritten to say so.
- `niwa authority change`. `checkTarget` compares the target record's
  `parent_dispatch_id` with the caller's dispatch, and the launcher's would
  match. It asks `IsParentless` for the target first and refuses with the
  existing `not-dispatcher` word. A person is a nil changer and passes, as for
  any session.
- The koto dispatcher (Decision 5).
- The orphan path and `FindEligibleCoordinator` treat the session as having no
  parent session. The orphan path follows the link in two places: `parentEntry`
  for the session's own parent, and the `ancestors` walk, which climbs through
  each entry's `ParentSession` and `ParentDispatch`. The walk asks
  `IsParentless` for each entry before following its link and ends there with
  no ancestor found, so a live launcher never vetoes the orphan of a
  parentless session's child.

#### Alternatives Considered

**Record a second "director" link beside the parent link, empty for a
parentless session.** Rejected: two links that must agree, a field every older
reader ignores, and every reader still changes to read it.

**Drop the link when lineage is parsed.** Rejected: `niwa lineage show` reads
the same entry and would lose the launcher, and the walk would read a damaged
entry the same way as a parentless one.

**Check `IsParentless` in `dispatchersCap` and `targetDispatcherShare`
separately.** Rejected: `passable` would be a third place to remember, and a
later caller of `dispatchersOf` a fourth.

**Cap the session by a snapshot of what the launcher held at launch.**
Rejected: the launch check already applied that, and a standing copy would
refuse the grants a person is meant to be able to add (R5a, R16).

**Patch `mode.go`, `wait.go`, `stop.go`, `retire.go` and `destroy_caller.go`
separately.** Rejected: a later command that checks the subtree would miss the
case unless its author remembered. `checkTarget` is the one reader that
doesn't go through the helper, so it's the one patched on its own.

### Decision 3: Keeping the mark through rewrites

Resolved inline.

`niwa authority change` rewrites a record after launch, and other features
will add fields. The requirements ask that a rewrite keep every field it
doesn't own (R14), never add or drop the mark, and that every new field read as
no new field where a reader counts entries as held (R15).

Key assumptions:

- `workspace.RewriteAuthorityRecord` stays the only way to rewrite a record.
  A guard test enforces it today.

#### Chosen: use the rewrite path that exists, and keep `relation` out of its reach

The rewrite path landed with the authority-change feature
(`internal/workspace/authority_rewrite.go`). `RewriteAuthorityRecord` takes a
lock beside the root copy, reads the raw object, refuses a newer version,
applies a change to the typed record, merges the typed members over the raw
object so every other member keeps its bytes, and writes the root copy and
then the instance copy. `RestoreAuthorityRecord` and
`RepairAuthorityInstanceCopy` copy the root bytes into the instance for resume
and reset. `TestAuthorityRecordHasOneWritePath` fails when other code writes a
record.

Once `relation` is a typed
member, the merge would write whatever a change function left in
`Record.Relation`. The rewrite compares `relation` before and after the change
and refuses a change that altered it, so no command can make a running child
parentless or turn a parentless session back into a child by rewriting its
record. `relation` is written only at launch. Binding a running session to a
parent is left to a later command (Open follow-ups).

`relation` enters `v1Optional` with default `""`, which says the record
carries no member. Since every new dispatch writes it, `""` reads as a child
only when the lineage entry carries no member either (Decision 1).

#### Alternatives Considered

**A schema version per added field.** Rejected: each feature would carry a
migration in every reader and in the rewrite path.

**One sidecar file per feature beside the record.** Rejected: readers would
need several files that can't be replaced together, and a missing sidecar
would be ambiguous between "not set" and "lost".

**Let a rewrite set the mark, for a later command that detaches a running
child.** Rejected: turning a running child into a parentless session is out of
scope, and a rewrite that can set the mark is a way to skip the launch check
(R6).

### Decision 4: The option, and how option mistakes are reported

Resolved inline.

`niwa dispatch` needs one way to ask for a parentless session (R1).
Separately, it loads the workspace's authority policy before it parses its own
options, so a mistyped option can surface as a policy error, and some option
mistakes report reason `failed` rather than `usage` (niwa#876). The
requirements ask that every option mistake report `usage`, name the option and
launch nothing (R17), and that options be checked before the policy (R18).

Key assumptions:

- No third kind of relation is planned.

#### Chosen: a boolean `--no-parent`, with options checked first

`niwa dispatch --no-parent` starts a parentless session; leaving it out starts
a child when the dispatch comes from an identified session and a parentless
session otherwise. No role or workspace key restricts it, matching the
decision that any session allowed to dispatch may start one.

Dispatch parses and checks every option before `resolveDispatchAuthority`
(`internal/cli/dispatch_authority.go`) calls `config.AuthorityPolicy`:
`parseDispatchRequest`, `parsePassOn`, `parseMCPServerFlags`, the
`--no-mcp-server` conflict, the
`--skill` check (`validateRequestedSkill`), the `--first-read` checks (zero, a
negative count, or the option without `--brief`) and an empty `--environment`.
All of them run after the policy read today and move ahead of it. Checks that
read a file an option names, such as the brief, stay where they are. Every one
of those mistakes goes through `dispatchUsage`. That includes an empty
`--mcp-server` entry, an invalid server name and too many servers. An unknown
option is a cobra error raised before
`RunE`, and dispatch already routes it through `documentingFlagError`
(`internal/cli/json_refusal.go`), which emits a `niwa.refusal/v1` document
only when the parsed `--json` flag is set. When parsing stops at the unknown
option, a `--json` after it was never parsed, so no document is printed. The
change is to that function: since cobra hands a flag-error function only the
command and the error, it also reads the raw arguments after the verb from
`os.Args` and treats a literal `--json` among them as set. Resume and retask
share the function, so they gain the same document for the same mistake, and
the document carries reason `usage` and names the option. A value given to the
boolean that isn't one (`--no-parent=maybe`) is a cobra parse error and takes
the same path. Nothing is created on any of these paths.

`--parent-from` is removed (Decision 2): the calling session is the launcher,
and a dispatch that passes the option fails as an unknown option. shirabe's
worker dispatch adds it only when `niwa dispatch --help` lists it, so nothing
there breaks; a follow-up in shirabe can delete that code. `--no-parent`
combines with `--no-dispatch`, which only stops the new session from
dispatching.

#### Alternatives Considered

**Keep `--parent-from` to name the launcher.** Rejected by the owner: the
launcher is the session that runs the dispatch, which niwa identifies
itself; a flag naming an instance let the working directory, not the caller,
decide whose authority the check read.

**`--relation=child|parentless`.** Rejected: a value to validate and more to
type for a two-way choice.

**`--report-to=person`.** Rejected: it reads as if the caller could name any
recipient, and says nothing about authority.

**An environment variable.** Rejected: it doesn't appear in `niwa dispatch
--help`, which is how shirabe's worker dispatch detects what the host's niwa
supports.

### Decision 5: Where a parentless session's workflow questions go

Resolved inline.

niwa sets `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` for a
dispatched worker from its caller, which routes the worker's koto questions
to the caller. The requirements ask that a parentless session's questions
reach a person and that resume, retask and the session-start correction never
restore the launcher (R9).

Key assumptions:

- koto with no dispatcher anchor routes a question to the owner, which is the
  path a session nobody dispatched takes today. This is inferred from how
  niwa and shirabe use it. niwa's functional suite runs without koto and
  shirabe, so a manual check recorded with the build's pull request covers it.

#### Chosen: no koto dispatcher

For a `--no-parent` dispatch, niwa sets neither variable, removes both from
the settings environment and the process environment it passes on (so the
launcher's own values aren't inherited), and records neither in the launch
record. Resume and retask re-apply what the record holds, which is nothing.
The session-start correction already does nothing when the launch record names
no dispatcher.

#### Alternatives Considered

**An explicit person anchor.** Rejected: koto has no anchor kind for a person
today, so this would need a koto change for the same result.

**The launcher's own dispatcher.** Rejected: that is still a session, not a
person.

### Decision 6: How the skill tells an agent which kind to start

Resolved inline.

The owner ruled that the launching agent decides, following what the person
said, judging when they said nothing, and asking when it's unclear (R19). The
skill text has to carry that as a judgment an agent can make.

Key assumptions:

- An agent can tell, from what it's doing, whether it will read and act on the
  result of the work it is starting.

#### Chosen: one question, three steps, and the case agents get wrong

The skill asks the agent one question for each dispatch: will you manage this
work, meaning direct it, read its result and act on it? Yes is a child, no is
`--no-parent`. It answers in order: what the person said about it wins; when
they said nothing, judge from the work; ask only when neither settles it. It
then names the mistake to avoid: a person asking for work isn't the same as a
person wanting to manage it, so a unit of the agent's own lane is its child
whoever asked.

#### Alternatives Considered

**Parentless whenever a person asked for the work.** Rejected by the owner: it
takes work away from the session that should manage it.

**Always ask.** Rejected: most dispatches answer the question themselves, and
a question on each would train people to answer without reading.

## Decision Outcome

The choices make one rule: the parent link says who launched a session, one
mark says the session has no parent, and the launcher counts at launch and
nowhere after it.

At launch the dispatch goes through the same check as a child's, pass-on right
included, against the launcher's root record. From then on the session stands
where a session a person dispatched stands. Three things bound it at every
read, as configured at that moment: the workspace's grant ceiling and level
ceiling on everything it holds; its own role, which grants what the role
declares now; and its own record, with whatever a person has added or
withheld since. Anything added to it later is also checked against the root
share when it is added. Everything it was
given at launch, a pass-on right included, stays.

This niwa reads a mark it can't make sense of as parentless, so a damaged
record shows.

The readers change in few places. The walk stops in one function that three
callers share. The subtree change covers every command that checks its caller
against the subtree, and `niwa authority change` gets its own check because it
reads the record directly. The check answer uses the words the gate and
shirabe already know: no dispatcher, decider `person`, the existing
no-dispatcher suffix, and a new `launcher` key no existing reader looks at.

One consequence is accepted on purpose. Taking a grant from the launcher
leaves it on parentless sessions the launcher already started, and a person
changes those directly.

## Solution Architecture

### Overview

```
niwa dispatch --no-parent
  |-- options checked (usage refusals)        [cli/dispatch_authority.go]
  |-- policy loaded, request resolved
  |-- launcher found: caller key -> root mapping
  |-- CapByDispatcher(launcher's ROOT record)   [held + may pass on]
  |-- records written: parent link + relation:"parentless"
  |     (a child dispatch writes relation:"child")
  |     authority record (instance + root), lineage entry,
  |     mapping (display copy only)
  |     grant sources as asked for, never pass-on:*
  |     pass_on as asked for, inside held + may pass on [passOnDispatcher]
  |-- launch env: no KOTO_DISPATCHER_* (removed if inherited)
  '-- session starts

later reads (IsParentless: true unless both root copies say child
             or neither carries the member)
  grant:      dispatchersOf -> none: ceiling + own role + own record
  its child:  walk reaches this session and stops here
  change:     person: bounded by ceiling + root share
              launcher: checkTarget -> not-dispatcher
  check seat: no dispatcher, decider person, "launcher" key
  subtree:    ReadLinks skips its links
  orphan:     parentEntry -> none; ancestors walk stops here
  watch:      FindEligibleCoordinator -> none
  lineage:    niwa lineage show -> "started with no parent by"
```

### Components

- **`internal/cli/dispatch.go`, `dispatch_authority.go`**: the `--no-parent`
  flag; the launcher's share read from its root record for it (`sessionCap`);
  `instanceCap` still deciding whether a dispatch made the caller's instance
  and carrying the withheld-dispatch note;
  `passOnCaller` letting an identified launcher's `--no-parent --pass-on`
  through, and `passOnDispatcher` checking it against
  `Held` plus `PassOn` from the launcher's root-record cap; grant sources
  recorded
  as asked for; option checks moved ahead of `config.AuthorityPolicy`;
  `dispatchUsage` for every option mistake.
- **`internal/cli/json_refusal.go`**: `documentingFlagError` finding a
  `--json` that parsing never reached.
- **`internal/authority/record.go`**: `relation` in `v1Optional` with
  default `""`, and `Record.Relation` written by every new dispatch,
  `"child"` or `"parentless"`.
- **`internal/workspace`**: `IsParentless(root, dispatchID)`, reading the two
  root copies by Decision 1's table; `RewriteAuthorityRecord` refusing a
  change to `relation`.
- **`internal/cli/grant_resolve.go`**: `dispatchersOf` returning none for a
  parentless session, which stops `dispatchersCap`, `targetDispatcherShare`
  (so `dispatcherShare`, `rightDispatcherShare` and the level bound) and
  `passable` there; `passable` keeping a parentless session's right inside
  the ceiling only; `held` passing over only a dispatch that reads as a
  child.
- **`internal/cli/authority_change.go`**: `checkTarget` refusing a session
  changer on a parentless target.
- **Session mapping**: `relation` as a display copy for `niwa list --json`,
  written on every dispatch; no decision reads it. Resume carries it over
  with `parent_session_id` when it rewrites the mapping.
- **`internal/lineage/entry.go`**, **`internal/cli/lineage.go`**: `relation`
  as a typed member of the entry; `niwa lineage show` text prints
  `started with no parent by <session>` in place of `directed by`.
- **`internal/authority/check.go`, `bind.go`, `block.go`**: the seat reads as
  no dispatcher through `WithoutDispatcher`; the check document gains
  `launcher`; the block's `Parent:` and `Escalation target:` lines gain their
  parentless form.
- **`internal/callerplace/subtree.go`**: `ReadLinks` skips a parentless
  session's links, so `NamedChildren` never sees them.
- **`internal/cli/koto_dispatcher.go`, `dispatch_env.go`**: no dispatcher;
  inherited values removed.
- **`internal/cli/observe_orphan.go`**, **`internal/watch/coordinator.go`**:
  no parent for these two; in `observe_orphan.go` both `parentEntry` and the
  `ancestors` walk ask `IsParentless`.
- **`internal/workspace/rootskills/dispatch/SKILL.md`**: the judgment in
  Decision 6; the `--profile` bullet.
- **Guides**: `docs/guides/authority-grants.md` and
  `docs/guides/dispatch-lineage.md`.

### Key Interfaces

**The authority record.** One new optional member:

```json
{
  "schema": "niwa.authority.record/v1",
  "record": true,
  "parent_session_id": "<launcher session>",
  "parent_dispatch_id": "<launcher dispatch>",
  "parent_dispatch_source": "keyed",
  "relation": "parentless",
  "...": "every other member unchanged"
}
```

**The lineage entry.** The same member, `"relation": "parentless"`, beside
`parent_session` and `parent_dispatch`.

**`niwa authority check` for a parentless session.** Text:

```
dispatcher: none (started with no parent by session <name>; reports to a person)
```

JSON: `parent` is absent, as it is today for a dispatch with no parent
session (`CheckDoc.Parent` is `json:"parent,omitempty"`), and a new member
names the launcher. `CheckDoc` gains `Launcher *CheckLauncher` with
`json:"launcher,omitempty"`, so a child's answer is byte for byte unchanged,
and `CheckDoc.Text()` gains the branch that prints the line above when
`Parent` is nil and `Launcher` is set:

```json
"launcher": {"session_id": "...", "session_name": "...", "dispatch_id": "...", "relation": "parentless"}
```

`session_name` is left out when niwa has no name for the launcher, and the
text then prints its session id. A launcher niwa couldn't verify has neither;
the object then holds `relation`, `session_source: "stripped"` and, when the
record has one, `dispatch_id`, and the text says `an unrecorded session`. Each
point that would name decider `dispatcher` names `person`, with the existing
` (no dispatcher)` suffix on its source. No state, decider or author-exclusion
word is added. `niwa authority show --json` gains the same `relation` member;
its version doesn't change, since the member is optional. Its text, which
prints the parent session id, adds `(started with no parent)` after that id,
or after the `none` it prints for a stripped link. Both come from
`IsParentless` and not from the instance record the command prints, which the
session can edit.

**The authority block for a parentless session.** Two lines differ from a
child's:

```
Parent: none -- the person running the sessions (started with no parent by "<name>", which gives this session no direction)
Escalation target: the person running the sessions
```

The nine statements stay as they are. Statement 6 recognises a message from
the parent's address, and this line gives none, so no session's message is a
parent's word; statement 7 already names the person running the sessions. The
launcher's name goes through `Sanitize`.

**`niwa list --json`.** `parent_session_id` stays; a `relation` member is
added beside it, `"parentless"` or `"child"`, for every session whose mapping
carries one.

**Refusals.** No new reason word. From the launcher or any session above it:

- `niwa mode set` and `niwa wait`: `session-context`, with today's text,
  `--<flag> names a session outside the ones this session dispatched, directly
  or through the sessions it dispatched, so it can't act on it; ask a person
  to do it`;
- `niwa stop`, `niwa retire`, `niwa cleanup`, `niwa destroy` and `niwa reset`:
  `session-context`, with today's text that the session isn't in the dispatch
  subtree of the session running the command. The clause that says who runs it
  instead names a person; for a parentless session it says the session was
  started with no parent, in place of today's `niwa holds no verified record
  of which session dispatched it`, which would be untrue;
- `niwa authority change`: `not-dispatcher`, its text saying the session was
  started with no parent and only a person changes it.

A `--no-parent` dispatch asking for too much gets the refusal a child's does,
from `WiderThanDispatcherError`.

**Option errors.** `niwa dispatch --json --no-parnet ...` prints a
`niwa.refusal/v1` document with reason `usage` and text naming `--no-parnet`;
no instance, record or job is created.

### Data Flow

**Launch.** The launcher is found by the caller key (Decision 2). `--no-parent`
changes where the launcher's share is read (its root record), the recorded
grant sources, the `relation` member, and the launch environment. A dispatch
from a plain terminal, with or without the option, has no launcher: the root
share caps it as today and
the records hold no parent link and `relation: "parentless"`. No reader's
answer changes there, since there was no launcher to stop following (R3). The
check takes the parentless form only when `IsParentless` is true and the
parent link names a launcher or is stripped; with neither, `checkParent`
returns no launcher, so the check, `niwa authority decide`, the text of `niwa
authority show`, the block, `niwa lineage show` and `niwa list` print today's
answer for a session a person dispatched, apart from the `relation` member in
JSON.

**A read of the session's grant.** `resolve` calls `dispatchersCap`, which
calls `dispatchersOf`, which answers none. `CurrentGrant` runs with no cap:
grants recorded with source `dispatch` stay, each role grants what it declares
now, what a person withheld is dropped, and all of it is kept inside the
current grant ceiling. The effective level is the stricter of the recorded one
and the current level ceiling.

**A read of its child's grant.** The child's `dispatchersOf` names the
parentless session. `childShare` reads what that session holds as above and
what it may pass on, and the child is capped by both. Nothing above the
parentless session is reached.

**A person changes it.** `niwa authority change` places the caller as a person,
so `checkTarget` passes. The bounds are the current ceilings and, since
`dispatchersOf` answers none, the root share. An authority the launcher lacks
is added when both allow it. The rewrite keeps `relation`.

**The launcher is narrowed, retired or removed.** Nothing reads it for the
parentless session, so nothing changes there. The launcher's own children lose
what it lost.

### Amendments to niwa draft PR #827

niwa draft PR #827 (read at head `187c6295a`) holds the requirements, design
and plan for the authority block, which tells each session its parent and its
escalation target from niwa's record. Its niwa steps are built. For a
parentless session both lines name a person, and the launcher appears only as
the session that launched it. This design doesn't edit #827; the holder of
that work lands these amendments. Each entry names the text as it stands and
the change.

**PRD (`docs/prds/PRD-session-grant-knowledge.md`):**

1. Terms, the escalation-target entry. Its first sentence reads in #827
   exactly as:

   > - The **escalation target** is where a session sends a step it can't take:
   >   the session that dispatched it (its parent), named by its session name, or,
   >   for a dispatch run outside any session, the person who ran it.

   Replace that sentence with: "The **escalation target** is where a session
   sends a step it can't take: the session that dispatched it (its parent),
   named by its session name; or a person, for a session started with no
   parent or for a dispatch run outside any session. The session that launched
   a parentless session is never its escalation target." The rest of the entry
   is unchanged.
2. Terms, the parent entry. Its first sentence reads in #827 exactly as:

   > - A session's **parent** is its immediate parent: the session that
   >   dispatched it, as the parent link niwa recorded at dispatch names it, or,
   >   for a dispatch run outside any session, the person who ran it.

   Add after it: "A session started with `niwa dispatch --no-parent` has no
   parent session: the person running the sessions is its parent for the rules
   below, and the session that launched it is neither its parent nor, for that
   session, a dispatcher." In the same entry, "its **children** are the
   sessions it dispatched" gains "other than those it started with no parent".
3. R3, the clause "the escalation target, as the parent's session name or as
   "the person who ran the dispatch";". Change it to: "the escalation target,
   as the parent's session name, as "the person who ran the dispatch", or, for
   a session started with no parent, as "the person running the sessions";".
4. R4, statement 4, "A step the session can't take goes to its escalation
   target, named again here." No change to the statement or the other eight.
   Add as a new paragraph after the list: "For a session started with no
   parent, the escalation target statement 4 names is a person, and no
   session's message is the parent's word under statement 6."
5. R9, the sentence "With decider `dispatcher`, or author exclusion on, the
   step goes to the escalation target." Add right after it: "The check answer
   of a session started with no parent never names decider `dispatcher`; its
   dispatcher points read as `person`."
6. R14, the sentence "With no dispatching coordinator, a manager records the
   person who started it as its escalation target without inferring the row or
   asking." Replace with: "With no dispatching coordinator, or when started
   with no parent, a manager records a person as its escalation target without
   inferring the row or asking."
7. R25, which lists the `Parent:` line's four forms. Add a fifth: "5. `none --
   the person running the sessions`, followed by the launching session's
   address or id as the session that started it and gives it no direction, when
   the check answer has no parent and carries `launcher` (a session started
   with no parent)." In the closing sentence, "With no address (cases 2 and
   3)" becomes "With no address (cases 2, 3 and 5)", and add: "In case 5 the
   parent's word is the word of the person running the sessions, as in case
   4."
8. R29, where it says a session's grant is already capped by its parent's live
   grant at dispatch. Add: "For a session started with no parent, the grant of
   the session that launched it caps it at launch and isn't read again."
9. Acceptance criteria. Insert after the criterion beginning "A dispatch with
   `--role coordinator` and no prompt text, run from a parent session": "The
   same dispatch with `--no-parent` launches a session whose received context
   names a person as parent and escalation target and the launching session
   only as the session that started it (R3, R25)."
10. Acceptance criteria. The criterion beginning "A hostile parent address
    (quotes, newlines, ANSI and bidirectional-override characters" gains "A
    hostile launcher name renders the same way in the line's fifth form."
11. Acceptance criteria. "A manager with no dispatching coordinator records the
    person who started it as escalation target with no inferred row and no
    question (R14)." gains "So does a manager started with no parent, though a
    session dispatched it."

**Design (`docs/designs/DESIGN-session-grant-knowledge.md`):**

1. Decision 6's table of the `Parent:` line's four forms. Add a row: check
   answer with no `parent` and a `launcher`; line as in the PRD's fifth form.
2. The paragraph after the nine statements that begins "The statements don't
   change with the `Parent:` case." Add: "When the line says `none`, the
   launching session it names is not an address statement 6 matches, and the
   word of the person running the sessions is the parent's."
3. The block template's "`Parent: <one of Decision 6's four forms>`" and
   "`Escalation target: <parent session name, or the person who ran the
   dispatch>`" become "five forms" and gain ", or the person running the
   sessions".

**Plan (`docs/plans/PLAN-session-grant-knowledge.md`).** The plan is now a
table of filed issues, and an issue's criteria live in the issue. Three rows
describe text this feature changes, and all three niwa issues are closed, so
the change is built by this feature's own steps, not by reopening them:

1. The row for niwa#1025, "with the `Parent:` line in its four forms and the
   nine rule statements": note that the fifth form comes with parentless
   dispatch.
2. The rows for niwa#1026 and niwa#1027 (the block on resume, clear and
   compact, and the guide): the same note. The re-delivered block and the
   guide take the new form from the same renderer.
3. The rows for shirabe#2790 (route a step the session can't take to its
   escalation target, and the manager's standing procedure) and shirabe#2791
   (the parent's word): add that a session started with no parent takes a
   person as its target and treats no session's message as its parent's word.

## Implementation Approach

The phases below group the work by technical area. The PLAN cuts the same
work into steps, each its own pull request, so that every step leaves a
working parentless session behind it. A step follows its PLAN entry, and the
phases here say what each piece involves:

| PLAN step | Work from the phases |
|-----------|----------------------|
| 1 | Phase 1; Phase 2's `--no-parent` option; Phase 3's grant walk, check seat and block lines |
| 2 | Phase 3's subtree skip and `checkTarget` |
| 3 | Phase 3's koto dispatcher |
| 4 | Phase 3's orphan path, watch coordinator, `niwa lineage show`, `niwa list --json`, `niwa authority show` and the sanitising of the launcher name in those listings |
| 5 | Phase 2's option checks before the policy and `documentingFlagError` |
| 6 | Phase 4 |

The mark, the launch check against the root record and the stop in the walk
land in one step. A build with the mark and no stop would keep the launcher's
cap, which is safe but not the feature; a build with the stop and a launch
check that reads the instance copy would let a launcher hand out what it
doesn't hold. Between step 1 and steps 2 to 4 the session's check already
names a person while its launcher can still act on it, its koto questions go to
the launcher and the watcher follows the launcher; the build lands those steps
before parentless dispatch is announced in the guides (step 6).

### Phase 1: The mark

- `relation` in `v1Optional`, `Record.Relation`, the lineage member, and
  `IsParentless` by Decision 1's table, with a test per row: both child,
  neither marked, both parentless, the two differing, a missing authority
  copy beside a marked lineage entry, an unparseable copy and an unknown
  value. Every row but the first two reads as parentless.
- `RewriteAuthorityRecord` refusing a change that alters `relation`, with a
  test that a rewrite keeps the mark in both copies.
- Golden fixtures of a child's records from the commit before this phase,
  dispatched from a session at the workspace root so the parent source is
  `keyed` then and now; a test that a child's records match them apart from
  `"relation": "child"`.
- A test that a dispatch reading as parentless with no root record is never
  passed over: its child holds no named authority.

### Phase 2: The option and its errors

- Every dispatch finds its launcher by the caller key through the root
  mapping, `--parent-from` is removed, and every dispatch writes `relation`
  in all records. `--no-parent` reads the launcher's share from its root
  record, rebuilds the cap at the recheck, and records grant sources as asked
  for.
- Options checked before `config.AuthorityPolicy`; every option mistake
  through `dispatchUsage`; `documentingFlagError` finding a `--json` that
  parsing never reached.
- Tests: a launcher whose instance record was edited to add an authority,
  role, level or tool server, or to name another session's dispatch, can't
  give it to a parentless session; a launcher narrowed during provisioning
  can't either; each
  mistake in R17 gives reason `usage`, names the option, and creates nothing;
  an option mistake is reported over an invalid policy.

### Phase 3: The readers

- `dispatchersOf` answering none for a parentless session, with tests through
  each of its three callers: the live grant, the bounds on a change and the
  pass-on right. A test where the parentless session's child is capped by it
  and not by the launcher.
- Check seat, `launcher` key and text line; the block's two lines; subtree
  skip for all three kinds of link; `checkTarget`; no koto dispatcher; orphan
  path (`parentEntry` and the `ancestors` walk); watch coordinator;
  `niwa lineage show`; `niwa list --json`.
- The launcher name sanitised at every site that prints it.
- A test where an instance record carries the mark and the root copies don't:
  the session stays a child.

### Phase 4: Skill text and guides

- The `/dispatch` skill gains a short section before "Launch the worker" with
  Decision 6's judgment and the option. The launch step gains a `--profile`
  bullet: pass it when the session has a role the workspace declares a profile
  for; leaving it out applies the workspace's default profile, if one is set
  (niwa#601).
- The authority guide adds a parentless section: how to start one, that its
  launcher bounds it at launch only, what bounds it afterwards, that taking a
  grant from the launcher leaves it on parentless sessions already started and
  a person changes those directly, which commands the launcher can't run on
  it, where its questions go, how a damaged mark reads. The guide already
  uses "parentless" for a dispatch run from no session, which starts from the
  root share; those passages are reworded to say so, since what they state is
  untrue of a session started with `--no-parent`. The lineage guide says how
  `niwa lineage show` marks one. Both guides drop `--parent-from` and say the
  calling session is the launcher wherever it runs.

### Acceptance evidence

Each item below is a test the build adds or, for the question routing, a
manual check recorded with its pull request; the PRD lists the full set.

- In a parentless session started under level `supervised`, `niwa authority
  check` names no dispatcher, every point names decider `person`, the JSON has
  no `parent` member and `launcher` names the launching session.
- `niwa lineage show` for it names the launching session and says it was
  started with no parent.
- From the launcher, `niwa mode set`, `niwa wait`, `niwa stop`, `niwa retire`,
  `niwa cleanup`, `niwa destroy`, `niwa reset` and `niwa authority change` on
  it are refused, and each succeeds on a child the launcher dispatched beside
  it; a person at a terminal succeeds on the parentless session.
- A `--no-parent` dispatch asking for a level, named authority, role or tool
  server the launcher may not give is refused as wider than its dispatcher,
  and so is one whose launcher edited its own instance record to claim it or
  to name another session's dispatch, or deleted that record.
- After `merge-pr` is taken from the launcher, with no new dispatch, `niwa
  authority check --point merge-pr` in the parentless session still reports it
  held, and in a child started beside it reports it not held.
- A person adds `close-issue`, which the launcher doesn't hold, to the
  parentless session with `niwa authority change`, and its next check reports
  it held. The same change on the child is refused with `past-dispatcher`.
- A child of the parentless session loses `merge-pr` when the parentless
  session does, and not when the launcher does.
- A question the session raises with `shirabe question raise` shows on the
  person's pending list and the launcher receives no message about it; its
  launch record and settings hold no koto dispatcher, even when the launcher's
  environment had one.
- `niwa dispatch --json --no-parnet` prints a refusal with reason `usage`
  naming `--no-parnet`, and nothing is launched.

## Security Considerations

**What a parentless session may hold.** At launch it gets no more than its
launcher may give: the dispatch runs the never-wider check a child's does, for
the level, named authorities, roles, tool servers and the right to dispatch,
before anything exists and again after provisioning. There is no path around
it. The option changes the relation, never whether the launcher is looked up;
a launcher niwa can't verify may give nothing, as for a child; and only a
dispatch run outside any agent session has no launcher, which is capped by the
root share as today.

After launch the session is bounded as one a person dispatched. Its role is
read as configured now, so widening that role in the workspace's configuration
widens the session, even past what its launcher could have given. That change
is a person's to make, and it reaches every session with the role.

**The launch check trusts nothing in the launcher's own instance.** For a
child, a launcher that edits its own instance record gains nothing lasting,
since the child's reads walk up to the root copies. A parentless session is
never checked against its launcher again, so the launch check is the only
guard. It reads the launcher's share from the root copy of its record for that
reason, finds that copy through the root mapping the caller key matches and
never through an id the instance holds, and reads the root copy
again after provisioning. A dispatched launcher with no readable root copy, or
with no lineage entry, may give nothing.

What remains is the workspace root itself. The caller key is matched against
the session mappings kept there, so a process that could rewrite a mapping,
its own included, could launch as another session, as it could already run
`niwa mode set` or `niwa stop` as it. The workspace gate counts a write to
the mappings as a guarded write, as it does for the record copies and the
lineage entries, and the same limit applies to all three: niwa can't enforce
that against a process of the same user outside the gate.

**What the launcher can do afterwards.** Nothing that directs or reshapes the
session. It can't change its authority (`checkTarget` refuses it), set its
mode, wait on it, stop it, retire it, clean it up, destroy it or reset it (it
isn't in the launcher's subtree, nor in that of any session above it), and its
messages aren't a parent's word, since the block names no address. `niwa
retask` and `niwa resume` check no caller today, for a parentless session or a
child, so a launcher can still run either by name. Leaving them open is
deliberate before general availability; a later caller check is listed under
Open follow-ups.

**Accepted consequence: narrowing the launcher doesn't reach the sessions it
started with no parent.** When a person takes a grant from a session, for
example because it misused it, the parentless sessions it had already started
keep that grant. The person takes it from each of them with `niwa authority
change`, or from all sessions at once by narrowing the workspace's ceiling or
the role they share. `niwa lineage show` still names the launcher of each, so
they can be found. The owner chose this over a cap that follows the launcher.
The same holds for a child misread as parentless after its record was
damaged: it doesn't follow its launcher's later narrowing either. The owner
accepts both, and no further mitigation is required.

**The mark.** It now decides two things, who directs a session and whether its
launcher still caps it, so it is worth forging. `IsParentless` reads only the
two copies at the workspace root. A session that
writes the mark into its own instance record, or into its session mapping,
changes nothing: no decision reads it there. No rewrite of a record can add it
either. A session that could write both root files could drop its launcher's
cap and direction, but the same write access would let it edit its own grant
directly, so the mark opens nothing new there. Those directories are protected
the same way for both: the workspace gate counts a write to either as a guarded
write, and the ephemeral-session guide lists both among the places to deny an
agent writes to. niwa can't enforce the denial itself.

Damage reads the other way round. Editing or damaging one root copy, or a
copy niwa can't parse, makes any session read as parentless, a child
included. That is the owner's ruling: the session then names no dispatcher in
its own `niwa authority check` and sends its questions to a person, so the
fault is seen. The cost is accepted on purpose. A session able to damage one
root copy escapes its launcher's cap and direction, and because a session
read as parentless takes its role as configured now with no launcher cap, its
role's grants can reach further than the launcher allowed. The gate guards
both directories against an agent's writes, but not against a process of the
same user outside the gate. Two things keep it from reaching further. A
session read as parentless whose root authority record is gone passes
nothing to its children (Decision 2). And removing the member from both
copies reads as a session from before this feature, a child, which takes
writing both files.

**Who started it stays on record.** The parent link is written as for a child,
`niwa lineage show` names the launcher, and the session's telemetry and
principal come from the launcher as a child's do, so starting a parentless
session hides nothing about where it came from. A launcher niwa can't place is
recorded as `stripped`, as for a child.

**Who may start one.** Any session allowed to dispatch may start a parentless
session, and afterwards only a person can act on it, apart from `niwa retask`
and `niwa resume`, which stay open to the launcher by choice for now. The
owner chose that, with no restricting setting for now.

**External input and supply chain.** Nothing new is downloaded or executed.
The one new input, `relation`, is read as a closed value. There is no new
dependency.

**Data exposure.** The check answer, the block, `niwa list --json` and
`niwa lineage show` carry the launcher's session id and name. The lineage entry
already held them, so no new fact is recorded, but the name now reaches more
outputs, and another session chose it. Every site that prints it passes it
through a sanitiser that strips control and format characters and cuts it to
one line.

## Consequences

### Positive

- A session can start work that stands on its own, and that work answers to a
  person from its first turn.
- Changing one session's authority changes it and its children, never a
  session that only happened to be started from it.
- A person can give a parentless session any grant the workspace allows,
  without first giving it to the launcher.
- After launch a parentless session runs on the path a session a person
  dispatched already takes, so there is no third set of rules to maintain.
- Option mistakes in `niwa dispatch` are always usage errors that name the
  option, reported before any policy error.

### Negative

- Taking a grant from a session no longer reaches everything that session
  started. Parentless sessions keep it until a person changes them.
- The launch check carries more weight for a parentless session than for a
  child, since no later read repeats it.
- `niwa retask` and `niwa resume` don't check their caller, so a launcher can
  still run either on a parentless session by name. This is deliberate for
  now: before general availability the owner leans toward flexibility over
  safety.
- A damaged root record makes a session, a child included, read as
  parentless and out of its launcher's reach until a person restores it.
- Routing the session's koto questions to the owner rests on koto's
  no-dispatcher path, which this design reads from how niwa and shirabe use it
  rather than from koto's code.

### Mitigations

- The authority guide states the first one plainly and says how to find and
  change the sessions a launcher started: `niwa lineage show` names each
  one's launcher, and the ceiling and the shared role reach them all at once.
- The launch check reads the launcher's share from root records only and again
  after provisioning, and its tests include a launcher that edited its own
  instance record, its dispatch id among the edits.
- A manual check recorded with the build's pull request shows a question
  reaching the pending list, so a koto difference is caught before release.
- The #827 amendments are listed line by line above, so its holder can land
  them.

### Open follow-ups

These are left open on purpose. This design proposes them and files no issue
for them; whoever takes the build decides when each is filed.

- **A command that binds a session to a parent.** Not scoped, and no
  requirement covers it. It would make a running session the child of
  another, mostly for parentless sessions but of use elsewhere, and notify the
  old parent, when there is one, and the new one. It answers a launcher that
  should have kept control of a session it started without a parent, and a
  session started as the wrong kind. `niwa dispatch` may later gain
  `--parent` as shorthand for dispatching a parentless session and then
  binding it to a parent, with both parents notified.
- **Deleting `--parent-from` handling in shirabe.** shirabe's worker dispatch
  adds the option only when `niwa dispatch --help` lists it, so the removal
  breaks nothing; a follow-up there can delete that code.
- **A caller check on `niwa retask` and `niwa resume`.** Neither checks its
  caller today, and that is left as it is by choice before general
  availability. Once the toolkit matures, a launcher may be refused both on a
  parentless session too, beside the commands PRD R8 lists. The check would reuse the dispatch subtree helper the way
  `niwa stop` does, and give both the same outside-the-subtree refusal.
- **A listing of the parentless sessions a session started.** After taking a
  grant from a launcher, a person finds its parentless sessions through
  `niwa lineage show` on each. A filter on `niwa list` would show them in one
  read.
- **A koto acceptance test for owner routing.** A parentless session's
  questions reach a person only because koto, with no dispatcher anchor,
  routes a question to the owner. Step 3's manual check shows it from
  niwa's side; a test in koto itself would pin the behaviour where it lives.
