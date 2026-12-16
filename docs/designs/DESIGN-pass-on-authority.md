---
schema: design/v1
status: Draft
problem: |
  niwa caps every dispatched child by what its dispatcher holds, at dispatch
  and again on every read of the child's held set, and that one cap is the only
  path by which a child can get a named authority. A coordinator that should
  let its workers merge therefore has to hold merge-pr itself. Giving a
  session the right to pass a named authority on without holding it means
  splitting "what this session holds" from "what its children may hold" in the
  record, in the dispatch cap and in the live lineage walk, without any reader
  that exists today, an older niwa included, counting the new right as held.
upstream: docs/prds/PRD-pass-on-authority.md
---

# DESIGN: Passing on an authority without holding it

## Status

Draft

## Context and Problem Statement

A session's authority lives in its authority record, which niwa writes in two
copies: the instance copy at `<instance>/.niwa/authority.json`, which the
gate, `niwa authority check` and `niwa authority show` read for the session
itself, and the workspace-root copy at
`.niwa-lineage-authority/<dispatch-id>.json`, which `RewriteAuthorityRecord`
reads under its lock and writes first. The record's `grant` member lists the
named authorities the session was given, each with its sources (`dispatch`,
`root-share:<origin>`, `role:<name>`).

What a session holds is never read from its record alone. `grantResolver` in
`internal/cli/grant_resolve.go` walks the lineage store up through each
dispatcher, reads the dispatcher's record, resolves its held set the same way,
and intersects the results into a `DispatcherCap`. `authority.CurrentGrant`
then keeps only the grant entries inside the live ceiling and inside that cap.
The same resolver feeds the gate and `check` (through `authority.Bind`),
`show`'s "held now" line, the dispatch-time never-wider check
(`callerCap` and `authority.CapByDispatcher`), and the bounds of
`niwa authority change` (`changerShare`, `dispatcherShare`). When the walk
can't establish a child's dispatchers, it falls back to
`authority.RecordedHeld`, the child's own record capped by the ceiling.

That walk uses one function, `held(id)`, for two questions: what dispatch `id`
holds, and what a child of `id` may hold. Today they have the same answer, so
a child can never hold an authority its dispatcher doesn't. The feature needs
them to differ for the authorities a person has given the dispatcher the right
to pass on. The technical problem is to carry that right in the record, count
it only where a child is being capped, keep it out of every held answer, and
make the rest of the requirements hold:

- **It is never held.** A session with the right for `merge-pr` and no grant
  of it gets the same held answer, decider and verdict from the gate,
  `check`, `decide`, `niwa list --json` and its authority block as a session
  without the right. Only `show` and `check` add a statement that it may pass
  the authority on.
- **Named authorities only, given only by a person.** The right covers names
  such as `merge-pr`, `close-issue` and `cut-release`, never the level or tool
  servers. `niwa dispatch` and `niwa authority change` accept it only from a
  caller placed as a person at a terminal; an identified session is refused
  with a new reason, `person-only`, after the existing caller checks
  (`caller-unplaced`, `self-change`, `not-dispatcher`).
- **Bounded at the time it's given and again on every read.** It must sit
  inside the effective grant ceiling (`past-ceiling` in place, the existing
  outside-the-grant-ceiling refusal at dispatch) and inside what the carrier's
  own dispatcher holds, or the root share for a carrier with no dispatcher
  (`past-dispatcher`). Every read re-caps it by the current ceiling and the
  carrier's dispatchers.
- **One hop.** A child that got an authority through the right holds it like
  any other child and has no right of its own. What it gives its own children
  is decided by the existing never-wider rule against what it holds.
- **Removal reaches the children.** Removing the right, or the ceiling or the
  carrier's dispatcher dropping it, makes every child that held the authority
  only through the right read as not holding it on its next read, with no
  write to the child. On any path where a child's held set is computed
  without its dispatchers (missing or malformed lineage, dispatcher record
  unreadable at both copies, carrier retired), an authority it got through
  the right is not held.
- **Older readers read nothing.** The latest release before this feature
  (v0.57.0 when the requirements were written) must read the carrier's record
  as valid, holding nothing and passing nothing, must read a child as holding
  no more than this release does, and must keep the right's bytes when it
  rewrites the record.
- **Root copy only.** The right is honoured only as the workspace-root copy
  carries it; the instance copy is one the session can edit.
- **Not from roles or the root share; not on reviews.** This feature gives the
  right only through a person's dispatch or change. A review `niwa watch`
  stages carries none.

Every write goes through `RewriteAuthorityRecord`, and the record stays
advisory: this changes what the record says and who may give what, not what
stops a session that ignores it.

## Decision Drivers

- **No existing reader may count the right as held.** `CurrentGrant`,
  `RecordedHeld`, `HeldAuthorities`, the gate's binding and v0.57.0's frozen
  copies of them must all leave it out. This rules out anything that puts the
  right into `grant` with a known source.
- **Older niwa on the same host fails narrow.** A record shape v0.57.0 reads
  as malformed refuses lookups and dispatches; one it reads as wider breaks
  the never-wider promise. The shape has to land between those: valid,
  narrower.
- **One resolver, two answers.** The gate, `check`, dispatch, `show` and
  `change` all go through `grantResolver`. The split between "holds" and "may
  give a child" belongs there, once, rather than in each caller.
- **Revocation without touching children.** The live walk already re-reads
  dispatchers on every read; the design should ride it rather than add a
  propagation step.
- **The fallback must not widen.** `RecordedHeld` is safe today only because a
  child's record was never wider than its dispatcher at dispatch. A passed
  authority breaks that, so the fallback needs a way to tell it apart.
- **The instance copy is session-writable.** Anything that widens a child has
  to come from the root copy, following `authority change`, which already
  checks the target against the root copy for this reason.
- **Small, additive record change.** Record v1 grows only by optional members
  and new source kinds; the schema version doesn't move.
- **Familiar command surface.** The flags and refusal words should read like
  `--grant`, `--add`/`--remove` and the existing refusal reasons in
  `internal/clidoc/reasons.go`.

## Considered Options

### Decision 1: The right's name and how the record carries it

Resolved inline.

The carrier's record needs to say which authorities it may pass on, in a form
that v0.57.0 reads as valid, holding nothing and passing nothing, and that
survives a rewrite by that release byte for byte. The child's record needs to
say which of its grant entries came only through its dispatcher's right, so
that the record-alone fallback and older readers can leave those entries out
while this release holds them for as long as the dispatcher still passes them.

v0.57.0's `parseV1` reads only the members it names and ignores the rest, and
`mergeMarshaled` in `internal/workspace/authority_rewrite.go` keeps every
member the typed record doesn't own. A grant source must be `dispatch` or
`<kind>:<name>` with both halves matching the 32-character name pattern; an
entry whose sources are all unknown kinds goes to `unknown_grant` and is never
held. Dispatch ids are 36-character UUIDs, too long for a source name.

Key assumptions:

- An older build that rewrites a child's record moves a pass-on-only entry
  into `unknown_grant` for good. If it does, the child loses the authority
  even after the older build is gone; that is narrower, which the
  requirements allow.

#### Chosen: a `pass_on` member on the carrier and a `pass-on:dispatcher` source on the child

The right is called the pass-on right. The carrier's record gains an optional
top-level v1 member:

```json
"pass_on": [
  {"authority": "merge-pr", "since": "2026-12-16T21:04:00Z"}
]
```

It is added to `v1Optional` in `internal/authority/record.go` with default
`[]`, listed in R3 order with no duplicates. Its reader is lenient the way
`lenientRootShare` is: a member that isn't an array of well-formed entries, or
names an authority this build doesn't know, reads as passing nothing for that
entry, never as a malformed record. The member is never written for a
session without the right, so such a record stays byte-identical to today's.

A child given an authority that its dispatcher passes on but doesn't hold gets
an ordinary `grant` entry whose only source is `pass-on:dispatcher`. When the
dispatcher also holds the authority, the entry gets `dispatch` as today, and
no `pass-on:` source. v0.57.0 doesn't know the `pass-on` kind, so it files the
entry under `unknown_grant` and holds nothing from it, on the live walk and on
its fallback alike. This release knows the kind and holds the entry only under
the rule in Decision 2.

#### Alternatives Considered

- **A sub-member of `change`**: rejected because a right given at dispatch
  would have to create a `change` member no change made, and the
  change-in-place design keeps `change` for in-place history.
- **A carrier grant entry with a new source kind**: rejected because a session
  that holds an authority and may also pass it on would need two entries for
  one authority, which the grant's strict ordering reads as malformed.
- **Schema v2**: rejected because every older reader voids the whole record,
  real grants included, and `RewriteAuthorityRecord` and restore refuse a
  newer-version record.
- **A plain `dispatch` source on the child's entry**: rejected because
  `RecordedHeld`, in this release and in v0.57.0, would keep holding the
  authority whenever the walk can't reach the dispatcher, after the right was
  removed.

### Decision 2: How the cap and the walk count the right

Resolved inline.

`grantResolver.held(id)` answers both "what does `id` hold" and "what may a
child of `id` hold". `changerShare`, `dispatcherShare` and `levelOf` call it
too. The right has to widen only the second answer, be read from the copy the
session can't edit, be re-capped live, and never be held on a path that
can't see the dispatcher.

Key assumptions:

- Every dispatched session has a workspace-root copy, because dispatch writes
  one. When it is missing, the carrier passes nothing on.

#### Chosen: split held from childShare, read the right from the root copy, match the source to the cap

`grantResolver` gains `passable(id)`, which reads the `pass_on` member from
the root copy only (`workspace.ReadAuthorityCopy`), and caps it by the current
effective ceiling and by `held` of `id`'s own dispatchers, or by the root share
when `id` has none. `childShare(id)` returns a `DispatcherCap` whose `Held` is
`held(id)` as today and whose new `PassOn` field is `passable(id)`.
`dispatchersCap` intersects `childShare` over a child's dispatchers, both sets
independently, so a child with a handed caller and a parent link gets a passed
authority only when every dispatcher allows it.

`authority.CurrentGrant` keeps an entry's `dispatch`, root-share and role
sources against `cap.Held` as today, and keeps a `pass-on:dispatcher` source
only when the authority is in `cap.PassOn`. With a nil cap (no dispatcher) a
`pass-on:` source is never held. `authority.RecordedHeld`, the fallback, never
holds a `pass-on:` source. `held(id)` still resolves `id`'s own grant through
`resolve`, so a pass-on-only authority on the child flows into `held(child)`
and its own children can be given it by the never-wider rule, but the child's
own `passable` is empty unless a person gave it the right.

The dispatch-time cap is built the same way: `instanceCap` and `sessionCap`
fill `PassOn` from `passable`, and `authority.CapByDispatcher` accepts an
entry in `Held` or `PassOn`, rewriting the resolved entry's sources to
`pass-on:dispatcher` when the authority is only in `PassOn`. The level cap
and `MayDispatch` read the record as today; the right never touches them.

#### Alternatives Considered

- **Widen `held` in place**: rejected because `changerShare`,
  `dispatcherShare` and `levelOf` would all widen with it, and the bound on
  giving the right (what the carrier's dispatcher holds) would count the right
  itself.
- **Read `pass_on` from the instance copy, as `held` reads grants**: rejected
  because a session could write the member into its own copy and widen every
  child it starts.
- **Intersect the two copies**: rejected as a second read for no gain;
  `RewriteAuthorityRecord` writes the root copy first and repairs the instance
  copy from it, so the root copy alone is the answer.
- **Match a passed entry against `Held` or `PassOn` without checking its
  source**: rejected because the fallback and older readers then can't tell a
  passed entry from a held one.

### Decision 3: Command surface, placement and refusals

Resolved inline.

The right is given at dispatch and in place, only by a person, and removed by
a person or the carrier's direct dispatcher. The flags should parse authority
names the way `--grant` and `--add` do, and the refusals should slot into the
change-in-place order.

#### Chosen: `--pass-on` on dispatch, `--add-pass-on` and `--remove-pass-on` on change, a `person-only` refusal

- `niwa dispatch --pass-on <authority>`: repeatable, comma lists accepted,
  each value checked by `ParseAuthority` as `--grant` checks it. A value that
  isn't a named authority is a usage error, exit 2, before anything is
  written.
- `niwa authority change --add-pass-on <authority>` and
  `--remove-pass-on <authority>`: same parsing, each enough on its own to make
  a valid change.
- Caller placement reuses `callerplace.Place` (`dispatchPlace` for dispatch,
  `sessionCallerPlace` for change). A caller placed as an identified session
  asking for the right is refused with the new reason `person-only`, added to
  `internal/clidoc/reasons.go`. The order is usage, target, then the caller
  checks `caller-unplaced`, `self-change`, `not-dispatcher`, `person-only`,
  then `past-ceiling`, `past-changer`, `past-dispatcher`. At dispatch, a
  right outside the ceiling gets the existing outside-the-grant-ceiling
  refusal; one outside the dispatcher (or root share) gets `past-dispatcher`.
- Removing the right uses the removal rule a grant removal uses: a person or
  the target's direct dispatcher. Removing a right the session doesn't carry
  is "no change".
- A `change` history entry gains optional `pass_on_added` and
  `pass_on_removed` lists beside `added`, `removed` and `level`, with the
  existing `by` and `at`. The retask notice the change sends names the whole
  passable set after the change, or says it is empty.

#### Alternatives Considered

- **A suffix on `--grant` (`--grant merge-pr:pass-on`)**: rejected because it
  overloads a flag whose values are authority names, and an older niwa would
  reject the value as an unknown authority with a misleading message.
- **A role-like named bundle**: rejected because roles are the dispatcher's to
  pick, which is the opposite of person-only.
- **Reusing `not-dispatcher` or `past-changer` for a session giving the
  right**: rejected because both name a reason that isn't why the request
  failed.

### Decision 4: How show and check report it

Resolved inline.

`show` and `check` must say the session may pass an authority on and must not
show it as held. `show` today prints a live "held now" line only when the
record has a `change` member, so a child that lost a passed authority would
still read as holding it there.

#### Chosen: additive members on check, a separate line on show, a wider "held now" trigger

- The `niwa.authority.check/v1` document gains a top-level `pass_on` array,
  the live `passable` set, and each point gains `may_pass_on: true` when its
  authority is in that set. `held`, `decider` and `verdict` are unchanged. The
  text output adds one line per such point: it may pass the authority on to
  the sessions it dispatches and doesn't hold it.
- `show` prints a "May pass on:" line from `passable`, apart from the held
  list, and leaves it out when the set is empty. It prints the live "held
  now" line whenever the record has a `change` member or any grant entry with
  a `pass-on:` source.

#### Alternatives Considered

- **A new decider value for passable points**: rejected because the decider
  and verdict must be those of a session without the right.
- **Printing the stored `pass_on` member as written**: rejected because a
  right written into the instance copy alone would then show as real.

### Decision 5: Roles and the root share as later carriers

Resolved inline.

The requirements keep roles and the root share from carrying the right now and
ask the design to say whether either could later.

#### Chosen: neither now; a person-only role later, the root share never

The config validator keeps rejecting unknown keys under `[authority.roles.*]`
and `[authority.root]`, and `RootRecord` never writes `pass_on`, so a review
carries none by construction. A role could carry the right later only as a
role marked person-only, which a session's `--role` can't name; that needs
caller placement inside `authority.Resolve`, which doesn't exist today. The
root share shouldn't carry it at all, because it reaches every parentless
dispatch and every review with no person acting on each session.

#### Alternatives Considered

- **A `pass_on` key on roles now**: rejected because a session could give the
  right by naming the role.
- **A `pass_on` key on `[authority.root]`**: rejected because every review
  and every parentless dispatch would get the right.

### Decision 6: Who may bound a person's grant addition to a child of a carrier

Resolved inline.

Found in Phase 4's implicit-decision review. When a person adds `merge-pr`
in place to a child whose dispatcher carries the right but doesn't hold it,
`dispatcherShare` decides `past-dispatcher`. It reads `held` today.

#### Chosen: bound it by the dispatcher's childShare

`dispatcherShare` and `changerShare` use `childShare` (held plus passable),
so a person, or the carrier itself under the requirement that lets a carrier
add a passed authority to a running child, may add an authority the child's
dispatcher passes on. The entry is written with the `pass-on:dispatcher`
source when the dispatcher doesn't hold it. The bound on giving the right
itself stays on `held` alone.

#### Alternatives Considered

- **Keep `dispatcherShare` on `held`**: rejected because a person would then
  be refused an addition the carrier could make itself, which reads as a bug.

## Decision Outcome

The right is the pass-on right. A person gives it with `niwa dispatch
--pass-on` or `niwa authority change --add-pass-on`, and it is stored as a new
optional `pass_on` member on the carrier's record, written through
`RewriteAuthorityRecord`. Nothing that computes a held set reads that member
except one new resolver function, `passable`, which reads it from the
workspace-root copy and caps it live by the ceiling and the carrier's own
dispatchers. The resolver's dispatcher walk caps a child by the dispatcher's
held set plus its passable set, two sets kept apart in `DispatcherCap`. A child
given an authority only through the right records it with the source
`pass-on:dispatcher`, which this release holds only while a dispatcher still
passes the authority on, and which `RecordedHeld` and every older niwa leave
out.

The pieces cover each other's gaps. The separate member keeps the carrier's
own held answer untouched, so the gate, `check` and `decide` need no change for
the carrier. The source on the child is what lets the fallback and v0.57.0
fail narrow, which the separate member alone couldn't. Reading the right only
from the root copy closes the instance-copy route to widening children, and
the live re-cap means removing the right, or narrowing the ceiling or the
carrier's dispatcher, reaches every child on its next read with no write to
it. One hop falls out of the shapes: the child holds the authority through an
ordinary grant entry and has no `pass_on` member of its own, so it passes on
nothing unless a person gives it the right. `show` and `check` read
`passable` too, so what they report agrees with what dispatch accepts.

## Solution Architecture

### Overview

The feature adds one record member, one grant source kind, one resolver
function and one cap field, and threads them through the commands that already
read authority. The carrier's record says what it may pass on; the resolver
reads that from the root copy and caps it live; the dispatcher walk uses it to
cap children and nothing else; children mark what they got through it so the
paths that can't see the dispatcher leave it out.

### Components

```
niwa dispatch --pass-on ─┐                ┌─ authority check / gate (Bind)
niwa authority change    │                │      held: unchanged path
  --add-pass-on          ├─ Rewrite ──┐   │      pass_on, may_pass_on: passable
  --remove-pass-on ──────┘  Authority │   ├─ authority show: "May pass on:"
                            Record    │   │
                                      v   │
              carrier root copy: pass_on member
                                      │
                         grantResolver.passable(id)   (root copy only,
                                      │                ceiling + id's dispatchers)
                         grantResolver.childShare(id) = {Held: held(id),
                                      │                  PassOn: passable(id)}
                 ┌────────────────────┼──────────────────────┐
     dispatchersCap (walk)    callerCap (dispatch)   changerShare / dispatcherShare
                 │                    │                      │
     CurrentGrant: pass-on:   CapByDispatcher:       CheckBounds past-changer,
     dispatcher held only     accept Held ∪ PassOn,  past-dispatcher count PassOn
     against cap.PassOn       mark pass-on source
```

- **`internal/authority/record.go`**: `Record.PassOn []PassOnEntry`;
  `PassOnEntry{Authority Authority; Since time.Time}`; `pass_on` in
  `v1Optional` with default `[]`; `lenientPassOn` reads it, dropping any entry
  it can't use; `MarshalJSON` writes it only when non-empty. `knownSources`
  learns `pass-on:dispatcher` as `SourcePassOn`; `validSource` already accepts
  it.
- **`internal/authority/check.go`**: `DispatcherCap.PassOn []Authority`.
  `CapByDispatcher` accepts an entry whose authority is in `Held` or
  `PassOn`; an entry only in `PassOn` has its sources replaced by
  `SourcePassOn`. The `WiderThanDispatcherError` text is unchanged for an
  authority in neither. `HeldAuthorities` is unchanged.
- **`internal/authority/current.go`**: `CurrentGrant` keeps `SourcePassOn`
  only when `cap != nil` and the authority is in `cap.PassOn` (and inside the
  ceiling); `RecordedHeld` drops every `SourcePassOn`. An entry left with no
  kept source is not held.
- **`internal/cli/grant_resolve.go`**: new `passable(id, seen)` and
  `childShare(id, seen)`. `passable` reads the root copy only, returns
  nothing once `id`'s instance is gone (a retired carrier), and is used for a
  child's `pass-on:` source only when the child's root-copy parent link and
  its lineage entry both name `id`; `dispatchersCap` calls `childShare` instead of
  `held`; `intersectCaps` intersects `PassOn` as it does `Held`;
  `changerShare` and `dispatcherShare` build their bound from `childShare`.
  `levelOf` and the bound on giving the right read `held` only.
- **`internal/cli/dispatch_authority.go`** and **`internal/cli/dispatch.go`**:
  the `--pass-on` flag; placement through `dispatchPlace`; `person-only` for
  a non-person caller; the ceiling and dispatcher-or-root-share bounds on the
  requested right; `instanceCap` and `sessionCap` fill `PassOn`. The child's
  initial record gets `pass_on` only from `--pass-on`, never from the parent.
- **`internal/authority/change.go`** and **`internal/cli/authority_change.go`**:
  `--add-pass-on`, `--remove-pass-on`; `Delta` and `Apply` gain a pass-on
  half; a history entry gains `pass_on_added` and `pass_on_removed`;
  `CheckBounds` checks a right addition against the ceiling and the target's
  dispatcher's `held` (or the root share), and a grant addition's
  `past-changer` and `past-dispatcher` against `childShare`.
- **`internal/clidoc/reasons.go`**: `ReasonPersonOnly = "person-only"` with
  its documented meaning.
- **`internal/cli/authority_check.go`**, **`internal/cli/authority_show.go`**,
  **`internal/cli/retask_notice.go`**: the read-back described under Decision 4
  and the notice line naming the passable set.
- **`internal/authority/rootshare.go`**: unchanged; a test pins that
  `RootRecord` writes no `pass_on`.
- **`internal/authority/testdata/v0570/`**: a frozen copy of v0.57.0's record
  reader, `CurrentGrant`, `RecordedHeld` and `MarshalJSON`, beside the
  existing `v0560`, for the compatibility tests.

### Key Interfaces

Carrier record, root and instance copies alike:

```json
{
  "schema": "niwa.authority.record/v1",
  "grant": [],
  "pass_on": [{"authority": "merge-pr", "since": "2026-12-16T21:04:00Z"}]
}
```

Child record, for an authority its dispatcher passes on but doesn't hold:

```json
"grant": [{"authority": "merge-pr", "sources": ["pass-on:dispatcher"], "since": "..."}]
```

Check document additions (`niwa.authority.check/v1`, additive):

```json
{
  "pass_on": ["merge-pr"],
  "points": [{"point": "merge-pr", "held": false, "may_pass_on": true, "decider": "person", "verdict": "..."}]
}
```

Change history entry addition:

```json
{"at": "...", "by": {"kind": "person", "via": "terminal"}, "pass_on_added": ["merge-pr"]}
```

Commands:

- `niwa dispatch --pass-on merge-pr [--pass-on close-issue,cut-release]`
- `niwa authority change --session <s> --add-pass-on merge-pr`
- `niwa authority change --session <s> --remove-pass-on merge-pr`

New refusal reason: `person-only`, "a session asked to give the pass-on right,
which only a person at a terminal gives; nothing was written or launched."

### Data Flow

Giving at dispatch: the person runs `niwa dispatch --pass-on merge-pr`.
Placement says person; the requested right is checked against the ceiling and
against the dispatcher's `held` (or the root share for a parentless dispatch).
The child's first record is written with `pass_on` and no `merge-pr` grant,
through the dispatch writer for the initial record and through
`RewriteAuthorityRecord` for any later write.

Giving in place: the person runs `niwa authority change --add-pass-on`.
Inside `RewriteAuthorityRecord`'s closure, `checkTarget` runs, then the
`person-only` check, then the bounds, then `Apply` writes `pass_on` and a
history entry. The root copy is written first, then the instance copy; the
retask notice names the passable set.

The carrier dispatching a worker: `niwa dispatch --grant merge-pr` from the
carrier builds its cap with `childShare(carrier)`. `merge-pr` isn't in `Held`
but is in `PassOn`, so it is accepted and recorded with
`pass-on:dispatcher`. The post-provisioning recheck builds the same cap and
gets the same grant.

The worker's merge: the gate binds the worker and calls `grant`. The walk
reaches the carrier through `dispatchersCap`, reads `childShare(carrier)`,
and `CurrentGrant` keeps the `pass-on:dispatcher` entry because `merge-pr` is
in `cap.PassOn`. At level autonomous the merge point's decider is the session.

Taking it away: the person removes the right. The carrier's root copy loses
`merge-pr` from `pass_on`. The worker's next read builds `childShare` again,
`PassOn` no longer has `merge-pr`, and `CurrentGrant` drops the entry. No write
reaches the worker; its gate refuses the merge and `check` reports it not held.

## Implementation Approach

### Phase 1: Record member and source kind

Add `pass_on` and the `pass-on:dispatcher` source to the record package, with
the lenient reader, marshalling, `CurrentGrant`'s source rule and
`RecordedHeld`'s exclusion. Freeze v0.57.0's reader under
`internal/authority/testdata/v0570` and add compatibility tests: the carrier
record parses as valid, holding nothing; a child's pass-on entry is held by
neither the frozen `CurrentGrant` nor `RecordedHeld`; a rewrite keeps the
member's bytes. Nothing writes the member yet, so nothing user-visible
changes.

Deliverables:
- `internal/authority/record.go`, `internal/authority/current.go`
- `internal/authority/testdata/v0570/`, `internal/authority/compat_test.go`

### Phase 2: Resolver and caps

Add `passable` and `childShare` to `grantResolver`, `PassOn` to
`DispatcherCap`, and the `CapByDispatcher` and `intersectCaps` changes. Point
`dispatchersCap`, `changerShare` and `dispatcherShare` at `childShare`. Unit
tests cover the root-copy-only read (a right in the instance copy alone passes
nothing), live re-capping by ceiling and dispatcher, intersection across two
dispatchers, the fallback, and a retired carrier.

Deliverables:
- `internal/cli/grant_resolve.go`, `internal/authority/check.go`
- resolver and cap tests

### Phase 3: Giving and removing the right

The `--pass-on` dispatch flag and the `--add-pass-on` and `--remove-pass-on`
change flags; placement and the `person-only` reason; the bounds; history
entries and the notice. The writer-guard test already fails for any writer
other than `RewriteAuthorityRecord`, so the new writes are covered by it.

Deliverables:
- `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`
- `internal/authority/change.go`, `internal/cli/authority_change.go`
- `internal/clidoc/reasons.go`, `internal/cli/retask_notice.go`

### Phase 4: Read-back and the guide

`check`'s `pass_on` and `may_pass_on`, its text line, `show`'s "May pass on:"
line and the wider "held now" trigger, a test that a review `niwa watch`
stages carries none, functional tests for each acceptance criterion, and the
guide section in `docs/guides/authority-grants.md` covering who gives the
right, its bounds, one hop, what removal does, how `show` and `check` report
it, and what editing a record can and can't gain.

Deliverables:
- `internal/cli/authority_check.go`, `internal/cli/authority_show.go`
- `docs/guides/authority-grants.md`
- functional tests

## Security Considerations

This feature changes who may perform guarded actions, so its security surface
is permission scope. It downloads and runs nothing, adds no dependency, sends
nothing over a network and reads no secret; the record gains authority names
and timestamps, stored and printed where the record already is.

**What a session could try, and what stops it.**

- *Writing the right into its own instance copy.* `passable` reads the
  workspace-root copy only. A right present in the instance copy alone, or
  wider there, passes nothing on, and `show` and `check` report the root
  copy's answer.
- *Forging a passed entry in a child's record.* A `pass-on:dispatcher` source
  holds only while a live dispatcher of the child has the authority in its
  passable set. With no dispatcher, on the record-alone fallback and on any
  older release, it holds nothing.
- *Giving the right, or laundering it through a child.* Every request for the
  right is placed through `callerplace.Place`; an identified session is
  refused with `person-only`, an unplaced caller with `caller-unplaced`. A
  child's record never inherits `pass_on`, so the right reaches one hop.
- *Keeping children armed after the carrier is gone.* `passable` returns
  nothing once the carrier's instance is gone, even if its root copy remains,
  so its children read as not holding a passed authority.
- *Claiming a carrier as parent.* When deciding a `pass-on:` source, the
  resolver reads the child's parent link from the child's root copy and
  requires the lineage entry to agree, as the walk already cross-checks them.
- *Spoofing a person.* Placement is the same check `niwa mode set` and
  `niwa authority change` rely on; this feature adds no new way past it.

**Residual risk.** A session runs as the operator, and neither the root copies
under `.niwa-lineage-authority/` nor the lineage store is on the documented
agent write deny list. A session that edits the carrier's root copy, or edits
lineage and root-copy parent links together, can still widen children. That is
the same exposure the record already has for grants, and the record stays
advisory; the guide states it in the section on what the record does and
doesn't guarantee, and this feature claims nothing stronger. Removing the
right doesn't recall an action a child already queued or a check it already
passed. Adding the root-copy directory and the lineage store to the agent
write deny list would close the first gap and is left to separate work,
because it changes sandbox configuration outside this feature.

## Consequences

### Positive

- The carrier's own held answer goes through the same code as today, so the
  gate, `check`, `decide`, `niwa list --json` and the authority block need no
  change to keep refusing the carrier.
- Revocation reaches every child on its next read without a write to any
  child, because it rides the walk that already re-reads dispatchers.
- A session that edits its own instance copy gains nothing for its children,
  and a child that forges a `pass-on:dispatcher` entry holds nothing unless a
  real dispatcher passes the authority on.
- Sessions without the right have byte-identical records and identical
  answers.

### Negative

- On a host that also runs v0.57.0, a worker's passed authority doesn't work
  under the older binary: it reads the entry as unknown and holds nothing.
- If v0.57.0 rewrites a worker's record, the passed entry moves to
  `unknown_grant` and stays there, so the worker loses the authority for good
  even under this release.
- `held` and `childShare` are two functions callers must pick between, and
  picking `held` where a child is being capped silently loses the feature.
- The right is only as safe as the root copy, which a session running as the
  operator can still edit; nothing in this feature changes that.
- A coordinator whose workers must merge still has to run at level
  autonomous, since a child's level is capped by its dispatcher's.

### Mitigations

- The guide says that passed authorities need this release or later on every
  binary that reads the worker's record, and that an older rewrite drops them.
- Resolver tests pin which of `held` and `childShare` each caller uses, and a
  table test runs every caller of the resolver against a carrier with the
  right and no grant.
- The guide states the root-copy exposure the way it already states the
  record's advisory nature, and the security section below says what remains
  open.
- The guide names the level requirement next to the example of dispatching
  a coordinator with the right.
