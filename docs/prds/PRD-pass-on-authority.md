---
schema: prd/v1
status: Done
problem: |
  A dispatch never gives a child more than its dispatcher holds, so a
  coordinating session that only starts and watches work must hold a named
  authority such as merge-pr before any worker it dispatches can be given it.
  The operator who wants the workers to merge has to let the coordinator merge
  too. The requirements for changing a running session's authority in place
  left passing on an authority without holding it as later work.
goals: |
  A person gives a session the right to pass named authorities on to the
  sessions it dispatches, at dispatch or in place, without the session holding
  them. Its children hold what it passes on; it holds none of it. Only a person
  gives the right, it reaches one hop, it stays inside the ceiling, taking it
  away takes the authority from the children that got it through the right, and
  no older niwa or existing reader counts it as held.
absorbed:
  - docs/briefs/BRIEF-pass-on-authority.md
---

# PRD: Passing on an authority without holding it

## Status

Done

Absorbed [BRIEF-pass-on-authority](docs/briefs/BRIEF-pass-on-authority.md); carried in Absorbed Brief.

## Absorbed Brief

A dispatch never gives a child more than its dispatcher holds, so a
coordinator that only starts and watches work has to hold `merge-pr` before
its workers can be given it, and can then merge too. The operator has no way
to say "this session may hand merging down but may not merge".

The outcome wanted: a person gives a coordinator the right to pass a named
authority on to the work it starts, at dispatch or in place, without the
coordinator holding it. Its workers merge; it can't. Only a person gives the
right, it reaches one hop, it stays inside the ceiling, taking it away takes
the authority from the workers that got it through the right, and nothing that
reads a record today, an older niwa included, counts it as held.

Five journeys frame it: the operator dispatching a coordinator that can hand
merging down; the operator giving the right to a coordinator already running;
the operator taking it away and seeing the workers lose it; a session trying
to widen the right, by passing it further or giving it to a child, and being
refused; and a reviewer or an older niwa reading the record and seeing nothing
held. The boundary holds out parentless dispatch, giving a running session a
caller key, a session giving the right (apart from the parentless launch
exception in R6), passing on the level, roles and the
root share carrying the right, and changes to the workflow skills.

## Problem Statement

`niwa dispatch` caps every child by its dispatcher: a `--grant` or `--role`
that asks for a named authority the dispatcher doesn't hold is refused as wider
than the dispatcher, and the cap is applied again every time the child's held
set is read, against what each dispatcher above it holds at that moment. The
rule keeps a chain of sessions from widening as it goes, and it stays.

It also ties two things together that the operator wants apart. A coordinator
starts workers, watches what they push and hands the result to its reviewer; it
merges nothing itself. If the operator wants its workers to merge their own pull
requests, the coordinator has to hold `merge-pr`, given at dispatch or added
later with `niwa authority change`. Either way the coordinator can then merge as
well. The narrowest safe set-up for a coordinator is wider than its job, and the
gap shows up every time an operator runs one.

The requirements for changing a running session's authority in place
(`docs/prds/PRD-authority-change-in-place.md`) left this out on purpose: a
changer gives only what it holds, and a right to hand an authority on without
holding it was recorded as later work. The owner has accepted that right with
four limits already settled: only a person gives it, it covers named
authorities only, it is good for one hop, and it stays inside the workspace
ceiling.

## Goals

- The operator can give a coordinator the right to pass `merge-pr` (or any
  named authority) on to the sessions it dispatches, at dispatch or on the
  running session, while the coordinator's own merges stay refused.
- Everything that reads a session's authority tells the truth: a person
  reading the coordinator sees that it may pass the authority on and doesn't
  hold it, and a gate asking whether it may act gets no.
- The right never grows past what a person meant: no session can give it, it
  doesn't travel past the first child, it never leaves the ceiling, and taking
  it away takes the authority from the children that got it through the right.
- Nothing that exists today counts the right as held: not an older niwa, not a
  gate, not `niwa authority check`, and not a session that edits its own copy
  of its record.

## User Stories

- **Dispatching a coordinator that can hand merging down.** As the operator
  starting a coordinator for a batch of issues, I want to give it the right to
  pass on `merge-pr` without holding it, so that the workers it dispatches with
  `--grant merge-pr` merge their own pull requests while the coordinator's own
  merge is refused.
- **Giving the right to a coordinator already running.** As the operator who
  notices that a running coordinator's workers stop at every merge, I want to
  give it the right in place with `niwa authority change`, so that its next
  dispatch with `--grant merge-pr` is accepted without retiring it, and it
  still can't merge.
- **Taking the right away.** As the operator deciding a batch's workers should
  go back to asking before they merge, I want to take the right away from the
  coordinator, so that every worker that got `merge-pr` through it reads as not
  holding it on its next check, without my finding and changing each worker.
- **A session trying to widen the right.** As a coordinator holding the right,
  I expect to be refused when I ask for a worker that may itself pass
  `merge-pr` on, or try to give the right to a session I dispatched, so that
  the right stays one hop and stays a person's to give. As a session never
  given the right, I expect `--grant merge-pr` to be refused as wider than my
  dispatcher, as it is today.
- **A reviewer reading what a session may do.** As a reviewer, or an older
  niwa on the same host, reading the coordinator's record, I want the right
  shown apart from what the session holds, so that nothing reads it as held,
  and a review session `niwa watch` stages carries no such right.

## Requirements

"The right" below means the right to pass a named authority on without holding
it. "Holds" keeps its meaning from `docs/prds/PRD-authority-grants.md`: the
named authorities a session's live grant contains, after the ceiling and every
dispatcher above it have capped it. The design names the right and its flags;
these requirements fix its behaviour.

### Functional

**What the right is**

- **R1. A right apart from holding.** A dispatched session can carry the right
  for one or more named authorities. The right is never a grant: a session
  with the right for an authority and no grant of it doesn't hold it, and every
  gate, `niwa authority check`, `niwa authority decide`, `niwa list --json` and
  the agent's authority block give that authority the same held answer,
  decider and verdict as for a session without the right. The only difference
  any reader shows is the added statement R19 and R20 call for.
- **R2. Named authorities only.** The right covers named authorities (such as
  `merge-pr`, `close-issue`, `cut-release`), checked as `--grant` checks them.
  It never covers the level, tool servers or anything else a dispatch caps. A
  request for the right naming something that isn't a named authority is a
  usage error, exit 2, with nothing written or launched.
- **R3. Holding and the right together.** A session may hold an authority and
  carry the right for it at once; the right then adds nothing a child can get.
  A person may give both on one dispatch or one change.

**Who gives it, and where**

- **R4. At dispatch, by a person.** `niwa dispatch` accepts a request for the
  right for named authorities when the caller is placed as a person at a
  terminal, as `niwa mode set` and `niwa authority change` place callers.
- **R5. In place, by a person.** `niwa authority change` can add and remove the
  right on a running dispatched session when the caller is placed as a person.
  Adding or removing only the right is a valid change on its own.
- **R6. Only a person gives it.** A request for the right from a caller placed
  as an identified session is refused, at dispatch and in place, with the new
  refusal reason `person-only`. This covers a session asking for a child that may pass an authority
  on, and a session adding the right to a child it dispatched. A caller placed
  as an unidentified agent or undecided is refused with `caller-unplaced`, as
  for any other change. Nothing is written and no session is launched or
  retasked. One exception, set by parentless dispatch: a session launching a
  parentless session with `niwa dispatch --no-parent` may give it the right
  for an authority the launcher holds or may itself pass on.
- **R7. No session gives it to itself.** A session naming itself in
  `niwa authority change` to add the right is refused with `self-change`, as for
  any other change.
- **R7a. Which refusal wins.** When a request fails more than one check, the
  first in this order is reported: usage, target, caller (`caller-unplaced`,
  `self-change`, `not-dispatcher`, then `person-only`), ceiling
  (`past-ceiling`), changer (`past-changer`), the carrier's dispatcher
  (`past-dispatcher`). This is the order of R12 of the change-in-place PRD with
  `person-only` added after the other caller checks, so a session adding the
  right to itself is refused with `self-change`.
- **R8. Taking it away.** Removing the right is allowed for the same callers who
  may change the session's authority today (a person, or the session's direct
  dispatcher), since a removal narrows. Removing a right the session doesn't
  carry changes nothing, as removing an authority it doesn't hold does today.

**Bounds**

- **R9. The ceiling.** The right may be given only for an authority inside the
  effective grant ceiling, resolved as a dispatch resolves it at the time the
  right is given. In place, a request past it is refused with `past-ceiling`;
  at dispatch it gets the existing outside-the-grant-ceiling refusal. Both
  name the ceiling and its source.
- **R10. The session's own dispatcher.** When the session that would carry the
  right has a dispatcher, the right may be given only for an authority that
  dispatcher holds at the time, as the never-wider check reads it; otherwise
  it is refused with `past-dispatcher`. The exception is a parentless launch
  (R6): there the right may be given for an authority the launcher holds or
  may pass on. A session with no dispatcher (one a
  person dispatched from a terminal) is bounded by the ceiling and, when the
  workspace declares a root share (the `[authority.root]` grant that caps
  sessions with no parent), by that share too: an authority outside it is
  refused with `past-dispatcher`.
- **R11. Read live, like a grant.** When the right is read (at a child's
  dispatch and on every read of a child's held set), it is capped again by the
  current ceiling and by what the carrier's own dispatchers hold then, the way
  a grant is. A right the ceiling no longer allows passes nothing on.

**What the right lets a session do**

- **R12. Dispatching a child that holds it.** A session carrying the right for
  an authority may dispatch a child with `--grant` or `--role` naming that
  authority. The never-wider check accepts it, the child's record holds it,
  and the child's gate and `niwa authority check` report it held, subject to
  the child's level as today.
- **R13. Adding it to a running child.** A session carrying the right may add
  that authority to a direct child with `niwa authority change`, inside the
  existing bounds: the `past-changer` check counts an authority the changer
  carries the right for as one it may give.
- **R14. One hop.** The right never passes on, except that a launcher may
  give it to a parentless session at launch (R6). A child that got an authority
  through the right holds it as any child holds an authority, and nothing
  more: it has no right of its own unless a person gives it one. What that
  child may then give its own children is decided by the existing never-wider
  rule against what it holds.
- **R15. Without the right, as today.** A session that neither holds an
  authority nor carries the right for it is refused as wider than its
  dispatcher when it asks for a child with that authority, with today's
  refusal text.

**Taking it away reaches the children**

- **R16. Removal takes the authority from children.** Once the right for an
  authority is removed from a session (or capped away under R11), every child
  that held the authority only through that right reads as not holding it on
  its next read: its gate refuses the guarded action and `niwa authority check
  --point <authority>` reports it not held. A child that holds the authority
  through some other path its dispatcher allows keeps it.
- **R17. Fail narrow when lineage can't be read.** Whenever a child's held set
  is computed from its own record without its dispatchers' records (a missing
  or malformed lineage entry, or a dispatcher record missing or malformed at
  both copies), an authority it got through a dispatcher's right is not held
  on that path.
- **R18. No recall and no notice to children.** Removing the right doesn't
  recall an action a child already queued, as R25 of the change-in-place PRD
  says for removals, and doesn't retask the children it affects. The carrier
  is retasked as for any other change.
- **R18a. Retiring the carrier.** When the carrier is retired or its records
  are removed, its children read as R17 says: an authority they got through
  its right is no longer held.

**Reading it back**

- **R19. `niwa authority show`.** For a session carrying the right, `show`
  lists the authorities it may pass on apart from the authorities it holds,
  and an authority it may pass on but doesn't hold is never shown as held. A
  change that added or removed the right appears in the change history with
  who and when.
- **R20. `niwa authority check`.** For a point whose authority the session
  carries the right for, `check` reports the point not held and, in its
  `--json` output and its text, says the session may pass that authority on.
  The held answer and the gate's verdict are those of a session without the
  right.
- **R21. Resume notice.** A change that adds or removes the right ends with the
  retask notice a change already sends. The notice names the full set of
  authorities the session may pass on after the change, and says so when that
  set is empty.

**Where the right can come from**

- **R22. No role and no root share.** In this feature the right comes only from
  a person at dispatch or in place. A role definition and the workspace root
  share can't carry it. The design says whether either can later and what it
  would take.
- **R23. Reviews carry none.** A review session `niwa watch` stages carries no
  right, and `niwa authority show` on it lists none.

**The record**

- **R24. Every write through the one helper.** Every write of the right to
  either copy of the authority record goes through `RewriteAuthorityRecord`,
  and the existing test that fails when any other code writes the record
  covers it.
- **R25. An older niwa reads nothing.** The latest niwa release before this
  feature, reading the record of a session that carries the right and holds
  nothing, reads it as valid (never malformed), holding no authority, and
  passing nothing on. A child that got an authority through the right reads as
  holding no more on that release than on this one. Rewriting the record with
  that release keeps the right's data byte for byte. "That release" is the
  latest niwa release tagged before this feature merges (v0.57.0 when this was
  written).
- **R26. No existing reader counts it as held.** The right is carried in a form
  that no reader in this release, other than the code that implements R11 to
  R17, treats as part of the grant: the gate, `niwa authority check`,
  `decide`, `show`'s held list, `niwa list --json` and the agent's authority
  block all leave it out of what is held.
- **R27. The instance copy can't widen it.** The right is honoured only as the
  copy of the record at the workspace root carries it. A right present in the
  instance copy alone, or wider there than at the root, passes nothing on. The
  design says how each reader of the right gets the root copy's answer, and
  what remains open when the root copy itself is edited.

### Non-functional

- **R28. Enforcement doesn't change.** The record stays advisory, as R28 of the
  authority-grants PRD states. This feature changes what the record says and
  who may give what, not what stops a session that ignores it.
- **R29. Nothing changes for sessions without the right.** A session never
  given the right has a record byte-identical to today's, and every reader
  answers exactly as it does today.
- **R30. Local and offline.** Giving, removing and reading the right reads and
  writes only local files and opens no network connection.
- **R31. The guide.** `docs/guides/authority-grants.md` describes the right:
  who gives it, its bounds, one hop, what removal does, how `show` and `check`
  report it, and what a session editing its records can and can't gain.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose grant ceiling allows
`merge-pr`, `close-issue` and `cut-release` and whose level ceiling is
`autonomous`, unless it says otherwise. "The coordinator" is a session a person
dispatched at level `autonomous` with no grant and the right for `merge-pr`.
"Refused with `<word>`" means the command exits non-zero and `--json` prints a
`niwa.refusal/v1` document with that `reason`. "Unchanged" means `niwa authority
show --json` prints the same document as before the attempt, byte for byte, and
no session was launched or retasked.

Giving the right:

- [ ] **At dispatch (R1, R4, R19, R20).** For the coordinator, `niwa authority
  show` lists `merge-pr` as an authority it may pass on and not as held;
  `niwa authority check --point merge-pr` reports it not held and says it may
  pass `merge-pr` on; and a merge attempted through the coordinator's gate is
  refused.
- [ ] **Every reader says not held (R1, R26).** For the coordinator, `niwa
  authority decide merge-pr`, `niwa list --json` and the authority block
  delivered to its agent report `merge-pr` as they do for a session with no
  grant and no right.
- [ ] **Holding and the right together (R3).** A person dispatches a session
  with `--grant merge-pr` and the right for `merge-pr`; `show` lists
  `merge-pr` both as held and as an authority it may pass on, and `check
  --point merge-pr` reports it held.
- [ ] **Not a named authority (R2).** A request for the right naming
  `autonomous` or an unknown word is a usage error, exit 2, with nothing
  launched or changed.
- [ ] **In place (R5, R19, R20, R21).** A person dispatches a session with no
  grant and no right, then adds the right for `merge-pr` with `niwa authority
  change`. The session is retasked with a notice naming `merge-pr` as an
  authority it may pass on; `show` and `check --point merge-pr` report it as
  the previous criterion does; `show` lists the change with `person` as who.

Using it:

- [ ] **The child holds it (R12).** From the coordinator, `niwa dispatch
  --grant merge-pr` is accepted. In the child, `niwa authority check --point
  merge-pr` reports it held and the child's merge of a test pull request goes
  through its gate. The same holds for a child dispatched with `--role` naming
  a role whose authorities are `merge-pr` only. A child dispatched at `strict`
  holds `merge-pr`, and its gate routes the merge to a person, as for any
  `strict` session.
- [ ] **Adding it to a running child (R13).** The coordinator dispatches a
  child with no grant, then adds `merge-pr` to it with `niwa authority change`.
  The change is accepted and the child's `check --point merge-pr` reports it
  held. Adding `close-issue`, which the coordinator neither holds nor may pass
  on, is refused with `past-changer`.
- [ ] **One hop (R6, R14).** The coordinator asks for a child that may itself
  pass `merge-pr` on without holding it: refused with `person-only`, and no
  child is launched.
- [ ] **The child's own children (R14).** The child from "The child holds it"
  dispatches a grandchild with `--grant merge-pr`; it is accepted under the
  existing rule because the child holds `merge-pr`. `show` on the child lists
  no authority it may pass on.

Refusals:

- [ ] **A session can't give it (R6).** The coordinator dispatches a child with
  no grant, then runs `niwa authority change` adding the right for `merge-pr`
  to that child: refused with `person-only`; the child is unchanged.
- [ ] **A session can't give it to itself (R7).** From inside the coordinator,
  `niwa authority change` naming the coordinator and adding the right for
  `close-issue` is refused with `self-change`; unchanged.
- [ ] **Without the right, as today (R15).** A person dispatches a session with
  no grant and no right; from it, `niwa dispatch --grant merge-pr` is refused
  as wider than the dispatcher with today's refusal text.
- [ ] **Outside the ceiling (R9).** In a workspace whose grant ceiling is
  `merge-pr` only, a person asks for the right for `cut-release`, once at
  dispatch and once in place. The dispatch gets the outside-the-grant-ceiling
  refusal and the change is refused with `past-ceiling`; both name the
  ceiling `merge-pr` and its source, and nothing is launched or changed.
- [ ] **Unplaced caller (R6).** From a shell with agent variables set and no
  caller key, adding the right for `merge-pr` to any session is refused with
  `caller-unplaced`; unchanged.
- [ ] **Root share bounds a carrier with no dispatcher (R10).** In a workspace
  whose root share holds `close-issue` only, a person dispatching a session
  from a terminal with the right for `merge-pr` is refused with
  `past-dispatcher`, and no session is launched.
- [ ] **Past the carrier's dispatcher (R10).** A person dispatches session A
  with no grant; A dispatches session B. A person then adds the right for
  `merge-pr` to B: refused with `past-dispatcher`; B unchanged.

Taking it away:

- [ ] **Removal reaches the child (R8, R16).** With the child from "The child
  holds it" running, a person removes the right for `merge-pr` from the
  coordinator. The child's next `niwa authority check --point merge-pr`
  reports it not held, and its next merge is refused by its gate. The child
  was not retasked. The coordinator was retasked with a notice saying it may
  pass nothing on, and `show` on it lists the removal with `person` as who.
  Removing the right again changes nothing and retasks nobody.
- [ ] **The dispatcher removes it (R8).** Session A, dispatched by a person
  and holding `close-issue`, dispatches B; a person gives B the right for
  `close-issue`. A then removes the right from B with `niwa authority change`;
  it is accepted and B's `show` lists no authority it may pass on.
- [ ] **Another path keeps it (R16).** A person dispatches a coordinator that
  holds `merge-pr` and carries the right for it; its child holds `merge-pr`.
  Removing the right leaves the child's `check --point merge-pr` reporting it
  held.
- [ ] **The ceiling takes it away too (R11).** With the child from "The child
  holds it", the workspace grant ceiling is narrowed to exclude `merge-pr`;
  the coordinator's `check` no longer says it may pass `merge-pr` on, and the
  child's `check` reports it not held.
- [ ] **The carrier's dispatcher takes it away (R11).** Session A holds
  `merge-pr` and dispatches B; a person gives B the right for `merge-pr`; B
  dispatches C with `--grant merge-pr`. A person removes `merge-pr` from A.
  B's `check` no longer says it may pass `merge-pr` on, and C's `check`
  reports it not held.
- [ ] **Fail narrow (R17, R18a).** With the child from "The child holds it",
  deleting the coordinator's record at both copies (as retiring it does)
  makes the child's `check --point merge-pr` report it not held; so does
  replacing both copies with a malformed document.

Records and readers:

- [ ] **Older niwa reads nothing (R25).** The latest niwa release before this
  feature, reading the coordinator's record, reports it valid, holding no
  authority, with no grant of `merge-pr`; reading the child's record reports
  it holding no more than this release does. Rewriting the coordinator's
  record with that release leaves the right's data byte for byte.
- [ ] **One writer (R24).** The writer guard test passes, and a test writing
  the right through any path other than `RewriteAuthorityRecord` fails it.
- [ ] **The instance copy can't widen it (R27).** In a session with no right,
  adding the right for `merge-pr` to its instance copy of the record only, then
  running `niwa dispatch --grant merge-pr` from it, is refused as wider than
  the dispatcher; and a child already holding `merge-pr` through a right the
  root copy doesn't carry reads it as not held.
- [ ] **Reviews carry none (R23).** A review session `niwa watch` stages lists
  no authority it may pass on in `niwa authority show`.
- [ ] **No role carries it (R22).** A role definition naming the right is
  refused by the config validator, and no `--role` gives a session the right.
- [ ] **Offline and the guide (R30, R31).** Giving, removing and reading the
  right succeed with networking disabled; `docs/guides/authority-grants.md`
  has a section covering who gives the right, its bounds, one hop, removal,
  how `show` and `check` report it, and the instance-copy and root-copy
  limits.
- [ ] **Unchanged sessions (R29).** For a session dispatched with `--grant
  merge-pr` and never given the right, the record's bytes and the output of
  `show`, `check`, `decide` and `niwa list --json` match what the release
  named in R25 writes and prints.

## Out of Scope

- **Parentless dispatch.** How a session started with `niwa dispatch
  --no-parent` is bounded belongs to that feature. There, this right counts
  toward what the launcher may give at launch, an authority given from it
  stays when the right is removed, and the launcher may give the right itself
  to the parentless session (the exception in R6).
- **Giving a running session a caller key.** A session started without one
  still can't dispatch with authority from the workspace root; this right
  doesn't fix that.
- **A session giving the right.** Only a person gives it (R6), apart from a
  launcher giving it to a parentless session at launch, which parentless
  dispatch owns. Letting a coordinator delegate it to a child would make it
  more than one hop.
- **Passing on the level.** A child's level stays capped by its dispatcher's, so
  a child that should merge needs a coordinator at `autonomous`.
- **Roles and the root share carrying the right.** Not in this feature (R22);
  the design says whether either can later.
- **Workflow skill changes.** The skills that dispatch workers keep dispatching
  as they do; no shirabe change is part of this work.
- **Recalling queued actions.** As R18 says, removal stops the next read, not
  an action already under way; that is the existing removal rule and gets no
  new test here.
- **Protecting the root copy of the record.** This feature reads the right from
  the root copy (R27) and doesn't add new protection for that copy.

## Known Limitations

- **The root copy is still writable.** A dispatched session runs as the
  operator and can edit files at the workspace root, including the root copy
  of its record. The right resists edits to the instance copy only; the guide
  says so, as it already says the record isn't tamper-proof.
- **The coordinator needs `autonomous`.** A child merges only at a level whose
  decider for `merge-pr` is the session, and its level is capped by its
  dispatcher's. A coordinator at `strict` can pass `merge-pr` on, but its
  children will still route each merge to a person.
- **Children aren't told.** Removing the right changes a child's answer on its
  next read without a retask; the child finds out when a guarded action is
  refused.

## Decisions and Trade-offs

- **One hop means the right doesn't travel, not that the authority stops.** A
  child that got `merge-pr` holds it like any other holder, so the existing
  never-wider rule lets it give `merge-pr` to its own children. The
  alternative, marking passed authorities as not passable, would add a second
  kind of holding that every reader would have to learn. The owner's limit is
  met by refusing a child that may itself pass the authority on (R6, R14).
- **Bounded by the carrier's dispatcher as well as the ceiling (R10).** The
  live walk caps a grandchild by every dispatcher above it, so a right its
  carrier's dispatcher can't back would pass on an authority no reader then
  honours. Refusing it up front matches R11 of the change-in-place PRD.
- **Read from the root copy (R27).** The session can edit its instance copy;
  `niwa authority change` already reads parent links from the root copy for
  that reason. Reading the right from the instance copy would let a session
  give itself the right with one file edit, which is wider than anything a
  forged grant reaches today.
- **A session carrying the right may add the authority to a running child
  (R13).** Otherwise a coordinator whose worker is already running would have
  to retire it to give it `merge-pr`, the cost the in-place change was built to
  remove. The right already lets it give the same authority at dispatch.
- **No role and no root share for now (R22).** A dispatcher session can pass
  `--role`, so a role carrying the right would let a session give it, and the
  root share would hand it to every review and every dispatch run from no
  session. Both break "only a person gives it" unless the design adds a guard.
- **No notice to affected children (R18).** Finding and retasking every child
  at removal time would make removal depend on reaching sessions that may be
  busy or gone; the live read already gives the narrowing effect.
