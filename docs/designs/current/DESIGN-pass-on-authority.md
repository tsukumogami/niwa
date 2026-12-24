---
schema: design/v1
status: Current
problem: |
  niwa caps every dispatched child by what its dispatcher holds, at dispatch
  and again on every read of the child's held set, and that one cap is the only
  path by which a child can get a named authority. A coordinator that should
  let its workers merge therefore has to hold merge-pr itself. Giving a
  session the right to pass a named authority on without holding it means
  splitting "what this session holds" from "what its children may hold" in the
  record, in the dispatch cap and in the live lineage walk, without any reader
  that exists today, an older niwa included, counting the new right as held.
decision: |
  The pass-on right is stored as a new optional pass_on member on the
  carrier's authority record, given by a person with niwa dispatch --pass-on
  or niwa authority change --add-pass-on and written through
  RewriteAuthorityRecord. A new resolver function reads it from the
  workspace-root copy only and caps it live by the ceiling and the carrier's
  dispatchers; the dispatcher walk caps a child by what the dispatcher holds
  plus what it may pass on, while the carrier's own held set is untouched. A
  session below the carrier records a passed authority with the source
  pass-on:dispatcher or pass-on:lineage, which this release holds only while
  the walk confirms it and which the fallback and older releases never hold.
  A session asking for the right is refused with person-only.
rationale: |
  A separate member leaves every held answer, the gate's included, on today's
  code path, and v0.60.0 ignores it and keeps its bytes. Marking passed
  entries with sources older readers don't know is what makes the
  record-alone fallback and mixed-version hosts fail narrow at every level,
  which a member on the carrier alone can't. Reading the right from the root
  copy closes the instance-copy route to widening children, and riding the
  existing live walk makes removal reach every child with no write to it.
  Alternatives that put the right in grant, in change, or in a new schema
  version were weaker on older-reader safety or muddled existing members.
upstream: docs/prds/PRD-pass-on-authority.md
decision_provenance: inline-resolved
---

# DESIGN: Passing on an authority without holding it

## Status

Current

The older-niwa guarantee below was built, but it is no longer required
before general availability: niwa builds forward, and the pass-on PRD no
longer carries it. The passages on older readers record why the code is
shaped as it is.

## Context and Problem Statement

A session's authority lives in its authority record, which niwa writes in two
copies: the instance copy at `<instance>/.niwa/authority.json`, which the
gate, `niwa authority check` and `niwa authority show` read for the session
itself, and the workspace-root copy at
`.niwa-lineage-authority/<dispatch-id>.json`, which `RewriteAuthorityRecord`
reads under its lock and writes first. The record's `grant` member lists the
named authorities the session was given, each with its sources (`dispatch`,
`root-share:<origin>`, `role:<name>`).

What a session holds is never read from its record alone.
`authcheck.GrantResolver` in `internal/authcheck/grant.go` walks the lineage
store up through each dispatcher, reads the dispatcher's record, resolves its held set the same way,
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
to pass on. That raises four technical problems, each tied to the PRD's
requirements by number.

**Where the right lives and who can't see it.** The record must carry the
right so that no existing reader counts it as held (R1, R26): the gate,
`check`, `decide`, `niwa list --json` and the authority block keep answering
for a carrier of `merge-pr` exactly as for a session without it, and only
`show` and `check` add a statement (R19, R20). Every write goes through
`RewriteAuthorityRecord` (R24).

**How the walk counts it.** The resolver must widen what a child of the
carrier may hold, at dispatch and on every read, without widening what the
carrier holds or what the carrier's own bounds read (R11 to R13). It must read
the right from the workspace-root copy, because the instance copy is one the
session can edit (R27). Removing the right, or the ceiling or the carrier's
dispatcher dropping it, must reach every child on its next read with no write
to the child, and every path that computes a held set without the carrier
(missing lineage, an unreadable dispatcher, a retired carrier) must leave a
passed authority out (R16 to R18a). The authority itself may travel further
under the never-wider rule, but the right does not (R14).

**Who gives it.** Only a caller placed as a person gives it, at dispatch and in
place, and only for named authorities inside the ceiling and inside what the
carrier's own dispatcher holds, or the root share for a carrier with none (R2
to R10). A session asking is refused with a new reason, `person-only`, placed
after the existing caller checks (R6, R7a).

**Where it can't come from.** Not from a role or the root share, and never on a
review `niwa watch` stages (R22, R23). The record stays advisory (R28).

## Decision Drivers

- **No existing reader may count the right as held.** `CurrentGrant`,
  `RecordedHeld`, `HeldAuthorities`, the gate's binding and v0.60.0's frozen
  copies of them must all leave it out. This rules out anything that puts the
  right into `grant` with a known source.
- **Older niwa on the same host fails narrow.** A record shape v0.60.0 reads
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
that v0.60.0 reads as valid, holding nothing and passing nothing, and that
survives a rewrite by that release byte for byte. The child's record needs to
say which of its grant entries came only through its dispatcher's right, so
that the record-alone fallback and older readers can leave those entries out
while this release holds them for as long as the dispatcher still passes them.

v0.60.0's `parseV1` reads only the members it names and ignores the rest, and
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

#### Chosen: a `pass_on` member on the carrier and `pass-on:` sources below it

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
an ordinary `grant` entry whose only source is `pass-on:dispatcher`. A session
further down, given an authority its dispatcher holds only through such an
entry, gets the source `pass-on:lineage`. When the dispatcher holds the
authority outright, the entry gets `dispatch` as today, and no `pass-on:`
source. v0.60.0 doesn't know the `pass-on` kind, so it files either entry
under `unknown_grant` and holds nothing from it, on the live walk and on its
fallback alike. This release knows the kind and holds the entry only under
the rules in Decision 2.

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
  `RecordedHeld`, in this release and in v0.60.0, would keep holding the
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

#### Chosen: split held from childShare, read the right from the root copy, mark every passed entry

`grantResolver` gains `passable(id)`, which reads the `pass_on` member from
the root copy only (`workspace.ReadAuthorityCopy`), and caps it by the current
effective ceiling and by `held` of `id`'s own dispatchers, or by the root share
when `id` has none. It returns nothing on any read error, a malformed member,
or once `id`'s instance is gone. `childShare(id)` returns a `DispatcherCap`
with three sets: `Held`, what `id` holds as today; `PassOn`, `passable(id)`,
including an authority `id` also holds; and `Derived`, the part of `Held` that
`id` holds only through a `pass-on:` source of its own. `PassOn` was first
built as `passable(id)` minus `Held`, which took a child's passed entry away
as soon as its carrier came to hold the authority itself.

A child can have more than one dispatcher (its parent link and a handed or
keyed caller). `dispatchersCap` combines their shares by what each allows,
not set by set: an authority is allowed when every dispatcher has it in
`Held` or `PassOn`; it goes in the combined `Held` when every dispatcher holds
it, and in the combined `PassOn` when any dispatcher may pass it on; it goes in
the combined `Derived` when any dispatcher holds it only as `Derived`. So
dispatcher A holding `merge-pr` and dispatcher B passing it on together allow
it, as a passed authority.

Two source names mark what a child got through a right, so that every path
that can't see the carrier leaves it out:

- `pass-on:dispatcher`, for an authority the child's dispatchers allow only
  through `PassOn`. `CurrentGrant` keeps it only when the authority is in
  `cap.PassOn`.
- `pass-on:lineage`, for an authority the dispatchers hold only as `Derived`:
  a grandchild, or further, of a carrier. `CurrentGrant` keeps it against
  `cap.Held`, like `dispatch`, so it reads live through each level.

`CurrentGrant` keeps `dispatch`, root-share and role sources against
`cap.Held` as today. With a nil cap a `pass-on:` source is never held, and
`authority.RecordedHeld`, the fallback, never holds one. v0.60.0 knows neither
name and holds neither. So removing the right reaches a grandchild on the live
walk (its dispatcher stops holding the authority) and on the fallback (its
entry is marked) alike. The child's own `passable` is empty unless a person
gave it the right, so the right itself stays one hop.

The dispatch-time cap is built the same way: `instanceCap` and `sessionCap`
fill `PassOn` and `Derived` from `childShare`, and
`authority.CapByDispatcher` accepts an entry in `Held` or `PassOn`, setting
its sources to `pass-on:dispatcher` when it is only in `PassOn` and to
`pass-on:lineage` when it is in `Derived`. The level cap and `MayDispatch`
read the record as today; the right never touches them.

`held` keeps its meaning. `levelOf` and the bound on giving the right (the
carrier's dispatcher's holding, R10) read `held` only; Decision 6 moves the
two grant-addition bounds, deliberately, to `childShare`.

#### Alternatives Considered

- **Widen `held` in place**: rejected because every caller of `held` would
  widen with it, `levelOf` and the bound on giving the right included, and the
  bound on giving the right would then count the right itself. Decision 6
  widens two callers on purpose; widening `held` would widen all of them
  without anyone choosing.
- **Read `pass_on` from the instance copy, as `held` reads grants**: rejected
  because a session could write the member into its own copy and widen every
  child it starts.
- **Intersect the two copies**: rejected as a second read for no gain;
  `RewriteAuthorityRecord` writes the root copy first and repairs the instance
  copy from it, so the root copy alone is the answer.
- **Intersect `Held` and `PassOn` set by set across dispatchers**: rejected
  because it refuses an authority one dispatcher holds and the other passes
  on, though both allow it.
- **Mark only the carrier's direct children**: rejected because a grandchild
  given the authority under the never-wider rule would get a plain `dispatch`
  source, which `RecordedHeld` and v0.60.0 keep after the right is removed.
- **Refuse giving a passed authority onward**: rejected because the
  requirements let the child give what it holds under the never-wider rule.

### Decision 3: Command surface, placement and refusals

Resolved inline.

The right is given at dispatch and in place, only by a person, and removed by
a person or the carrier's direct dispatcher. Parentless dispatch later adds
one giver: a launcher may give a parentless session, at launch, the right for
an authority it holds or may itself pass on. The flags should parse authority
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
- A person may give `--grant merge-pr` and `--pass-on merge-pr` on one
  dispatch, or `--add` and `--add-pass-on` in one change. The grant is
  checked by the never-wider rule against what the dispatcher may give a
  child, the right by its own bounds, and each refusal names the one that
  failed.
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
root share shouldn't carry it at all, because it reaches every dispatch
run from no session and every review with no person acting on each session.

#### Alternatives Considered

- **A `pass_on` key on roles now**: rejected because a session could give the
  right by naming the role.
- **A `pass_on` key on `[authority.root]`**: rejected because every review
  and every dispatch run from no session would get the right.

### Decision 6: Who may bound a person's grant addition to a child of a carrier

Resolved inline.

When a person adds `merge-pr`
in place to a child whose dispatcher carries the right but doesn't hold it,
`dispatcherShare` decides `past-dispatcher`. It reads `held` today.

#### Chosen: bound grant additions by childShare, the right by held

`changeBounds` builds two bounds for `authority.CheckBounds`. For a grant
addition, `changerShare` and `dispatcherShare` read `childShare`, so a person,
or the carrier itself (R13), may add an authority the child's dispatcher
passes on; the entry gets `pass-on:dispatcher` or `pass-on:lineage` the way a
dispatch would mark it. For an addition of the right, a new field on
`ChangeBounds`, `RightDispatcher`, reads `held` of the target's dispatcher (or
the root share for a target with none), so the right never bounds itself.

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
held set plus its passable set, kept apart in `DispatcherCap`. A child given
an authority only through the right records it with the source
`pass-on:dispatcher`, held only while a dispatcher still passes the authority
on; anyone further down given it under the never-wider rule records
`pass-on:lineage`, held only while its dispatcher holds it. `RecordedHeld` and
every older niwa hold neither.

The pieces cover each other's gaps. The separate member keeps the carrier's
own held answer untouched, so the gate, `check` and `decide` need no change for
the carrier. The sources below the carrier are what let the fallback and
v0.60.0 fail narrow at every level, which the separate member alone
couldn't. Reading the right only
from the root copy closes the instance-copy route to widening children, and
the live re-cap means removing the right, or narrowing the ceiling or the
carrier's dispatcher, reaches every child on its next read with no write to
it. One hop falls out of the shapes: the child holds the authority through an
ordinary grant entry and has no `pass_on` member of its own, so it passes on
nothing unless a person gives it the right. `show` and `check` read
`passable` too, so what they report agrees with what dispatch accepts.

## Solution Architecture

### Overview

The feature adds one record member, two grant source names, two resolver
functions and two cap fields, and threads them through the commands that
already read authority. The carrier's record says what it may pass on; the
resolver reads that from the root copy and caps it live; the dispatcher walk
uses it to cap children and nothing else; every session below the carrier
marks what it got through the right, so the paths that can't see the carrier
leave it out.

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
                         grantResolver.childShare(id) = {Held, PassOn, Derived}
                                      │
                 ┌────────────────────┼──────────────────────┐
     dispatchersCap (walk)    callerCap (dispatch)   changerShare / dispatcherShare
                 │                    │                      │
     CurrentGrant:            CapByDispatcher:       CheckBounds: grants against
     pass-on:dispatcher       accept Held or PassOn, childShare, the right
       vs cap.PassOn          mark pass-on:dispatcher against RightDispatcher
     pass-on:lineage          or pass-on:lineage      (held only)
       vs cap.Held
```

- **`internal/authority/record.go`**: `Record.PassOn []PassOnEntry`;
  `PassOnEntry{Authority Authority; Since time.Time}`; `pass_on` in
  `v1Optional` with default `[]`; `lenientPassOn` reads it, dropping any entry
  it can't use; `MarshalJSON` writes it only when non-empty. `knownSources`
  learns `SourcePassOnDispatcher` (`pass-on:dispatcher`) and
  `SourcePassOnLineage` (`pass-on:lineage`); `validSource` already accepts
  both.
- **`internal/authority/check.go`**: `DispatcherCap` gains `PassOn` and
  `Derived`, both `[]Authority`. `CapByDispatcher` accepts an entry whose
  authority is in `Held` or `PassOn`, and sets its sources to
  `SourcePassOnDispatcher` when it is only in `PassOn`, or to
  `SourcePassOnLineage` when it is in `Derived`. The
  `WiderThanDispatcherError` text is unchanged for an authority in neither.
  `HeldAuthorities` is unchanged.
- **`internal/authority/current.go`**: `CurrentGrant` keeps
  `SourcePassOnDispatcher` only when `cap != nil` and the authority is in
  `cap.PassOn`, and `SourcePassOnLineage` only when `cap != nil` and it is in
  `cap.Held`, both inside the ceiling. `RecordedHeld` drops both. An entry
  left with no kept source is not held. A helper, `DerivedAuthorities`, names
  the authorities a resolved grant holds only through `pass-on:` sources.
- **`internal/authcheck/grant.go`**: new `Passable(id, seen)` and
  `ChildShare(id, seen)`. `Passable` reads the root copy only, returns nothing
  on a read error, a malformed member, or once `id`'s instance is gone (a
  retired carrier), and is used for a child's `pass-on:` source only when the
  child's root-copy parent link and its lineage entry both name `id`.
  `ChildShare` returns `Held` (as the method `Held` does today), `PassOn` (`Passable`,
  whether or not `id` holds it) and `Derived` (`DerivedAuthorities` of the
  resolved grant).
  `DispatchersCap` calls `ChildShare` instead of `Held`, and `intersectCaps`
  combines shares by what each dispatcher allows (Decision 2).
  `ChangerShare` and `DispatcherShare` build grant-addition bounds from
  `ChildShare`; `levelOf` and the new right bound read `Held`.
- **`internal/cli/dispatch_authority.go`** and **`internal/cli/dispatch.go`**:
  the `--pass-on` flag; placement through `dispatchPlace`; `person-only` for
  a non-person caller; the ceiling and dispatcher-or-root-share bounds on the
  requested right. Every check runs before anything is written.
  `instanceCap` and `sessionCap` fill `PassOn` and `Derived`. The child's
  records are first written as today, without `pass_on`, by the dispatch
  writers; when `--pass-on` was given, dispatch then adds the member through
  `RewriteAuthorityRecord` before the worker launches, so every write of the
  right goes through that helper. A failed rewrite refuses the dispatch and
  launches nothing.
- **`internal/authority/change.go`** and **`internal/cli/authority_change.go`**:
  `--add-pass-on`, `--remove-pass-on`; `Delta` and `Apply` gain a pass-on
  half; a history entry gains `pass_on_added` and `pass_on_removed`;
  `ChangeBounds` gains `RightDispatcher`, and `CheckBounds` checks a right
  addition against the ceiling and `RightDispatcher`, and a grant addition's
  `past-changer` and `past-dispatcher` against `childShare`.
- **`internal/clidoc/reasons.go`**: `ReasonPersonOnly = "person-only"` with
  its documented meaning.
- **`internal/cli/authority_check.go`**, **`internal/cli/authority_show.go`**,
  **`internal/cli/retask_notice.go`**: the read-back described under Decision 4
  and the notice line naming the passable set.
- **`internal/authority/rootshare.go`**: unchanged; a test pins that
  `RootRecord` writes no `pass_on`.
- **`internal/authority/testdata/v0600/`**: a frozen copy of v0.60.0's record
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

A child's entry for an authority its dispatcher passes on but doesn't hold,
and a grandchild's entry for the same authority given onward:

```json
"grant": [{"authority": "merge-pr", "sources": ["pass-on:dispatcher"], "since": "..."}]
"grant": [{"authority": "merge-pr", "sources": ["pass-on:lineage"], "since": "..."}]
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
against the dispatcher's `held` (or the root share for a dispatch run from
no session).
Only then are the child's records written, and `pass_on` is added to them
through `RewriteAuthorityRecord` before launch.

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

The worker giving it onward: the worker holds `merge-pr` only through its
`pass-on:dispatcher` entry, so `childShare(worker)` has it in `Held` and in
`Derived`. A grandchild dispatched with `--grant merge-pr` gets
`pass-on:lineage`, held while the worker holds `merge-pr`.

Taking it away: the person removes the right. The carrier's root copy loses
`merge-pr` from `pass_on`. The worker's next read builds `childShare` again,
`PassOn` no longer has `merge-pr`, and `CurrentGrant` drops the entry; the
grandchild's next read finds the worker no longer holding it and drops its
`pass-on:lineage` entry. No write reaches either; if either read can't reach
its dispatchers, the fallback holds neither entry.

## Implementation Approach

The order follows what each phase needs to compile and what each leaves
true. Types and the older-reader tests come first, because every later phase
depends on the record shape staying safe for v0.60.0. The resolver comes
next, so that read-back has a live answer to print. Read-back lands before
any command can give the right, so no build ever lets a person give a right
that `show` and `check` can't report.

### Phase 1: Record member, sources and cap fields

Add `pass_on`, both `pass-on:` sources, `DispatcherCap.PassOn` and
`DispatcherCap.Derived`, the lenient reader, marshalling, `CurrentGrant`'s
source rules, `RecordedHeld`'s exclusion and `DerivedAuthorities`. Freeze
v0.60.0's reader under `internal/authority/testdata/v0600` and add
compatibility tests: the carrier record parses as valid, holding nothing; a
`pass-on:dispatcher` or `pass-on:lineage` entry is held by neither the frozen
`CurrentGrant` nor `RecordedHeld`; a rewrite keeps the member's bytes. Nothing
writes the member yet, so nothing user-visible changes.

Deliverables:
- `internal/authority/record.go`, `internal/authority/current.go`,
  `internal/authority/check.go` (cap fields and `CapByDispatcher`)
- `internal/authority/testdata/v0600/`, `internal/authority/compat_test.go`

### Phase 2: Resolver

Add `passable` and `childShare` to `grantResolver`, the combining rule in
`intersectCaps`, and point `dispatchersCap`, `changerShare` and
`dispatcherShare` at `childShare`. Unit tests cover the root-copy-only read (a
right in the instance copy alone passes nothing), live re-capping by ceiling
and dispatcher, one dispatcher holding and another passing, a three-level
chain on the live walk and on the fallback, an unreadable root copy, and a
retired carrier. A table test runs each resolver caller against a carrier with
the right and no grant and pins whether it reads `held` or `childShare`.

Deliverables:
- `internal/authcheck/grant.go`
- resolver tests

### Phase 3: Read-back

`check`'s `pass_on` and `may_pass_on`, its text line, `show`'s "May pass on:"
line and the wider "held now" trigger, and a test that a review `niwa watch`
stages carries none. Tests write `pass_on` directly into root copies through
`RewriteAuthorityRecord`, since no command gives it yet.

Deliverables:
- `internal/cli/authority_check.go`, `internal/cli/authority_show.go`

### Phase 4: Giving and removing the right

The `--pass-on` dispatch flag and the `--add-pass-on` and `--remove-pass-on`
change flags; placement and the `person-only` reason; the bounds, including
`RightDispatcher`; history entries and the notice; functional tests for each
acceptance criterion. The writer-guard test already fails for any writer
other than `RewriteAuthorityRecord`, so the new writes are covered by it.

Deliverables:
- `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`
- `internal/authority/change.go`, `internal/cli/authority_change.go`
- `internal/clidoc/reasons.go`, `internal/cli/retask_notice.go`
- functional tests

### Phase 5: The guide

The section in `docs/guides/authority-grants.md`: who gives the right, its
bounds, one hop, what removal does at each level, how `show` and `check`
report it, the level a coordinator needs, mixed-version hosts, and what a
session editing its records can and can't gain.

Deliverables:
- `docs/guides/authority-grants.md`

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
- *Forging a passed entry.* A `pass-on:dispatcher` source holds only while a
  live dispatcher of the session has the authority in its passable set, and a
  `pass-on:lineage` source only while a live dispatcher holds it. With no
  dispatcher, on the record-alone fallback and on any older release, neither
  holds anything.
- *Carrying the authority past the walk.* An authority given onward from a
  passed one is marked `pass-on:lineage` at every level, so removing the right
  reaches grandchildren on the live walk and on the fallback alike.
- *Giving the right, or laundering it through a child.* Every request for the
  right is placed through `callerplace.Place`; an identified session is
  refused with `person-only`, an unplaced caller with `caller-unplaced`. A
  child's record never inherits `pass_on`, so the right reaches one hop. All
  these checks run before dispatch writes anything. Parentless dispatch later
  adds a line of parentless successors at launch and leaves the child refusal
  to whatever the simplest build gives; see the peer-dispatch PRD's R16a.
- *Keeping children armed after the carrier is gone.* `passable` returns
  nothing once the carrier's instance is gone, even if its root copy remains,
  and nothing when the root copy can't be read or its member can't be parsed.
  A carrier whose instance is restored reads as its root copy says, which
  includes any removal made meanwhile.
- *Claiming a carrier as parent.* When deciding a `pass-on:` source, the
  resolver reads the session's parent link from its root copy and requires
  the lineage entry to agree.
- *Spoofing a person.* Placement is the same check `niwa mode set` and
  `niwa authority change` rely on. This feature makes it matter more: it is
  now the only thing standing between a session and an authority nobody in
  its chain holds. It adds no new way past it.

**Audit.** A worker's grant entry names its source, so `show`, `check --json`
and any record of the worker's grant say an authority was passed rather than
held by its dispatcher. The gate's own decision output is unchanged.

**Residual risk, escalated.** A session runs as the operator, and neither the
root copies under `.niwa-lineage-authority/` nor the lineage store is on the
documented agent write deny list. A session that edits a carrier's root copy
can widen that carrier's children; one that edits its own root-copy parent
link and lineage entry together can attach itself to a carrier and get what
the carrier passes on. Grants already carry the first exposure; the second is
new in kind, because a carrier is a more useful parent to claim than an
ordinary session. The record stays advisory and this feature claims nothing
stronger. Closing both needs the root-copy directory and the lineage store on
the agent write deny list, which changes sandbox configuration outside this
feature; the guide says so in plain terms next to the right, and the PR that
ships this design names it as the follow-up the owner has to schedule.
Removing the right doesn't recall an action a child already queued or a check
it already passed.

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

- On a host that also runs v0.60.0, a worker's passed authority doesn't work
  under the older binary: it reads the entry as unknown and holds nothing.
- If v0.60.0 rewrites a worker's record, the passed entry moves to
  `unknown_grant` and stays there, so the worker loses the authority for good
  even under this release.
- `held` and `childShare` are two functions callers must pick between, and
  picking `held` where a child is being capped silently loses the feature.
- Two source names and a third cap set make the record and the walk harder
  to read than one source would.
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
  record's advisory nature, and Security Considerations says what remains
  open.
- The guide names the level requirement next to the example of dispatching
  a coordinator with the right.
