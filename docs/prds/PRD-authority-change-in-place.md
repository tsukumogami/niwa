---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-authority-change-in-place.md
---

# PRD: Changing a running session's authority in place

## Status

Draft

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

### Functional

**What changes, and the rule it replaces**

- **R1. A running session's authority can change.** A dispatched session's
  named grant and its level may change after launch. One invocation of a niwa
  command (the change command from here on; the design names it) may add one
  or more named authorities, remove one or more, set the level, or any
  combination, and applies all of it or none of it.
- **R2. This replaces the fixed-for-life rule.** This PRD supersedes
  requirement R18 of `docs/prds/PRD-authority-grants.md` ("The record is fixed
  for the session's life") and that PRD's out-of-scope entry "Changing a grant
  while its session runs". The rest of R18 still holds: a later `niwa apply`,
  a change to the workspace or machine config, and a dispatch of a different
  session leave the record as it was, and the record is still removed with
  its instance by rollback, reap, destroy and `niwa reset`. The change command
  (R1) and the restore on resume (R18 here) are the only writers of a record
  after launch.
- **R3. The target.** The change command acts on one dispatched session,
  selected by its session id the way `niwa mode set --session` selects one. A
  target with no authority record, a record that can't be read or is
  malformed, or a record in a later schema version (which this niwa reads as
  holding nothing) is refused, and nothing is written.
- **R4. Names and values.** Authorities and the level are checked with the
  same names, trimming and case rules as `niwa dispatch --grant` and
  `--level` (R11 and R14 of the authority-grants PRD). An unknown authority or
  level, an empty entry, or a request that names the same authority both to
  add and to remove is refused as a usage error.
- **R5. A change that changes nothing.** When every requested addition is
  already held, every requested removal is already not held, and any
  requested level equals the current one, the command exits 0, says nothing
  changed, writes nothing, records no history entry and doesn't retask the
  session.

**Who may change it**

- **R6. A person.** A caller placed as a person, by the same placement `niwa
  mode set` uses (a controlling terminal, no caller key, no agent variable or
  agent ancestor), may change any dispatched session in the workspace, inside
  the bounds of R9 and R11.
- **R7. The dispatcher.** A caller placed as an identified session (its caller
  key names a session, as `niwa mode set` identifies one) may change a target
  only when the target's record names that session's dispatch as its parent:
  the target is a child the caller dispatched, not a grandchild and not a
  session another dispatcher started. It may do so only inside the bounds of
  R9, R10 and R11.
- **R8. No session changes its own authority.** A caller identified as the
  target session itself is refused, for widening and narrowing alike. A caller
  placed as an unidentified agent (no usable caller key) or whose placement
  can't be decided is refused as `niwa mode set` refuses it, since it can't
  show it is a person or the target's dispatcher.
- **R8a. A peer's launcher has no say.** When the target was dispatched as a
  peer (the relation the peer dispatch design records), the session that
  launched it is not its dispatcher for R7 and is refused. A person may still
  change a peer.

**Bounds every change stays inside**

- **R9. The workspace ceiling.** Every authority added must be in the
  effective grant ceiling as it resolves at the time of the change (base,
  overlay and machine, R13 of the authority-grants PRD), and the level set
  must be no wider than the level ceiling as it resolves then. A request past
  either is refused naming each offending authority or the level, the ceiling
  and its source.
- **R10. What the changer holds.** A dispatcher (R7) may add only authorities
  it holds at the time of the change, read the way the never-wider check reads
  a dispatcher's grant, and may set the level no wider than its own. A request
  past that is refused naming the dispatcher and what it lacks. Removing an
  authority or narrowing the level is never refused under this rule.
- **R11. What the target's own dispatcher holds.** Whoever makes the change,
  an authority added must be one the target's own dispatcher chain holds at
  the time of the change, and a level set must be no wider than the target's
  dispatcher's, since niwa would otherwise write a grant it then doesn't
  honour. A request past that is refused naming that dispatcher. A target with
  no dispatcher is bounded by the ceiling and, where one applies, the root
  share, as a parentless dispatch is.
- **R12. Refusals leave nothing.** A change refused under any of R3, R4, R7,
  R8, R8a, R9, R10 or R11 exits non-zero, writes nothing to either copy of the
  record, adds no history entry and doesn't retask the session. With `--json`
  it prints a `niwa.refusal/v1` document whose `reason` is one of a closed set
  of words the design names (one for each of those causes) and whose `detail`
  names what the human-readable refusal names. All of this is decided before
  anything is written.

**What the change does**

- **R13. It takes effect on the next read.** Once the command reports
  success, every reader of the session's authority (`niwa authority check`,
  `show`, `decide`, `niwa list --json`, the gate, and the never-wider check
  when the session or one of its children dispatches) answers from the new
  grant and level on its next call. A level change moves the decider each
  decision point resolves to, as R2 of the authority-grants PRD maps level to
  decider.
- **R14. A removal holds against every source.** An authority removed is not
  held afterwards whatever source granted it: `--grant` at dispatch, a role
  in the record, or an earlier change. A later edit to a role's definition in
  the config doesn't bring it back to this session. Other authorities a role
  granted stay held, and the resume message (R20) still names the roles the
  session holds.
- **R15. An older niwa reads less, never more.** A niwa that predates this
  feature, reading a changed record, reads it as valid (never malformed) and
  as holding no authority the new niwa doesn't, at no wider a level. It may
  hold less: an authority added by a change may read as not held there.
- **R16. Every write keeps what it doesn't own.** Every rewrite of the record
  goes through the authority-record rewrite helper the peer dispatch design
  specifies, which holds a lock across both copies, refuses a record in a
  later schema version, and keeps every member it doesn't own byte for byte,
  so no other feature's fields are lost. Two changes to one session at once
  are serialized and neither is lost.

**The record of changes**

- **R17. Each change is recorded.** A successful change appends one entry to
  the session's history, kept with the authority record, holding: when (UTC,
  to the second), who (`person`, or the dispatcher's session id and dispatch
  id), how the caller was placed (the placement evidence `niwa mode set`
  records), what changed (each authority added, each removed, and the level
  before and after when it moved), and the reason when one was given (R19).
  An entry is never rewritten. What dispatch originally resolved stays
  readable beside the history.
- **R17a. The history is bounded.** The history keeps the 32 most recent
  changes. When a 33rd is added the oldest is dropped and a count of dropped
  entries, kept beside the history, goes up by one, so a reader can tell the
  history was trimmed. A change never makes the record too large to read: a
  record a reader refuses for its size holds nothing, and no change may cause
  that.
- **R18. It survives destruction and resume.** After a changed session's
  instance is destroyed, `niwa resume` of that session gives it back its
  current authority and the full history, read from the workspace-root copy,
  so `niwa authority show` reports the same grant, level and history as before
  the destroy. `niwa reset` of a dispatched instance restores it the same way.
  A restore never widens what the root copy holds, and a root copy that can't
  be read or is malformed restores nothing, which leaves the session with no
  record (R23 of the authority-grants PRD), never a default.
- **R19. An optional reason.** A change may carry a short reason, one line of
  at most 200 characters, recorded as given in the history entry. It is
  advisory: nothing reads it to decide anything. A reason with a line break or
  over the limit is a usage error.
- **R19a. Reading the history.** `niwa authority show` lists the history after
  the current authority, oldest first, one line per change, naming when, who,
  and what changed. `--json` carries the history as a list in the same order,
  in a member the design names, added to `niwa.authority.record/v1` under its
  additive rule. A record with no changes shows none and prints no list in
  plain output.

**Telling the session**

- **R20. The change ends with a retask.** After the record is written, the
  command retasks the session. Its resume message names the session's roles,
  the named authorities it now holds, its level, what this change added,
  removed or moved, and who made it. A session told it lost an authority is
  told that the next attempt at the action will be refused.
- **R21. A busy session loses nothing.** When the session is mid-turn at the
  time of the change, the change still stands and takes effect at its next
  guarded action (R13), and the notice of R20 isn't lost: it reaches the
  session on its next resume, however that resume comes about. The command
  says the notice is pending. Several changes made while the session stays
  busy reach it as one notice that names the authority it holds after the
  last of them.
- **R22. A retask that can't run doesn't undo the change.** When the retask
  is refused for any reason other than the session being busy (held for a
  person, a session that has ended, any refusal retask itself makes), the
  change stands, the notice stays pending as in R21 until a later resume
  delivers it, and the command reports
  the retask's own refusal reason beside the change. Its exit status says the
  change was made; the design names how the retask's outcome is reported.
- **R23. A model switched since launch doesn't block it.** A session whose
  model was changed after launch is retasked like any other.
- **R24. Retask keeps no caller check of its own.** The caller check is the
  change command's (R6 to R8a), made before anything is written. `niwa
  retask` used directly keeps working as it does today, without a caller
  check, and gains no way to change authority.

**What removal doesn't do**

- **R25. Removal doesn't recall a queued action.** Taking an authority away
  stops the session's next guarded action. It doesn't cancel anything the
  session started before the change, such as an auto-merge already enabled or
  a release workflow already dispatched. The command's output for a removal
  says so in one line.

**Documentation**

- **R26. The guide.** `docs/guides/authority-grants.md` states that a
  dispatched session's named grant and level can change after launch; who may
  change them and the bounds (R6 to R11); that the session is retasked to
  learn of a change and what happens when it is busy; where the history is and
  how to read it; that removal doesn't recall a queued action; and that retask
  itself doesn't check its caller. Its statements that the record is never
  rewritten, and that the level isn't re-resolved after dispatch, are
  corrected to name the change command as the exception.

### Non-functional

- **R27. Enforcement doesn't change.** The record stays advisory, as R28 of
  the authority-grants PRD states. This feature changes what the record says
  and who may change it, not what stops a session that ignores it.
- **R28. Local and offline.** The change command reads and writes only local
  files and starts no process other than the retask's own; it opens no
  network connection.
- **R29. Every agent.** The change, the history and the restore on resume work
  for every agent `niwa dispatch` launches (Claude Code and Codex today). The
  retask's delivery is as good as retask's own support for that agent.
- **R30. Nothing changes for sessions nobody changes.** A session whose
  authority is never changed has a record byte-identical to today's, and every
  reader answers exactly as it does today.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose ceiling allows `merge-pr`,
`close-issue` and `cut-release` unless it says otherwise.

- [ ] **Widen from a terminal.** A session dispatched with `--grant merge-pr`
  is refused closing a test issue, naming `close-issue`. From a terminal the
  operator adds `close-issue` to it. The session is retasked with a resume
  message naming both authorities; `niwa authority check --point close-issue`
  reports it held; the same close goes through; the session id is unchanged.
- [ ] **Raise and lower the level.** The operator moves that session from
  `strict` to `autonomous`: the resume message names `autonomous`, and `niwa
  authority check --point merge-pr` names `session` as the decider instead of
  `person`. Moving it back to `strict` makes the check name `person` again.
- [ ] **Remove, and see the history.** The operator removes `merge-pr`. The
  session's next merge is refused, and `niwa authority show` lists both
  changes, each with when and who, after what dispatch resolved.
- [ ] **A role-granted authority stays removed.** A session dispatched with
  `--role coordinator` (all three) has `merge-pr` removed. `check --point
  merge-pr` reports it not held, `close-issue` and `cut-release` stay held,
  and the resume message still names the role.
- [ ] **A dispatcher widens its child within what it holds.** A session
  holding `merge-pr` and `close-issue` dispatches a child with `merge-pr`,
  then adds `close-issue` to that child: the change goes through and the
  child is retasked.
- [ ] **A dispatcher is refused what it lacks.** The same dispatcher asks to
  add `cut-release` to its child and is refused, the message naming the
  dispatcher and `cut-release`.
- [ ] **A dispatcher is refused a session it didn't dispatch.** The same
  dispatcher asks to change a session dispatched from a terminal, and a
  grandchild of its own, and both are refused as not its child.
- [ ] **A session can't change itself.** Run from inside a session against its
  own id, adding and removing are both refused as a session changing its own
  authority.
- [ ] **Outside the ceiling.** In a workspace whose ceiling allows only
  `merge-pr` and `close-issue`, the operator asks to add `cut-release` and is
  refused naming the ceiling and its source.
- [ ] **Past the target's dispatcher.** The operator asks to add `cut-release`
  to a child whose dispatcher doesn't hold it and is refused naming that
  dispatcher.
- [ ] **A peer's launcher is refused.** A session that launched a peer asks to
  change the peer and is refused; the operator's same change goes through.
- [ ] **Refusals change nothing.** After each refusal above, `niwa authority
  show --json` for the target prints the same document as before the attempt,
  byte for byte, and the session received no retask (its transcript has no new
  user turn, and `niwa list --json` shows no new wake).
- [ ] **A no-op does nothing.** Adding an authority the session already holds
  exits 0, adds no history entry and doesn't retask the session.
- [ ] **Dispatching after a change.** A session dispatched with no named
  authority runs `niwa dispatch --grant merge-pr` from its own instance and is
  refused. The operator adds `merge-pr` to it; the same dispatch from it is
  then accepted.
- [ ] **A switched model still retasks.** The operator switches a session's
  model after launch, then changes its authority, and the retask goes through.
- [ ] **A busy session.** The operator changes a session's authority while it
  is mid-turn. The command reports the notice pending; `check` answers from
  the new authority at once; when the session's turn ends and it is next
  resumed, its message names the new authority. Two changes made while it
  stays busy arrive as one notice naming the final authority.
- [ ] **A retask that's refused.** With the session held for a person, a
  change is recorded, the command reports the retask's refusal reason, and the
  notice is delivered when the hold is released and the session resumed.
- [ ] **Destroy and resume.** The operator destroys a changed session's
  instance and runs `niwa resume` on it; `niwa authority show` reports the
  same grant, level and history as before the destroy.
- [ ] **Concurrent changes.** Two change commands against one session started
  together both succeed or one is refused for concurrency; in every case the
  history holds one entry per successful change and the grant reflects both.
- [ ] **An older niwa reads less.** A record changed by this niwa (an
  authority added, one removed from a role, the level moved, history present)
  is read by a niwa built from the commit before this feature: `show` exits 0,
  the grant it reports holds no authority the new niwa doesn't, and the level
  is the same.
- [ ] **Other members survive.** A record carrying a member this build doesn't
  own (the peer relation, or an unknown top-level member written by hand) keeps
  that member byte for byte after a change.
- [ ] **Unchanged sessions are unchanged.** The golden record fixtures for a
  dispatch with no change are unchanged by this feature.
- [ ] **History is bounded.** After 33 changes to one session, `show --json`
  lists 32 entries, the oldest dropped, and reports one dropped entry; the
  record is still read by `check` without error.
- [ ] **Reset restores.** After `niwa reset` of a changed dispatched instance,
  `show` reports the same grant, level and history as before.
- [ ] **Reason.** A change with a reason shows it in `show` and `--json`; a
  reason over 200 characters or with a line break is refused as a usage error.
- [ ] **The guide.** `docs/guides/authority-grants.md` covers each point of
  R26, and no sentence in it still says the record is never rewritten without
  naming the exception.

## Out of Scope

- **Building the command.** This PRD and its design settle the requirements
  and the approach; the build is separate work that waits on the gate and the
  authority check reporting the same answer.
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
  the change granted until every niwa on it is updated (R15).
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
