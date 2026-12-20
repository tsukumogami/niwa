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
  fits. Child dispatch is unchanged, and an older niwa reads a parentless
  session as a child.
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
  session included.
- The mark that makes a session parentless can't be dropped or added by a
  later rewrite of its record, and an older niwa reads such a session as
  holding the same or less, never more.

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
  new option, `--no-parent`, that starts the session without a parent. Without
  it, a dispatch starts a child exactly as today. The option is available to
  every caller that may dispatch; no role or workspace key restricts it.
- **R2. A parentless session records its launcher.** Its records name the
  session and dispatch that launched it, through the same link a child's
  records use, and mark the session as parentless. `niwa lineage show` names
  the launcher and says the session was started without a parent.
- **R3. The option outside any session.** Given on a dispatch run from a plain
  terminal, with no launching session, the option is accepted and the session
  is recorded the same way such a dispatch is today, with the mark recorded
  beside it. The mark changes no reader's answer there, since there is no
  launcher to stop following.
- **R3a. Chains.** A parentless session may dispatch children and parentless
  sessions of its own like any session. Its child is directed by it and
  capped by it on every read, as any child is by its dispatcher, and is not
  capped by the parentless session's launcher. A parentless session started
  by a parentless session is bounded by that one at launch only. When
  `--parent-from` names the launching session's instance, the session it names
  is the launcher.

### The launcher bounds at launch only

- **R4. Never more than the launcher may give, at launch.** A `--no-parent`
  dispatch asking for a level, named authority, role or tool server the
  launcher may not give is refused with the same refusal a child dispatch
  gets, and one that asks for something the launcher may pass on without
  holding is allowed as a child's is. With no `--level`, the session takes the
  launcher's level when that is narrower, as a child does.
- **R5. The launcher isn't read again.** After launch no read of a parentless
  session's authority (`niwa authority check`, `niwa authority show`, the
  workspace gate, a dispatch the session runs, a change a person makes to it)
  consults its launcher or anything above it. Taking an authority from the
  launcher, narrowing its level, retiring it or removing its instance leaves
  the parentless session's authority as it was. An authority given at launch
  from the launcher's pass-on right is held the same way: it doesn't end when
  the right does.
- **R5a. What bounds it after launch.** A parentless session holds what its
  record and its role as configured now give it, inside the workspace's grant
  ceiling and level ceiling as they stand at the read. An authority or pass-on
  right added to it later is held to the root share as well as the ceiling.
  These are the limits on a session a person dispatched, applied by the same
  code.
- **R6. The launch check can't be skipped.** No dispatch option, record field
  or combination of options lets a session start a parentless session without
  its launcher recorded or without the check in R4. A launcher niwa can't
  place or whose record it can't read may give nothing, as for a child. No
  option or command turns a running child into a parentless session.
- **R6a. The workspace root's records decide.** Whether a session is
  parentless is read only from the records niwa keeps at the workspace root,
  never from the session's own instance. When those records disagree, or one
  is missing or can't be read, the session reads as a child. The check in R4
  reads what the launcher may give from the root too, never from the record in
  the launcher's own instance, since no later read repeats the check. An edit
  to that instance record can't point the check at another session's root
  record either: when the root's lineage entry doesn't tie that record to the
  launcher's instance, the dispatch is refused.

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

### Compatibility and the record

- **R13. An older niwa reads it as a child.** A niwa built before this feature
  reads the records without error and treats the session as an ordinary child of
  its launcher: capped by the launcher on every read, with the launcher as its
  director. It never sees the session as holding more than this niwa does.
- **R14. Rewrites keep the mark.** Any rewrite of a session's authority record
  after launch, by this feature or any later one, keeps every field it doesn't
  own as it found it, fields added by a newer niwa included, and never adds,
  changes or removes the mark.
- **R15. Losing the mark fails narrow.** A reader that ignores the mark, or
  finds it gone from either root record, sees the session as a child, holding
  the same or less. No new field is placed where an existing reader counts
  entries as held.
- **R16. Only a person changes its authority.** `niwa authority change` run by
  the launcher on a parentless session is refused (R8). A person may add and
  remove its grants and its pass-on right and change its level, inside the
  bounds in R5a, including an authority the launcher doesn't hold.

### The option and its errors

- **R17. Dispatch option mistakes are usage errors.** Under `niwa dispatch
  --json`, each of these reports reason `usage`, names the option, and
  launches nothing: a misspelled option; a value given to `--no-parent` that
  isn't a boolean; an empty `--mcp-server` entry, an invalid server name, or
  more servers than the limit; and an empty or relative `--parent-from`
  (niwa#876).
- **R18. Options are checked before the policy.** `niwa dispatch` checks its
  own options before it reads the workspace's authority policy, so an option
  mistake is reported over a policy error.

### The dispatch skill and shirabe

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
- **R21. shirabe doesn't start a child instead.** When shirabe's worker
  dispatch is asked to start a parentless session and the host's niwa doesn't
  offer the option, it launches nothing and says the host's niwa is too old to
  start one. It never starts a child in its place.

### Authority text

- **R22. Authority text names a person.** Any text niwa gives a session about
  whom it answers to or escalates to, the authority block included, names a
  person for a parentless session and names the launcher only as the session
  that launched it, which gives it no direction. niwa draft PR #827 holds the
  requirements that block follows; the amendments they need are proposed in
  this feature's design and landed by that work's holder.

### Non-functional

- **R23. No new cost on a child dispatch.** A child dispatch writes the same
  records with the same fields as today apart from fields this feature
  defines as absent-means-child.
- **R24. Documentation.** niwa's authority guide and lineage guide describe
  parentless sessions: how to start one, that the launcher bounds it at launch
  only, what bounds it afterwards, that taking a grant from the launcher
  leaves it on parentless sessions already started and the person changes
  those directly, which commands the launcher can't run on it, and how an
  older niwa reads one.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose ceiling allows all three
named authorities and that declares no `[authority.root]`, from inside a
dispatched session (the launcher) unless it says otherwise. "The released niwa
before this feature" means the latest niwa release that doesn't carry the
option, pinned by version in the test.

Starting a parentless session and its records:

- [ ] A dispatch with `--no-parent` starts a parentless session; the same
  dispatch without it starts a child whose records match a golden fixture
  taken from the commit before this feature, apart from fields whose absence
  means child (R1, R23).
- [ ] A launcher running under a role with no named authority can start a
  parentless session (R1).
- [ ] `niwa lineage show` for the parentless session names the launching
  session and says it was started without a parent (R2).
- [ ] A `--no-parent` dispatch run from a plain terminal outside any session
  succeeds, records the mark, and `niwa authority check` for it answers
  exactly as for the same dispatch without the option (R3).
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
- [ ] No combination of `--no-parent` with `--parent-from` or any other
  dispatch option, run inside a session, produces a session holding a grant the
  launcher may not give, or one whose records name no launching session, with
  one exception: a `--no-parent` dispatch from an agent session niwa can't
  place records its launcher link as `stripped`, with no session id, and holds
  no named authority (R6).
- [ ] A launcher that edits the authority record in its own instance to add
  `cut-release`, a role or a wider level can't give any of them to a
  parentless session: the dispatch is refused as it would be without the edit.
  A `--no-parent` dispatch from a launcher that edits that record to name
  another session's dispatch is refused whatever it asks for, so a launcher
  that may not dispatch can't start one that way (R6a, R4).
- [ ] When a person takes `merge-pr` from the launcher while a `--no-parent
  --grant merge-pr` dispatch is provisioning, the dispatch is refused and its
  instance removed (R4).
- [ ] A child that writes the mark into the authority record in its own
  instance is still read as a child: its check names its dispatcher, its
  launcher can still retire it, and it loses `merge-pr` when the launcher does
  (R6a).
- [ ] With the mark removed from either root record alone, the session reads
  as a child capped by its launcher. With either root record missing or
  unreadable, it answers as a child of that launcher does with the same record
  in the same state, and never reports an authority the intact session didn't
  hold (R6a, R15).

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

Compatibility and the record:

- [ ] The released niwa before this feature reads the parentless session's
  authority record and lineage entry without error and reports the session as
  a child of its launcher. Right after launch it reports no authority this
  niwa doesn't, and after `merge-pr` is taken from the launcher it reports it
  not held while this niwa reports it held (R13).
- [ ] The released niwa before this feature reports an authority given from
  the launcher's pass-on right as not held (R13).
- [ ] A person's `niwa authority change` on a parentless session, and a resume
  and a reset of it, each leave the mark in both copies of its record and the
  session still reads as parentless; the same change on a child adds no mark
  (R14).
- [ ] A test rewrites an authority record holding the mark and a field this
  niwa doesn't know, and the result holds both byte for byte (R14).

The option, the skill and shirabe:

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
- [ ] shirabe's worker dispatch asked for a parentless session, against a stub
  niwa whose `niwa dispatch --help` doesn't list `--no-parent`, exits non-zero,
  prints that the niwa is too old to start one, and runs no dispatch (R21).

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
  it, where its questions go, and how an older niwa reads one, and no longer
  calls a dispatch run from no session "parentless"; the lineage
  guide says how `niwa lineage show` marks one (R24).

## Out of Scope

- How child sessions are capped.
- The command that changes a running session's authority, and who may give the
  right to pass on an authority a session doesn't hold. Both exist; this
  feature fixes only how they treat a parentless session (R4, R16).
- A role-level or workspace-level switch restricting who may start parentless
  sessions.
- Editing niwa draft PR #827. This feature proposes its amendments (R22).
- A session started from inside another with no launcher recorded, and turning
  an existing child into a parentless session or back.
- Naming a specific person for a parentless session to report to, other than
  the workspace's own pending list.

## Known Limitations

- Taking an authority from a session doesn't take it from the parentless
  sessions that session already started. This is accepted: a person who wants
  it gone there removes it from each with `niwa authority change`, or takes it
  from the role they share or the workspace's ceiling, which reach every
  session. `niwa lineage show` names the launcher of each.
- `niwa retask` and `niwa resume` don't check their caller today, so a
  launcher can still run either on a parentless session by name. This feature
  adds no caller check to them.
- An older niwa on the same host reads a parentless session as a child, so
  during a mixed rollout the launcher may see it in its subtree, its watcher
  may treat it as an orphan, and its authority follows the launcher's again
  for that niwa's reads.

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
  launched the session, and an older niwa would read the session as bounded by
  nothing but the ceiling. With the link kept, an older niwa sees a child, the
  narrower reading.
- **Any dispatching session may start one.** The owner ruled that no role or
  workspace switch gates it for now; one can follow if it's misused.
- **The open framing details from the brief** (how the record marks a
  parentless session, what `niwa authority check` prints, whether koto
  changes, and what shirabe does on an older niwa) are requirements-level only
  where R7, R9 and R21 fix the behavior; the encodings are settled in the
  design.
