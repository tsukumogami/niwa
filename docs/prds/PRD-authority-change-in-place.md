---
schema: prd/v1
status: Done
problem: |
  A dispatched session's named authorities and level are resolved once, at
  launch, and the authority-grants requirements hold that record fixed for
  the session's life. A person or coordinator who learns mid-run that a worker
  needs one more authority, one fewer, or a different level has to retire it
  and dispatch a replacement, which loses the session's context and id, and
  nothing records why a session holds what it holds beyond what dispatch
  resolved.
goals: |
  A person at a terminal, or the session that dispatched a worker, adds or
  removes named authorities and moves the level on that running session
  without replacing it. The session is retasked and told on resume what it
  now holds, its next guarded action follows the new authority, and every
  change is recorded with who made it and when, readable later and kept
  across instance destruction and resume. No change goes past the workspace
  ceiling or the changer's own authority, and no session changes its own.
absorbed:
  - docs/briefs/BRIEF-authority-change-in-place.md
---

# PRD: Changing a running session's authority in place

## Status

Done

Absorbed [BRIEF-authority-change-in-place](docs/briefs/BRIEF-authority-change-in-place.md); carried in Absorbed Brief.

## Absorbed Brief

A dispatched session keeps the named authorities and level it launched with
until it ends. When it turns out mid-run to need one more authority, one
fewer, or a different level, the only fix today is to retire it and dispatch
a replacement that starts over without its context or its session id.

The outcome wanted: a person, or the worker's dispatcher, changes a running
worker's grants or level, and the worker carries on as the same session,
told on resume what it now holds. Each change is attributed and readable
later, none passes the workspace ceiling or the changer's own authority, and
no session changes its own.

Five journeys frame it: the operator widening a worker from a terminal; a
coordinator adjusting a child it dispatched; the operator narrowing a worker
or moving its level, knowing an action already queued isn't recalled; a
reviewer tracing how a session came to hold what it holds; and someone
refused a change that isn't theirs to make, leaving the session untouched.
The boundary holds out passing on an authority the changer doesn't hold,
keying a running session, a coordinator re-reading its authority mid-step,
a parentless session's launcher, stronger enforcement, and the permission
mode, which already has its own after-launch change.

## Problem Statement

`niwa dispatch` resolves two things about a session's authority at launch: a
level (`autonomous`, `supervised` or `strict`) that decides who settles its
decision points, and a grant of named authorities (`merge-pr`, `close-issue`,
`cut-release`) that names the guarded actions it may take. Both go into the
session's authority record, and requirement R18 of
`docs/prds/PRD-authority-grants.md` holds that record fixed for the session's
life: "A wider grant means a new dispatch." That PRD also lists changing a
grant while its session runs as out of scope.

The people affected are the operator running a workspace and the coordinating
sessions that dispatch workers. Both regularly learn something after launch. A
worker started with `merge-pr` finds the issue its pull request fixed should
be closed and holds no `close-issue`. A session that was asking a person
before every merge has earned the trust to settle merges itself, or the
reverse. A session that no longer needs `merge-pr` should lose it before it
uses it.

Each of those costs a whole session today. The worker has to be retired and
replaced; the replacement starts without the conversation and partial work
the first one built up, under a new session id that nothing else knows.
Taking an authority away is no cheaper than adding one, so it tends not to
happen. And because the record only ever shows what dispatch resolved, a
reader has no way to see how a session came to hold what it holds.

What a gate sees already moves after launch for some sources: a role resolves
against the config as it stands, and the ceiling and the dispatcher's current
grant are re-applied on every read. Only a grant named on the dispatch command
and the level are frozen. Lifting that is the change; the safety model around
it (the ceiling, never wider than the dispatcher, anything unreadable holds
nothing) stays as it is.

## Goals

- The operator, or a coordinating session over a worker it dispatched, adds
  or removes a named authority, or moves the level, on a running session, and
  the session carries on with the same id and conversation.
- The session learns what it now holds the next time it resumes, without
  anyone writing that message by hand, and its next guarded action follows the
  new authority.
- A later reader sees each change: what changed, who made it and when, beside
  what dispatch originally resolved. That history survives the instance being
  destroyed and the session being resumed.
- The rules people rely on still hold: no change goes past the workspace
  ceiling or past what the changer holds, a coordinator reaches only the
  sessions it dispatched, and no session changes its own authority.

## User Stories

- **Widening from a terminal.** As the operator, when a worker that holds
  only `merge-pr` is refused closing the issue its pull request fixed, I want
  to add `close-issue` to that session from my terminal, so that the worker
  resumes told it holds both and the close goes through under the same
  session id.
- **A coordinator adjusting its child.** As a coordinating session that
  dispatched a worker with `merge-pr`, I want to add `close-issue`, which I
  hold, to that worker, so that I don't have to retire and re-dispatch it; and
  I expect to be refused when I ask to give it `cut-release`, which I don't
  hold, or to change a session another coordinator started.
- **Narrowing or moving the level.** As the operator, when a worker should no
  longer merge or should go back to asking a person, I want to remove
  `merge-pr` or move its level toward `strict`, so that its next merge is
  refused or routed to a person, knowing that an action it already queued
  isn't recalled.
- **Tracing how a session got its authority.** As a reviewer or a successor
  coordinator reading a session later, I want to see the authority dispatch
  gave it and every change since, with who and when, so that I can account
  for what it was allowed to do, even after its instance was destroyed and
  the session resumed.
- **Being refused cleanly.** As anyone asking for a change that isn't mine to
  make (a session changing itself, a coordinator reaching past what it holds
  or into a session it didn't dispatch, a request past the ceiling), I want a
  refusal that names the reason and leaves the session exactly as it was, so
  that a failed attempt never half-applies or wakes the session.

## Requirements

Levels are ordered from narrowest to widest: `strict`, `supervised`,
`autonomous`. "Wider" and "narrower" below use that order.

### Functional

**What changes, and the rule it replaces**

- **R1. A running session's authority can change.** A dispatched session's
  named grant and its level may change after launch. One invocation of a niwa
  command (the change command from here on; the design names it) may add one
  or more named authorities, remove one or more, set the level, or any
  combination. It applies all of it or none of it: when any part is refused,
  nothing is applied.
- **R2. This replaces the fixed-for-life rule.** This PRD supersedes
  requirement R18 of `docs/prds/PRD-authority-grants.md` ("The record is fixed
  for the session's life") and that PRD's out-of-scope entry "Changing a grant
  while its session runs". The rest of R18 still holds: a later `niwa apply`,
  a change to the workspace or machine config, and a dispatch of a different
  session leave the record as it was, and the record is still removed with
  its instance by rollback, reap, destroy and `niwa reset`. The change command
  (R1) and the restore in R18 of this PRD are the only writers of a record
  after launch.
- **R3. The target.** The change command acts on one dispatched session,
  selected by its session id the way `niwa mode set --session` selects one. A
  target with no authority record, a record that can't be read or is
  malformed, or a record in a later schema version (which this niwa reads as
  holding nothing) is refused with reason `target-unusable`.
- **R4. Names and values.** Authorities and the level are checked with the
  same names, trimming and case rules as `niwa dispatch --grant` and
  `--level` (R11 and R14 of the authority-grants PRD). An unknown authority or
  level, an empty entry, or a request that names the same authority both to
  add and to remove is a usage error.
- **R5. A change that changes nothing.** When every requested addition is
  already held, every requested removal is already not held, and any
  requested level equals the current one, the command exits 0, says nothing
  changed, writes nothing, records no history entry and doesn't retask the
  session. Its plain output says `no change`. When any part would change
  something, the whole request is applied and recorded as one change, listing
  only what actually changed. The no-op test runs after the target and caller
  checks (R3, R6 to R8a) and before the bounds: a part that changes nothing
  is never refused under R9 to R11.

**Who may change it**

The caller is placed the way `niwa mode set` places it today, into one of
four outcomes: a person (a controlling terminal, no caller key, no agent
variable or agent ancestor), an identified session (a caller key that names a
session), an unidentified agent (agent variables or an agent ancestor but no
usable caller key), or undecided (no terminal and nothing else to go on).

- **R6. A person.** A caller placed as a person may change any dispatched
  session in the workspace, inside the bounds of R9 and R11.
- **R7. The dispatcher.** A caller placed as an identified session may change
  a target only when the target's record names that session's dispatch as its
  parent: a child it dispatched itself, not a grandchild and not a session
  another dispatcher started. Any other target is refused with reason
  `not-dispatcher`. It may change its child only inside the bounds of R9, R10
  and R11.
- **R8. No session changes its own authority.** A caller identified as the
  target session itself is refused with reason `self-change`, for widening
  and narrowing alike. A caller placed as an unidentified agent or undecided
  is refused with reason `caller-unplaced`, since it can't show it is a person
  or the target's dispatcher.
- **R8a. A parentless session's launcher has no say.** When a session started
  the target without a parent (`relation: "parentless"`, which the parentless
  dispatch design records), the session that launched it is not its
  dispatcher for R7 or R11. The launcher is refused with reason
  `not-dispatcher`. A person may still change the target, and may add an
  authority its launcher doesn't hold, inside R9 and, where one applies, the
  root share. No session can start another this way until the parentless
  dispatch build lands, so this rule lands with that build, on top of this
  feature's rewrite helper; this build adds no check for it.

**Bounds every change stays inside**

- **R9. The workspace ceiling.** Every authority added must be in the
  effective grant ceiling as it resolves at the time of the change, and a
  level set must be no wider than the level ceiling as it resolves then, each
  resolved as a dispatch resolves it (R13 and R14 of the authority-grants
  PRD). A request past
  either is refused with reason `past-ceiling`.
- **R10. What the changer holds.** A dispatcher (R7) may add only authorities
  it holds at the time of the change, read the way the never-wider check reads
  a dispatcher's grant, and may set the level no wider than its own. A request
  past that is refused with reason `past-changer`. Removing an authority or
  narrowing the level is never refused under this rule.
- **R11. What the target's dispatcher holds.** Whoever makes the change, an
  authority added must be one the target's direct dispatcher holds at the time
  of the change (its grant as the never-wider check reads it, which is itself
  already capped by that dispatcher's own dispatcher), and a level set must be
  no wider than that dispatcher's level. Otherwise niwa would write a grant it
  then doesn't honour. A request past that is refused with reason
  `past-dispatcher`. A target with no dispatcher is bounded only by R9 and,
  where one applies, the root share, as a dispatch run from no session is.
- **R12. Refusals leave nothing.** A refusal under R3, R7, R8, R8a, R9, R10,
  R11, R16 or R17a, and a usage error under R4 or R19, exits non-zero, writes
  nothing to either copy of the record, adds no history entry and doesn't
  retask the session. All of it is decided before anything is written. With
  `--json` a refusal prints a `niwa.refusal/v1` document whose `reason` is the
  word its requirement names (`target-unusable`, `caller-unplaced`,
  `self-change`, `not-dispatcher`, `past-ceiling`, `past-changer`,
  `past-dispatcher`, `concurrency`) and whose `detail` names each offending
  authority or the level, and the ceiling's source or the dispatcher's
  session id where one applies. A refusal exits 1. A usage error exits 2
  and, under `--json`, prints a refusal whose reason is `usage`, as niwa's
  other session commands do (`docs/guides/program-results.md`). When a
  request fails more than one check, the first in this order is reported:
  usage (R4, R19), target (R3), caller (R8, R8a, R7), ceiling (R9), changer
  (R10), target's dispatcher (R11). So a dispatcher changing its own child
  past what it holds is refused with `past-changer`, never
  `past-dispatcher`.

**What the change does**

- **R13. It takes effect on the next read.** Once the command exits, every
  reader of the session's authority (`niwa authority check`, `show`,
  `decide`, `niwa list --json`, the gate, and the never-wider check when the
  session dispatches a child) answers from the new grant and level on its next
  call. A level change moves the decider each decision point resolves to, as
  R2 of the authority-grants PRD maps level to decider. A guarded call whose
  gate already read the record before the change was written is not affected.
- **R14. A removal holds against every source.** An authority removed is not
  held afterwards whatever source granted it: `--grant` at dispatch, a role
  in the record, or an earlier change. A later edit to a role's definition in
  the config doesn't bring it back to this session. Other authorities a role
  granted stay held, and the resume message (R20) still names the roles the
  session holds.
- **R15. An older niwa reads less, never more.** The niwa release before this
  feature, reading a changed record, reads it as valid (never malformed) and
  as holding no authority the new niwa doesn't, at the same level. It may
  hold less: an authority added by a change may read as not held there.
- **R16. Every write keeps what it doesn't own.** Every rewrite of the record
  goes through the authority-record rewrite helper the peer dispatch design
  specifies, built in this feature, which holds a lock across both copies, refuses a record in a
  later schema version, and keeps every member it doesn't own byte for byte,
  so no other feature's fields are lost. Two changes to one session at once
  are serialized: the second waits for the first and then applies to the
  record the first left, so neither is lost. Only when the lock can't be
  taken within 5 seconds is the waiting change refused with reason
  `concurrency`.

**The record of changes**

- **R17. Each change is recorded.** A successful change appends one entry to
  the session's history, kept with the authority record, holding: when (UTC,
  RFC 3339 to the second, as `2026-12-15T18:00:00Z`); who (`person`, or the
  dispatcher's session id and dispatch id); how the caller was placed (the
  same `via` value `niwa mode set` records: a terminal, or a caller key); each
  authority added; each removed; the level before and after when it moved;
  and the reason when one was given (R19). An entry is never rewritten. What
  dispatch originally resolved stays readable beside the history.
- **R17a. The history is bounded.** The history keeps the 32 most recent
  changes. When a 33rd is added the oldest is dropped and a count of dropped
  entries, kept beside the history, goes up by one, so a reader can tell the
  history was trimmed. A record holding 32 entries, each with a 200-character
  reason, stays under the 65,536-byte limit the record reader enforces; a
  change that would take the record past that limit is refused with reason
  `target-unusable` rather than written.
- **R18. It survives destruction and resume.** After a changed session's
  instance is destroyed, `niwa resume` of that session restores its current
  authority, the retained history and the dropped count from the
  workspace-root copy, so `niwa authority show` reports the same grant, level
  and history as before the destroy. `niwa reset` of a dispatched instance
  restores it the same way. A restore writes the root copy's content as it
  is and never adds to it. A root copy that can't be read or is malformed
  restores nothing, which leaves the session with no record (R23 of the
  authority-grants PRD: it holds no authority), never a default.
- **R19. An optional reason.** A change may carry a reason of one line, at
  most 200 characters, recorded as given in the history entry. Nothing reads
  it to decide anything. A reason with a line break or any other control
  character, or over 200 characters, is a usage error.
- **R19a. Reading the history.** `niwa authority show` lists the history after
  the current authority, oldest first, one line per change naming when, who,
  and what changed, and says how many entries were dropped when any were.
  `--json` carries the history as a list in the same order, and the dropped
  count, in members the design names, added to `niwa.authority.record/v1`
  under its additive rule. A record with no changes prints no history in
  plain output.

**Telling the session**

- **R20. The change ends with a retask.** After the record is written, the
  command retasks the session. Its resume message names the session's roles,
  the named authorities it now holds, its level, and each change since the
  last notice the session received: what it added, removed or moved, and who
  made it. A session told it lost an authority is told that its next attempt
  at the action will be refused.
- **R21. A busy session loses nothing.** When the session is mid-turn (retask
  would refuse it as busy), the change still stands and takes effect at its
  next guarded call (R13), and the notice of R20 is kept pending. The next
  resume of the session, by whichever command, delivers it. Several changes
  made while it stays busy reach it as one notice in the form R20 gives,
  listing each of them in order.
- **R22. The retask's outcome is reported, not rolled back.** The command
  exits 0 whenever the change was recorded. Its plain output says `notice
  delivered` or `notice pending:` followed by the reason retask gave (busy, held for a person, the session has ended, or any other retask
  refusal word). `--json` carries that as a notice state of `delivered` or
  `pending` with the retask's reason word, or `none` when the request
  changed nothing and no retask ran. A pending notice stays pending
  until a resume delivers it. Which changes are still pending is kept with
  the record, so it survives destroy and resume like the history (R18) and
  the resume that restores the record delivers it; a delivered notice is
  never delivered again.
- **R23. A model switched since launch doesn't block it.** A session whose
  model was changed after launch is retasked like any other.
- **R24. Retask keeps no caller check of its own.** The caller check is the
  change command's (R6 to R8a), made before anything is written. `niwa
  retask` used directly keeps working as it does today, without a caller
  check, and gains no way to change authority. The one thing it adds is
  delivering a pending notice (R22), which marks those changes delivered in
  the record; it changes no authority.

**What removal doesn't do**

- **R25. Removal doesn't recall a queued action.** Taking an authority away
  stops the session's next guarded call. It doesn't cancel anything the
  session started before the change, such as an auto-merge already enabled or
  a release workflow already dispatched. The command's plain output for a
  change that removes an authority carries a line containing `doesn't cancel
  an action the session already started`.

**What `niwa authority check` reports** (tsukumogami/niwa#1046)

- **R25a. Since when.** `niwa authority check --json` carries, for each
  authority the session holds, the time it last came to hold it, and the
  time its level last changed. The time is the latest history entry that
  added the authority or moved the level; with no such entry it is the
  session's dispatch time, from its launch record. A caller can then record
  since when a session holds an authority, not when it happened to read it.
  A session nobody changed reports its dispatch time for both, and its
  plain output is unchanged.
- **R25b. A fixed deny in the gate table.** For each point it answers,
  `check` reads the workspace's effective `[gate]` operations table, base
  and overlay together as the gate reads them, and lists under the point
  each gate operation that needs that authority with the gate's answer for
  it. An operation the table maps to a fixed `deny` is reported refused,
  with the table entry as its source and the reason in the gate's own
  words (`<operation> is mapped to deny`). The point as a whole is
  reported refused only when every one of its operations is mapped to a
  fixed deny; when only some are, the point keeps its decider and the
  denied operations are listed as refused under it. `check` only reads the
  gate table; the gate's decisions don't change.

**Documentation**

- **R26. The guide.** `docs/guides/authority-grants.md` gains a section on
  changing a running session's authority that states: who may change it and
  the bounds (R6 to R11); that the session is retasked to learn of a change
  and what happens when it is busy or the retask is refused; where the
  history is and how to read it; that removal doesn't recall a queued action;
  and that retask itself doesn't check its caller. Its section on `niwa
  authority check` says what the since-when times mean (R25a) and that a
  point is refused only when the gate table denies every operation under
  it, with a partly denied point keeping its decider and listing the
  denied operations (R25b). Its statements that the
  record is never rewritten, and that the level isn't re-resolved after
  dispatch, are corrected to name the change command and the restore as the
  exceptions.

### Non-functional

- **R27. Enforcement doesn't change.** The record stays advisory, as R28 of
  the authority-grants PRD states. This feature changes what the record says
  and who may change it, not what stops a session that ignores it.
- **R28. Local and offline.** The change command reads and writes only local
  files and starts no process other than the retask's own; it opens no
  network connection.
- **R29. Every agent.** The change, the history and the restore work for
  every agent `niwa dispatch` launches (Claude Code and Codex today). The
  notice is delivered by retask; for an agent retask refuses, the notice is
  pending as R22 says.
- **R30. Nothing changes for sessions nobody changes.** A session whose
  authority is never changed has a record byte-identical to today's, and every
  reader answers exactly as it does today.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose ceiling allows `merge-pr`,
`close-issue` and `cut-release` and whose level ceiling is `autonomous`,
unless it says otherwise. "Refused with `<word>`" means the command exits
non-zero and `--json` prints a `niwa.refusal/v1` document with that
`reason`. "Unchanged" means `niwa authority show --json` prints the same
document as before the attempt, byte for byte, and the session's
session-state ledger has no new retask entry. A busy session is a test
session whose job listing reports it busy until the test releases it.

Widening, narrowing and the level:

- [ ] **Widen from a terminal (R1, R6, R13, R20).** A session dispatched with
  `--grant merge-pr --level strict` is refused closing a test issue, naming `close-issue`.
  From a terminal the operator adds `close-issue`. The session is retasked
  with a resume message naming both authorities; `niwa authority check
  --point close-issue` reports it held; the same close goes through; the
  session id is unchanged.
- [ ] **Raise and lower the level (R13).** The operator moves that session
  from `strict` to `autonomous`: the resume message names `autonomous`, and
  `check --point merge-pr` names `session` as the decider instead of
  `person`. Moving it to `supervised` makes the check name `dispatcher`, and
  moving it back to `strict` makes it name `person` again.
- [ ] **Remove, and see the history (R14, R17, R19a, R20, R25).** The operator
  removes `merge-pr`. The resume message says the next merge will be refused;
  the command's output carries the line that a queued action isn't recalled;
  the session's next merge is refused; and `show` lists that session's five
  changes (the widen, three level moves, the removal) oldest first after what
  dispatch resolved. In `--json` each entry carries
  an RFC 3339 UTC time, `person` as who, the placement's `via`, what was
  added or removed, and the level before and after for the level changes.
- [ ] **A role-granted authority stays removed (R14).** A session dispatched
  with `--role coordinator` (all three) has `merge-pr` removed. `check
  --point merge-pr` reports it not held, `close-issue` and `cut-release` stay
  held, and the resume message still names the role. After the config's
  `coordinator` role is edited (adding and removing an unrelated authority),
  `merge-pr` is still not held.
- [ ] **One request, several parts (R1).** One command that adds
  `close-issue`, removes `merge-pr` and sets `supervised` makes one history
  entry with all three and one retask. One command that adds `close-issue`
  and an authority past the ceiling is refused with `past-ceiling` and leaves
  the session unchanged.
- [ ] **Check order (R12).** A dispatcher asks to add `cut-release`, which
  which neither it nor its child's dispatcher holds, to its child, and is
  refused with `past-changer`. Adding `merge-pr` to a session that already
  holds it, in a workspace whose ceiling no longer allows `merge-pr`, exits 0
  with `no change`.
- [ ] **A no-op does nothing (R5).** Adding an authority the session already
  holds, removing one it doesn't hold, and setting its current level each
  exit 0, add no history entry, and leave the ledger with no new retask
  entry. A request that adds one held and one not-held authority records one
  entry listing only the new one.

Who may change it:

- [ ] **A dispatcher widens its child (R7, R10).** A session holding
  `merge-pr` and `close-issue` dispatches a child with `merge-pr`, then adds
  `close-issue` to it: the change goes through, the history names the
  dispatcher's session id and dispatch id, and the child is retasked.
- [ ] **A dispatcher is refused what it lacks (R10).** The same dispatcher
  asks to add `cut-release` to its child and is refused with `past-changer`,
  `detail` naming `cut-release`. Asking to set its child's level wider than
  its own is refused with `past-changer`. Removing `merge-pr` from its child
  and narrowing its level both go through.
- [ ] **A dispatcher is refused a session it didn't dispatch (R7).** The same
  dispatcher asks to change a session dispatched from a terminal, and a
  grandchild of its own; both are refused with `not-dispatcher`.
- [ ] **A session can't change itself (R8).** Run from inside a session
  against its own id, adding and removing are both refused with
  `self-change`.
- [ ] **An unplaced caller (R8).** Run with an agent variable set and no
  caller key, and run with no terminal and no agent signs, the change is
  refused with `caller-unplaced`.

Bounds:

- [ ] **Outside the ceiling (R9).** In a workspace whose ceiling allows only
  `merge-pr` and `close-issue`, the operator's request to add `cut-release`
  is refused with `past-ceiling`, `detail` naming `cut-release` and the
  ceiling's source. With the level ceiling at `supervised`, a request to set
  `autonomous` is refused with `past-ceiling`.
- [ ] **Past the target's dispatcher (R11).** The operator asks to add
  `cut-release` to a child whose dispatcher doesn't hold it, and to set the
  child's level wider than its dispatcher's; both are refused with
  `past-dispatcher`, `detail` naming the dispatcher's session id.
- [ ] **A session with no dispatcher (R11).** On a session dispatched from a
  terminal the operator adds `cut-release` (inside the ceiling) and it goes
  through.
- [ ] **Unusable targets and bad input (R3, R4, R19).** A session id with no
  record, a record edited to be malformed, and a record whose `schema` names
  a later version are each refused with `target-unusable`. An unknown
  authority, an unknown level, an empty entry, the same authority to add and
  remove, a reason over 200 characters, and a reason with a line break are
  each a usage error.
- [ ] **Refusals change nothing (R12).** After every refusal and usage error
  above, the session is unchanged.

The record:

- [ ] **Dispatching after a change (R13).** A session dispatched with no named
  authority runs `niwa dispatch --grant merge-pr` from its own instance and is
  refused. The operator adds `merge-pr` to it; the same dispatch from it is
  then accepted.
- [ ] **Other changes leave it alone (R2).** After a change, `niwa apply`, an
  edit to the workspace config that leaves the ceiling unchanged, and a
  dispatch of another session leave the changed session's `show --json`
  unchanged.
- [ ] **History is bounded (R17a).** After 33 changes, each with a
  200-character reason, `show --json` lists 32 entries, the oldest dropped,
  and a dropped count of 1; the record file is under 65,536 bytes and `check`
  reads it without error.
- [ ] **Destroy and resume, reset (R18).** The operator destroys a changed
  session's instance and runs `niwa resume` on it; `show` reports the same
  grant, level and history as before. `niwa reset` of a changed instance
  gives the same result. With the root copy edited to be malformed before the
  resume, the resumed session has no record and `check` reports it holds no
  authority.
- [ ] **Concurrent changes (R16).** Two change commands against one session,
  started together, both succeed; the history holds two entries and the grant
  reflects both. With the record's lock held by the test for longer than 5
  seconds, a change is refused with `concurrency` and the session is
  unchanged.
- [ ] **An older niwa reads less (R15).** A record changed by this niwa (an
  authority added, one removed from a role, the level moved, history present)
  is read by the niwa release before this feature: `show --json` exits 0, its
  grant holds no authority the new niwa's doesn't, and its level is the same.
- [ ] **Other members survive (R16).** A record carrying a member this build
  doesn't own (an unknown top-level member written by hand, and a nested
  unknown member) keeps that member byte for byte after a change.
- [ ] **Unchanged sessions are unchanged (R30).** The golden record fixtures
  for a dispatch with no change pass unchanged.
- [ ] **Reason (R19, R19a).** A change with a reason shows it in `show` and in
  `--json`.

Telling the session:

- [ ] **A switched model still retasks (R23).** The operator switches a
  session's model after launch, then changes its authority, and the notice is
  `delivered`.
- [ ] **A busy session (R21, R22).** The operator changes a busy session's
  authority: the command exits 0 and reports the notice `pending` with
  retask's busy reason; `check` answers from the new authority at once. A
  second change while it stays busy is also `pending`. After the test
  releases the session and resumes it, its resume message lists both changes
  in order and names the authority after the second.
- [ ] **A pending notice survives destroy (R22, R18).** With a notice
  pending on a busy session, the operator destroys its instance and resumes
  it: the resume message names the pending change, and a further retask of
  the session doesn't repeat it.
- [ ] **A retask that's refused (R22).** With the session held for a person
  (`niwa wait set`), a change exits 0 and reports the notice `pending` with
  retask's held-for-person reason. After the hold is cleared and the session
  resumed, its message names the change.
- [ ] **Retask is unchanged (R24).** `niwa retask` run directly from another
  session still wakes the target with no caller check, and, when no notice
  is pending, the target's authority record is the same before and after.
- [ ] **Codex (R29).** A Codex session gets a change and the history, and is
  restored by destroy and resume, as the Claude Code criteria above check.
  For an idle Codex session, the change's notice state matches what a direct
  `niwa retask` of a twin idle Codex session reports: `delivered` when that
  retask succeeds, `pending` with the same reason word when it is refused.
- [ ] **Offline (R28).** The change command run with networking disabled
  (no route to any host) completes and records the change.

What `check` reports:

- [ ] **Since when (R25a).** A session dispatched with `--grant merge-pr` at
  time T0 has `close-issue` added at T1 and its level moved at T2.
  `niwa authority check --json --point merge-pr --point close-issue`
  reports merge-pr held since T0, close-issue since T1, and the level since
  T2. After close-issue is removed and added again at T3, it reports T3. A
  session nobody changed reports its dispatch time for every held authority
  and the level, and its plain `check` output is byte-identical to before.
- [ ] **A fully denied point (R25b).** In a workspace whose `[gate]` table
  maps `pr-merge` to `deny`, a session holding `merge-pr` at `autonomous`
  runs `check --point merge-pr`: the point is reported refused, its
  `pr-merge` operation is refused with the table entry as its source and
  the reason `<operation> is mapped to deny` as the gate prints it, and the
  gate then refuses the merge with that same reason text.
- [ ] **A partly denied point (R25b).** With `issue-close` mapped to `deny`
  and `pr-close` left to the `close-issue` authority, `check --point
  close-issue` for a session holding close-issue keeps the point's decider,
  lists `issue-close` as refused with the gate's reason and `pr-close` with
  the decider; the gate refuses an issue close and lets the pull-request
  close through as the decider says.
- [ ] **The gate is unchanged (R25b).** The gate's own decision tests pass
  unchanged, and the only change under `internal/gate` is the reason text
  made available to `check`.

Documentation:

- [ ] **The guide (R26).** `docs/guides/authority-grants.md` has a section on
  changing a running session's authority that states each point R26 lists,
  and no line in the guide says the record is never rewritten, or the level
  is never re-resolved, without naming the change command as the exception.

## Out of Scope

- **The implementation.** This PRD states what the change command must do;
  writing the code is later work, which waits until the gate and `niwa
  authority check` report the same answer for a session.
- **Passing on an authority without holding it.** A changer gives only what
  it holds. A right to hand an authority on without holding it is later work.
- **Giving a running session a caller key.** A session launched without one
  can't be identified, so it can't change its children under R7. Keying a
  session in place is a separate problem.
- **A coordinator re-reading its authority mid-step.** The session learns on
  the resume the retask causes. A shirabe coordinator run re-reading its
  authority at other points is shirabe's work.
- **Changing what a session may dispatch, or its tool servers.** Only the
  named grant and the level change here. The record's dispatching and
  tool-server members stay as dispatch wrote them.
- **A session narrowing itself.** It's the safe direction, but nothing here
  needs it and R8 refuses every self-change; it can be added later.
- **A grandchild through its grandparent.** A dispatcher changes only its own
  children (R7). Reaching further down, or a successor coordinator acting for
  its predecessor's children, is later work.
- **Stronger enforcement** (credential scoping, a record the session can't
  edit), as in the authority-grants PRD.
- **Changing the permission mode**, which `niwa mode set` already covers.

## Known Limitations

- The record is advisory and writable by the operator's own processes, as
  before. A session set on getting past niwa can edit its own record; the
  self-change refusal stops the command, not the file write.
- Retask still doesn't check its caller, so any session that can name another
  can wake it. That's unchanged here; only the authority change is guarded.
- A removal takes effect at the next guarded action. An action the session
  started before the change runs to completion (R25).
- An authority added by a change may read as not held on a niwa that predates
  this feature, so a mixed-version host can give a changed session less than
  the change granted until every niwa on it is updated (R15). After any
  removal, such a niwa may also read the session as holding none of its
  roles' authorities, keeping only those named at dispatch or added by a
  change.
- A coordinator whose seat passed to a successor can't change its
  predecessor's children, since the successor isn't the session the
  children's records name.

## Decisions and Trade-offs

- **The change is its own command, not a retask flag.** Retask doesn't check
  its caller and is driven by automation; an authority change needs a caller
  check and a record write, and uses retask only to tell the session. A flag
  on retask would have put a widening path behind no check.
- **Who may change: a person, or the target's direct dispatcher.** The
  owner's ruling. A dispatcher reaches only its direct children rather than
  its whole subtree, since a grandchild's own dispatcher is the session
  answerable for it; widening this later is cheap, narrowing it after release
  wouldn't be.
- **No session changes its own, either way.** Self-narrowing is safe but has
  no use case yet, and allowing one direction would need the caller check to
  read the request before placing the caller.
- **A reason is optional, one short line.** The brief left this open. A
  required reason would push automation to fill it with boilerplate; no
  reason at all loses the one thing a later reader most wants. One line keeps
  the plain `show` output readable.
- **The history lives with the record, not beside it.** A separate file
  could be lost or missed by a reader, which would then read a removed
  authority as still held or lose the trail. Keeping it in the record means
  the root copy carries it through destroy and resume.
- **The change stands when the retask can't run.** Rolling the change back
  because the session couldn't be woken would make a removal depend on the
  session being idle. The change is the point; the notice follows when it
  can.
- **Bounded by the target's own dispatcher too.** Without R11 a person could
  write a grant that the never-wider check then silently drops, and the
  session would be told it holds something it doesn't.
- **A no-op isn't retasked.** Waking a session to tell it nothing changed
  costs it a turn for no reason.
