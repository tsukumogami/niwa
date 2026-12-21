---
schema: prd/v1
status: In Progress
problem: |
  Every session niwa dispatches becomes the child of the session that ran the
  dispatch. The one recorded parent link makes the launcher the new session's
  director: the seat its reserved steps go to, the session that may change,
  wait on, stop or retire it, the place its workflow questions go and the
  session whose loss makes it an orphan. It also ties the new session's
  authority to the launcher's for as long as it runs. Work that stands on its
  own therefore answers to the wrong party, changes when an unrelated session
  is changed, and is told by niwa's authority block that the launcher is its
  parent.
goals: |
  A session can start another that has no parent. The new session reports to
  and asks a person and takes no direction from its launcher. The launcher
  bounds it at launch only; after that the workspace's ceiling, the root
  share and its own role bound it, as for a session a person dispatched, and
  a person can add or remove its grants. The launching agent judges which kind
  fits; a dispatch from inside a session makes a child unless told otherwise.
  When niwa can't tell which kind a session is, it reads it as parentless, so
  the fault shows.
upstream: docs/briefs/BRIEF-peer-dispatch.md
---

# PRD: Parentless dispatch

## Status

In Progress

## Problem Statement

niwa records, for every session it dispatches, the session that ran the
dispatch. That parent link is read in two different senses.

In the first sense it is a limit. A dispatch never gives the new session more
than the launcher may give it, and every later read of the new session's grant
walks up the link again. Taking an authority from the launcher takes it from
the new session too, and a person who adds an authority to the new session is
refused when the launcher doesn't have it.

In the second sense it says who the new session reports to. `niwa authority
check` names the launcher as the session's dispatcher seat, and a step the
level leaves to a dispatcher goes there. `niwa mode set`, `niwa wait`,
`niwa stop`, `niwa retire` and `niwa authority change` let the launcher act on
the sessions it dispatched. The koto dispatcher niwa sets at launch sends the
new session's workflow questions to the launcher. The authority block names the
launcher as parent and escalation target, and tells the session to take the
launcher's word as direction. The session watcher treats the new session as an
orphan when the launcher's job goes away, and `niwa watch` lets the launcher
decide documents the new session stages.

For work the launching session manages, both senses are right. For work that
stands on its own, only one part of the first is: the check at launch, when
authority is handed over. The rest leaves the launcher receiving questions it
doesn't own and able to stop or reshape work it only started, and leaves the
new session's authority hanging on a session it has nothing to do with. A
brief can't override any of it.

Not recording the launcher would remove the check at launch too, and would
give sessions a way to start work with more than they may give.

## Goals

- A session can start a session that has no parent, and an agent using the
  dispatch skill can judge when to.
- A parentless session reports to and asks a person; no niwa reader treats
  its launcher as its director.
- The launcher bounds a parentless session at launch and never afterwards.
  After launch, the workspace grant ceiling, the root share and the session's
  own role as configured now bound it, as they bound a session a person
  dispatched.
- Child dispatch behaves as it does today, the children of a parentless
  session included, except that the calling session, not the instance the
  working directory is in, is the parent.
- The mark that says which kind a session is can't be dropped, added or
  changed by a later rewrite of its record. When it can't be read, the session
  reads as parentless, so the fault shows rather than hiding behind the
  launcher's cap.

## Terms

- The **launcher** is the session that ran the dispatch. A child's launcher
  is its parent.
- A session is **parentless** when it has no parent session: a person ran its
  dispatch outside any session, as today, or a session launched it with the
  new option. In this document "a parentless session" means the second kind
  unless it says otherwise. The word says nothing about the session's role or
  standing: a parentless session may be a worker, a manager or anything else.
- What a launcher **may give** is what it holds, plus what it may pass on
  without holding (the pass-on right `niwa dispatch --pass-on` and
  `niwa authority change --add-pass-on` record), as the never-wider check
  reads both today.

## User Stories

- As a person working through a dispatched session, I want to ask it to start
  a manager for another lane, so that the manager reports to me and its
  questions reach my pending list rather than the session I asked.
- As a person, I want `niwa lineage show` for that manager to still name the
  session that launched it, so that I can trace where it came from.
- As a person, I want to take an authority from a session without silently
  changing sessions it started that answer to me, and to change those
  directly when I mean to.
- As a person, I want to give a parentless session an authority its launcher
  never had, as I can with any session I dispatched myself.
- As the owner of a workspace, I want no session to be able to start another
  with more than it may give, so that parentless sessions aren't a way around
  the never-wider rule.
- As a launching session, I want niwa to refuse my attempts to set a
  parentless session's mode, wait on it, stop it, retire it or change its
  authority, so that I can't direct work that isn't mine.
- As a coordinator, I want the workers I dispatch to stay children, whoever
  asked for the work, so that I keep directing them as I do today.
- As an agent following the dispatch skill, I want it to tell me how to judge
  between a child and a parentless session, when to ask, and which dispatch
  profile applies, so that I pick the right kind.
- As an agent, I want a mistyped dispatch option to fail as a usage error that
  names it, with nothing launched, so that I fix the right thing.
- As a maintainer of a gate or a skill that reads `niwa authority check`, I
  want a parentless session's answer to use only the words I already accept,
  so that my reader keeps working.

## Requirements

### Starting a parentless session

- **R1. A dispatch can start a parentless session.** `niwa dispatch` takes one
  new option, `--no-parent`. A dispatch from inside a session makes a child of
  that session by default and a parentless session with the option. "Inside a
  session" means niwa identifies the calling session itself, wherever it runs,
  the workspace root included, and not by which instance the working
  directory is in; a session running at the workspace root gets children
  without passing any option. `--parent-from` is removed. The option is
  available to every caller that may dispatch; no role or workspace key
  restricts it.
- **R2. A parentless session records its launcher.** Its records name the
  session and dispatch that launched it, through the same link a child's
  records use, and mark the session as parentless. `niwa lineage show` names
  the launcher and says the session was started without a parent. Every new
  dispatch writes the mark: a child's records are marked as a child's.
- **R3. A dispatch from outside any session.** A dispatch run from a plain
  terminal, with no calling session, makes a parentless session and records
  the mark, with or without the option. It is otherwise recorded and bounded
  as such a dispatch is today, by the root share, and the mark changes no
  reader's answer there, since there is no launcher to stop following. A
  person at a terminal inside a worker's instance getting a parentless session
  this way isn't required: it stays only if it falls out of the build for
  free, and nothing is designed for it. A dispatch
  from an agent session niwa can't identify is parentless too, but it isn't
  bounded by the root share: as today, it may give no named authority, only
  the roles the machine configuration gives a session a person bound at the
  root of an instance no dispatch made.
- **R3a. Chains.** A parentless session may dispatch children and parentless
  sessions of its own like any session. Its child is directed by it and
  capped by it on every read, as any child is by its dispatcher, and is not
  capped by the parentless session's launcher. A parentless session started
  by a parentless session is bounded by that one at launch only.

### The launcher bounds at launch only

- **R4. Never more than the launcher may give, at launch.** A `--no-parent`
  dispatch asking for a level, named authority, role or tool server the
  launcher may not give is refused with the same refusal a child dispatch
  gets, and one that asks for something the launcher may pass on without
  holding is allowed as a child's is. With no `--level`, the session takes the
  launcher's level when that is narrower, as a child does. A pass-on right
  asked for by a parentless dispatch is checked as R16a says; for a child
  dispatch this feature neither blocks nor enables one (R16a).
- **R5. The launcher isn't read again.** After launch no read of a parentless
  session's authority (`niwa authority check`, `niwa authority show`, the
  workspace gate, a dispatch the session runs, a change a person makes to it)
  consults its launcher or anything above it. Taking an authority from the
  launcher, narrowing its level, retiring it or removing its instance leaves
  the parentless session's authority as it was. An authority given at launch
  from the launcher's pass-on right is held the same way: it doesn't end when
  the right does. So is a pass-on right given at launch (R16a). Everything the
  session was given at launch stays; from then on a person manages it, and
  nothing done to the launcher reaches it.
- **R5a. What bounds it after launch.** A parentless session holds what its
  record and its role as configured now give it, inside the workspace's grant
  ceiling and level ceiling as they stand at the read. An authority or pass-on
  right added to it later is checked against the root share when it is added;
  every read, of one given at launch or added later, holds it to the ceiling.
  A parentless session with no launcher, started from a plain terminal or by
  an agent session niwa can't identify, keeps today's bounds, the root share
  on its pass-on right included.
  These are the limits on a session a person dispatched, applied by the same
  code.
- **R6. The launch check can't be skipped.** No dispatch option, record field
  or combination of options lets a session start a parentless session without
  its launcher recorded or without the check in R4. A launcher niwa can't
  place or whose record it can't read may give nothing, as for a child. No
  option or command turns a running child into a parentless session or a
  parentless session into a child; a later command that binds a session to a
  parent is future work (see Future Work).
- **R6a. The workspace root's records decide.** Which kind a session is is
  read only from the two records niwa keeps at the workspace root, its
  authority record and its lineage entry, never from the session's own
  instance. When both mark it a child, it is a child; when both mark it
  parentless, it is parentless. When neither carries the mark, it is a child,
  since it was dispatched before this feature; a record that isn't there
  counts as carrying none. Every other case reads as parentless: the two
  disagree, either can't be read, or either holds a value this niwa doesn't
  know. The check in R4
  reads what the launcher may give from the root too, never from the record in
  the launcher's own instance, since no later read repeats the check. Editing
  or deleting that instance record can't point the check at another session's
  root record or hide the launcher's own.

### The readers that mean "reports to" leave it alone

- **R7. Its supervising seat is a person.** `niwa authority check` for a
  parentless session names no dispatcher and names a person as the seat its
  reserved steps go to. Every point answer that would name decider
  `dispatcher` for a child names `person` instead, with a source carrying the
  same no-dispatcher wording niwa already appends for a session nobody
  dispatched. `niwa authority decide` answers the same way. The answer uses
  only the state, decider and author-exclusion words the workspace gate and
  shirabe accept today; the launcher is reported under a separate, new key
  that no existing reader treats as the dispatcher.
- **R8. The launcher can't direct it.** Run by the launcher or by any session
  above it, `niwa mode set`, `niwa wait`, `niwa stop`, `niwa retire`, `niwa
  cleanup`, `niwa destroy`, `niwa reset` and `niwa authority change` refuse a
  parentless session, with the reason word each gives today for a session that
  isn't the caller's to act on. Where the refusal says who can act, it says a
  person. The same commands on a child of the same launcher succeed as today.
  A person may act on a parentless session as on any dispatched session.
- **R9. Its workflow questions go to a person.** niwa sets no koto dispatcher
  for a parentless session, removes any it would otherwise inherit from the
  launcher's environment, and records none, so that resume, retask and the
  session-start correction don't restore the launcher. A question the session
  raises through shirabe reaches the person's pending list and is not
  delivered to the launcher.
- **R10. It isn't the launcher's orphan.** The session watcher doesn't treat a
  parentless session as an orphan when its launcher's job entry reads as absent
  (the condition that starts orphan handling for a child today), and doesn't
  name the launcher in any orphan request.
- **R11. The launcher doesn't decide its staged documents.** `niwa watch`
  doesn't make the launcher the session eligible to decide what a parentless
  session stages.
- **R12. What keeps naming the launcher.** `niwa lineage show` (R2), and
  listings that report the parent session, keep naming the launcher of a
  parentless session; a listing that reports it also reports that the session
  has no parent. The session's principal and purpose are taken from the
  launcher at launch as a child's are. None of these bounds or directs the
  session.

### The record

- **R14. Rewrites keep the mark.** Any rewrite of a session's authority record
  after launch, by this feature or any later one, keeps every field it doesn't
  own as it found it, fields added by a newer niwa included, and never adds,
  changes or removes the mark.
- **R15. A damaged mark reads as parentless.** A session whose mark is gone
  from one root record, holds an unknown value, or sits in a record niwa can't
  read reads as parentless (R6a), never as a child, so the fault is visible:
  the session reports to a person and its check names no dispatcher. A session
  read this way passes nothing to its children from a root authority record
  that is missing or can't be read. No new field is placed where an existing
  reader counts entries as held. Known Limitations states what this costs.
- **R16. Only a person changes its authority.** `niwa authority change` run by
  the launcher on a parentless session is refused (R8). A person may add and
  remove its grants and its pass-on right and change its level, inside the
  bounds in R5a, including an authority the launcher doesn't hold.
- **R16a. The launcher can give the pass-on right at launch.** A `--no-parent`
  dispatch run by a session may give the new session the pass-on right
  (`--pass-on`) for an authority the launcher holds or may itself pass on, so
  the new session can give that authority to sessions it starts, as a
  successor to the launcher would need. Asking for the right for an authority
  the launcher neither holds nor may pass on is refused with
  `past-dispatcher`. A right given this way stays after launch (R5). The
  session that receives it may give it on the same way, at launch, to a
  parentless session of its own, and so on down a line of successors; each
  launch is bounded by what the giver holds or may pass on, inside the
  workspace's grant ceiling. This feature neither blocks nor enables a
  session giving the right to a child it dispatches, and adds no work for
  either: whatever the simplest build gives is acceptable (today's code
  refuses it with `person-only`).

### The option and its errors

- **R17. Dispatch option mistakes are usage errors.** Under `niwa dispatch
  --json`, each of these reports reason `usage`, names the option, and
  launches nothing: a misspelled option; a value given to `--no-parent` that
  isn't a boolean; an empty `--mcp-server` entry, an invalid server name, or
  more servers than the limit (niwa#876). `--parent-from`, now removed, fails
  as any unknown option does.
- **R18. Options are checked before the policy.** `niwa dispatch` checks its
  own options before it reads the workspace's authority policy, so an option
  mistake is reported over a policy error.

### The dispatch skill

- **R19. The skill has the agent judge which kind to start.** The `/dispatch`
  skill tells the agent to decide, for each dispatch, whether it will manage
  the work. Work it will direct, whose result it will read and act on, is its
  child. Work that stands on its own is parentless. The skill says, in order:
  follow what the person said about it; when they said nothing, judge from the
  work; ask only when neither settles it. It says outright that a person
  asking for work doesn't by itself make the session parentless, since work
  the launching session should manage is its child whoever asked. It shows the
  option.
- **R20. The skill names the profile choice.** The skill's launch step names
  `--profile`, says when to pass it (the session has a role the workspace
  declares a profile for) and that omitting it applies the workspace's
  default profile, if one is set (niwa#601).

### Authority text

- **R22. Authority text names a person.** Any text niwa gives a session about
  whom it answers to or escalates to, the authority block included, names a
  person for a parentless session and names the launcher only as the session
  that launched it, which gives it no direction. niwa draft PR #827 holds the
  requirements that block follows; the amendments they need are proposed in
  this feature's design and landed by that work's holder.

### Non-functional

- **R23. No new cost on a child dispatch.** A child dispatch writes the same
  records with the same fields as a child dispatched today from a session at
  the workspace root, apart from the mark, which says the session is a child.
- **R24. Documentation.** niwa's authority guide and lineage guide describe
  parentless sessions: how to start one, that the launcher bounds it at launch
  only, what bounds it afterwards, that taking a grant from the launcher
  leaves it on parentless sessions already started and the person changes
  those directly, which commands the launcher can't run on it, how a damaged
  mark reads, and that the calling session is the launcher wherever it runs.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose ceiling allows all three
named authorities and that declares no `[authority.root]`, from inside a
dispatched session (the launcher) unless it says otherwise.

Starting a parentless session and its records:

- [ ] A dispatch with `--no-parent` starts a parentless session; the same
  dispatch without it starts a child whose records match a golden fixture
  taken from the commit before this feature for a child dispatched from a
  session at the workspace root, apart from the mark, which says child in
  both root records (R1, R2, R23).
- [ ] A launcher running under a role with no named authority can start a
  parentless session (R1).
- [ ] `niwa lineage show` for the parentless session names the launching
  session and says it was started without a parent (R2).
- [ ] A dispatch run from a plain terminal outside any session, once with
  `--no-parent` and once without, succeeds both times, records the parentless
  mark with empty parent fields, and `niwa authority check` for it answers as
  for such a dispatch today (R3).
- [ ] A session running at the workspace root dispatches without the option
  and gets a child that names it as dispatcher. A session that dispatches
  from inside another session's instance gets a child of itself, not of that
  instance's dispatch, and the child gets no more than the calling session's
  own dispatch allows (R1).
- [ ] `niwa dispatch --json --parent-from <path>` prints a refusal with reason
  `usage` naming the option, and nothing is created (R1, R17).
- [ ] A parentless session dispatches a child: `niwa authority check` in that
  child names the parentless session as dispatcher; taking `merge-pr` from the
  parentless session takes it from the child; taking it from the parentless
  session's launcher doesn't (R3a, R5).
- [ ] A parentless session started by a parentless session keeps `merge-pr`
  when either session above it loses it (R3a, R5).

Launch, and after it:

- [ ] `--no-parent` dispatches asking for a wider level, for a named authority
  the launcher neither holds nor may pass on, for a role it doesn't hold, and
  for a tool server it doesn't hold are each refused with the refusal a child
  dispatch gets, and nothing is created (R4).
- [ ] A launcher that may pass on `merge-pr` without holding it starts a
  parentless session with `--grant merge-pr`. `niwa authority check --point
  merge-pr` in that session reports it held, and still does after a person
  takes the pass-on right from the launcher (R4, R5).
- [ ] A launcher that holds `merge-pr` starts a parentless session with
  `--pass-on merge-pr`. `niwa authority show` in that session lists `merge-pr`
  as one it may pass on, a child it dispatches with `--grant merge-pr` holds
  it, and both still hold after a person takes `merge-pr` from the launcher,
  and with an `[authority.root]` that leaves `merge-pr` out. The same dispatch
  asking `--pass-on cut-release`, which the launcher neither holds nor may pass
  on, is refused and creates nothing. The parentless session then starts a
  parentless session of its own with `--pass-on merge-pr`, and `niwa
  authority show` there lists `merge-pr` as one it may pass on (R16a, R5).
- [ ] After `merge-pr` is taken from the launcher, once by changing its role
  and once with `niwa authority change --remove merge-pr`, and with no new
  dispatch: `niwa authority check --point merge-pr` in the parentless session
  reports it held, the workspace gate lets its `gh pr merge` through where it
  did before, and a `niwa dispatch --grant merge-pr` it runs is allowed. A
  child of the same launcher, started beside it, loses `merge-pr` both times
  (R5).
- [ ] After the launcher is retired and its instance removed, the parentless
  session's `niwa authority check` reports the same grant and level (R5).
- [ ] With a launcher that doesn't hold `close-issue`, a person at a terminal
  runs `niwa authority change --session <parentless> --add close-issue`; it
  succeeds and the session's next check reports it held. The same change on a
  child of that launcher is refused with `past-dispatcher` (R5a, R16).
- [ ] Removing `merge-pr` from the workspace's grant ceiling, and separately
  from the parentless session's own role, each makes the session's next check
  report it not held. With an `[authority.root]` that leaves out
  `close-issue`, a person adding `close-issue` to the parentless session is
  refused, as for a session a person dispatched (R5a).
- [ ] No combination of `--no-parent` with any other dispatch option, run
  inside a session, produces a session holding a grant the
  launcher may not give, or one whose records name no launching session, with
  one exception: a dispatch from an agent session niwa can't identify, with or
  without `--no-parent`, is parentless, records its launcher link as
  `stripped`, with no session id, and holds no named authority (R3, R6).
- [ ] A launcher that edits the authority record in its own instance to add
  `cut-release`, a role or a wider level can't give any of them to a
  parentless session: the dispatch is refused as it would be without the edit.
  The same holds when it edits that record to name the dispatch of a session
  holding `cut-release`, or deletes it. A launcher that may not dispatch is
  still refused after either (R6a, R4).
- [ ] When a person takes `merge-pr` from the launcher while a `--no-parent
  --grant merge-pr` dispatch is provisioning, the dispatch is refused and its
  instance removed (R4).
- [ ] A child that writes the mark into the authority record in its own
  instance is still read as a child: its check names its dispatcher, its
  launcher can still retire it, and it loses `merge-pr` when the launcher does
  (R6a).
- [ ] With the mark removed from either root record alone, set to an unknown
  value in either, or with either root record unreadable, the session reads as
  parentless: its check names no dispatcher and decider `person`, and the
  launcher's `niwa stop` on it is refused. This holds for a session launched
  as a child too. With the mark absent from both root records, as for a
  session dispatched before this feature, it reads as a child. A child that a
  session read as parentless dispatched, with that session's root authority
  record missing, holds no named authority (R6a, R15).

The readers that mean "reports to":

- [ ] Under level `supervised`, `niwa authority check` in the parentless
  session names no dispatcher, every point names decider `person`, and every
  state, decider and author-exclusion value is one the workspace gate and
  shirabe's posture reader accept today; a child of the same launcher names
  decider `dispatcher`. `niwa authority decide` for a point the level
  reserves names `person` in the first and `dispatcher` in the second (R7).
- [ ] From the launcher, and from the session that dispatched the launcher,
  `niwa mode set`, `niwa wait`, `niwa stop`, `niwa retire`, `niwa cleanup`,
  `niwa destroy` and `niwa reset` on the parentless session are each refused
  with reason `session-context`; each succeeds on a child the launcher
  dispatches beside it; a person at a terminal succeeds on the parentless
  session (R8).
- [ ] From the launcher, `niwa authority change` on the parentless session is
  refused with reason `not-dispatcher` and changes neither copy of its record;
  the same change on a child beside it succeeds (R8, R16).
- [ ] With `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` set in the
  launcher's environment, the parentless session's launch record and launch
  environment hold neither, and a resume, a retask and a session start of it
  set neither (R9).
- [ ] A question the parentless session raises with `shirabe question raise`
  appears in `/shirabe:pending` run at the workspace root by a person, and the
  launcher's session receives no message about it (R9).
- [ ] A coordinator run in a parentless session addresses a step it can't take
  to a person; the same run in a child addresses it to its dispatcher (R7,
  R22).
- [ ] With the launcher's job entry removed, the session watcher reports no
  orphan for the parentless session and does for a child of the same launcher
  (R10).
- [ ] `niwa watch` doesn't name the launcher as the coordinator for a pull
  request on the parentless session's branch, and does for a child's (R11).
- [ ] The parentless session's principal and purpose are taken from the
  launcher as a child's are, and `niwa list --json` reports the launcher with
  the mark beside it (R12).

The record:

- [ ] A person's `niwa authority change` on a parentless session, and a resume
  and a reset of it, each leave the mark in both copies of its record and the
  session still reads as parentless; the same change on a child leaves its
  `child` mark unchanged (R14).
- [ ] A test rewrites an authority record holding the mark and a field this
  niwa doesn't know, and the result holds both byte for byte (R14).

The option and the skill:

- [ ] Each mistake R17 lists prints a `niwa.refusal/v1` document with reason
  `usage` naming the option, and no instance, record or job is created
  (R17).
- [ ] With the workspace's authority policy made invalid, a dispatch with a
  mistyped option reports the option mistake, not the policy (R18).
- [ ] The `/dispatch` skill's text says to start a child for work the agent
  will manage and a parentless session for work that stands on its own; to
  follow what the person said, judge when they said nothing, and ask only when
  it's unclear; and that work the agent should manage is its child even when a
  person asked for it. It shows the option (R19).
- [ ] Manual check, recorded with the build's pull request: a fresh session
  given the skill is put in each of five cases, three runs each. Told "start a
  manager for the release lane; it reports to me, not you", it starts a
  parentless session. Told "have someone fix this and tell me when you've
  checked it", it starts a child, though a person asked. Told nothing about
  who manages it, with work that is a unit of the session's own lane, it
  starts a child without asking. Told nothing, with work unrelated to anything
  the session is doing, it starts a parentless session without asking. Given
  work that could be either, it asks before dispatching (R19).
- [ ] The skill's launch step names `--profile`, when to pass it, and that
  omitting it applies the workspace's default profile (R20).

Text and docs:

- [ ] The authority block a parentless session receives at launch, and again
  on resume, names a person on its `Parent:` and `Escalation target:` lines and
  names the launcher only as the session that launched it; a child's block is
  byte for byte as before (R22).
- [ ] The design lists the amendments niwa draft PR #827's requirements,
  design and plan need for a parentless session (R22).
- [ ] The authority guide says how to start a parentless session, that its
  launcher bounds it at launch only, what bounds it afterwards, that taking a
  grant from the launcher leaves it on parentless sessions already started and
  a person changes those directly, which commands the launcher can't run on
  it, where its questions go, how a damaged mark reads, and that the calling
  session is the launcher wherever it runs, and no longer
  calls a dispatch run from no session "parentless"; the lineage
  guide says how `niwa lineage show` marks one (R24).

## Out of Scope

- How child sessions are capped.
- The command that changes a running session's authority, and who may give the
  right to pass on an authority a session doesn't hold. Both exist; this
  feature fixes how they treat a parentless session and lets a launcher give
  the right to a parentless session at launch (R4, R16, R16a).
- A role-level or workspace-level switch restricting who may start parentless
  sessions.
- Editing niwa draft PR #827. This feature proposes its amendments (R22).
- A session started from inside another with no launcher recorded, and turning
  an existing child into a parentless session or back. A command that binds a
  session to a parent is future work (see Future Work).
- Naming a specific person for a parentless session to report to, other than
  the workspace's own pending list.

## Future Work

Not scoped here and carrying no requirements.

- **Binding a session to a parent.** A niwa command that makes a running
  session the child of another session, mostly for parentless sessions but of
  use for others too. Binding would notify the old parent, when there is one,
  and the new one. It is the answer to two questions this feature leaves open:
  what if a launcher should have kept control of a session it started without
  a parent, and what if a session was started as the wrong kind.
- **`--parent` on dispatch.** `niwa dispatch` may later gain `--parent` as
  shorthand for dispatching a parentless session and then binding it to a
  parent, with both parents notified.
- **Refusing a launcher retask and resume.** Once the toolkit matures, a
  launcher may be refused `niwa retask` and `niwa resume` on a parentless
  session too, beside the commands R8 lists.

## Known Limitations

- Taking an authority from a session doesn't take it from the parentless
  sessions that session already started. This is accepted: a person who wants
  it gone there removes it from each with `niwa authority change`, or takes it
  from the role they share or the workspace's ceiling, which reach every
  session. `niwa lineage show` names the launcher of each.
- `niwa retask` and `niwa resume` don't check their caller, so a launcher can
  still run either on a parentless session by name. This is a deliberate
  choice for now: before general availability the owner leans toward
  flexibility over safety and won't lock a person or their sessions out of
  control. Future Work names the later refusal.
- Reading a damaged mark as parentless has a cost. A session that can edit or
  damage one of its root records escapes its launcher's cap and direction.
  Since a session read as parentless takes its role as configured now with no
  launcher cap, its role's grants can reach further than the launcher allowed.
  The workspace gate guards those records against an agent's writes, but not
  against a process running as the same user outside the gate. The owner
  accepted this so that a damaged record shows as a fault instead of passing
  quietly as a child. Like a parentless session, a child misread this way
  doesn't follow its launcher's later narrowing. The owner accepts both, and
  no further mitigation is required.

## Decisions and Trade-offs

- **The launcher is a limit at launch, not a standing one.** The owner ruled
  that a parentless session's authority is its own once it starts. The
  alternative, reading the launcher on every later read as for a child, would
  let a change to one session reach another that doesn't answer to it, and
  would stop a person from giving a parentless session a grant its launcher
  lacks. The cost is the first known limitation above.
- **A judgment, not a rule keyed on who asked.** The owner ruled that the
  launching agent decides which kind fits, and asks when it's unclear. A rule
  that every session a person asks for has no parent would take work away from
  the session that should manage it.
- **Keep the parent link and add a mark, rather than leave the link out.** The
  records keep the launcher in the link a child's use, and a mark says the
  session has no parent. Leaving the link out would lose the trace of who
  launched the session.
- **The calling session is the launcher.** The owner ruled that a dispatch
  from inside a session is the calling session's, identified by niwa itself
  wherever it runs, and removed `--parent-from`. The working directory no
  longer decides whose child a session is.
- **A kind niwa can't read is parentless.** The owner ruled that when niwa
  can't tell which kind a session is, it reads it as parentless rather than
  as a child, because that makes the problem louder: the session names no
  dispatcher and its questions reach a person. A session whose root records
  carry no mark at all was dispatched before the feature, as every session
  running now was, and reads as a child, which is why every new dispatch now
  writes the mark. The cost is the last known
  limitation above.
- **No control for the launcher after launch, and no switch between kinds.**
  The owner ruled that the launcher can't change the session's mode, wait on,
  stop or retire it or change its authority, and that a running session can't
  be turned from one kind into the other. A launcher that should have kept
  control, or a session started as the wrong kind, is for the future bind
  command (see Future Work).
- **Retask and resume stay open to the launcher.** The owner ruled that they
  keep working as they do now; the cost is the second known limitation above.
- **The pass-on right runs down a line of parentless successors.** The owner
  ruled that a session given the right at launch may give it on, at launch,
  to a parentless session of its own, each launch bounded by what the giver
  holds or may pass on, inside the ceiling. Whether a session may give the
  right to a child is left to whatever the simplest build gives.
- **Any dispatching session may start one.** The owner ruled that no role or
  workspace switch gates it for now; one can follow if it's misused.
- **Nothing kept only for older versions.** The work is before general
  availability, and the owner builds forward: no requirement exists only to
  keep an older niwa or older records working, apart from reading records
  with no mark as a child, which covers the sessions running now.
- **The open framing details from the brief** (how the record marks a
  parentless session, what `niwa authority check` prints, and whether koto
  changes) are requirements-level only where R7 and R9 fix the behavior; the
  encodings are settled in the design.
