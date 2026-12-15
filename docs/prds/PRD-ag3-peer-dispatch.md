---
schema: prd/v1
status: In Progress
problem: |
  Every session niwa dispatches becomes the child of the session that ran the
  dispatch. The one recorded parent link both caps what the new session may
  hold and makes the launcher its director: the seat its reserved steps go
  to, the session that may reconfigure, wait on or retire it, the place its
  workflow questions go and the session whose loss makes it an orphan. Work a
  person asks a session to start on the person's behalf therefore answers to
  the wrong party, and the authority block planned in niwa draft PR #827
  would tell it so in niwa's own words.
goals: |
  A session can start another as a peer. The peer reports to and asks a
  person, takes no direction from its launcher, and is still capped by its
  launcher's authority at launch and whenever it is read later. Child
  dispatch is unchanged, an older niwa reads a peer as a child, and the
  record that marks a peer can keep growing without a rewrite losing what
  another feature added.
upstream: docs/briefs/BRIEF-ag3-peer-dispatch.md
---

# PRD: Peer dispatch

## Status

In Progress

## Problem Statement

niwa records, for every session it dispatches, the session that ran the
dispatch. That parent link is read in two different senses.

In the first sense it is a cap. A dispatch never gives the new session an
authority the launcher doesn't hold, and every later read of the new
session's grant walks up the link again, so narrowing the launcher's role
narrows the new session too.

In the second sense it says who the new session reports to. `niwa authority
check` names the launcher as the session's dispatcher seat, and a step the
level leaves to a dispatcher goes there. `niwa mode set`, `niwa wait` and
`niwa retire` let the launcher act on the sessions it dispatched. The koto
dispatcher niwa sets at launch sends the new session's workflow questions to
the launcher. The session watcher treats the new session as an orphan when the
launcher's job goes away, and `niwa watch` lets the launcher decide documents
the new session stages.

A session a person asks to start work on the person's behalf needs the first
sense and none of the second. Today it gets both, so the launcher receives
questions it doesn't own and can stop or reshape work it was only asked to
start. niwa draft PR #827 will make this sharper: it puts an authority block
into every dispatched session, derived only from niwa's record, that names the
parent as the session's escalation target. A brief can't override it.

Simply not recording the launcher would remove the cap, and would give
sessions a way to start work free of their own limits.

## Goals

- A session its person asks to start work that isn't its own can start it as
  a peer, and an agent using the dispatch skill knows when to.
- A peer reports to and asks a person; no niwa reader treats its launcher as
  its director.
- A peer is capped by its launcher exactly as a child is, at launch and on
  every later read.
- Child dispatch behaves as it does today.
- The session authority record can grow under several features at once: no
  rewrite drops a field another feature added, and an older niwa reads a newer
  record as holding less, never more.

## User Stories

- As a person working through a dispatched session, I want to ask it to start
  a manager for another lane on my behalf, so that the manager reports to me
  and its questions reach my pending list rather than the session I asked.
- As a person, I want `niwa lineage show` for that manager to still name the
  session that launched it, so that I can trace where it came from.
- As the owner of a workspace, I want a peer to hold no authority its launcher
  lacks, now and after I narrow the launcher's role, so that peers aren't a way
  around the never-wider rule.
- As a launching session, I want niwa to refuse my attempts to set a peer's
  mode, wait on it, retire it or change its authority, so that I can't direct
  work I was only asked to start.
- As a coordinator, I want the workers I dispatch to stay children, so that I
  keep directing them as I do today.
- As an agent following the dispatch skill, I want it to tell me when to start
  a peer and when a child, and which dispatch profile applies, so that I pick
  the right kind without asking.
- As an agent, I want a mistyped dispatch option to fail as a usage error that
  names it, with nothing launched, so that I fix the right thing.
- As a maintainer of a gate or a skill that reads `niwa authority check`, I
  want a peer's answer to use only the words I already accept, so that my
  reader keeps working.

## Requirements

### Starting a peer

- **R1. A dispatch can start a peer.** `niwa dispatch` takes one new option
  that starts the session as a peer of the session running the dispatch.
  Without it, a dispatch starts a child exactly as today. The option is
  available to every caller that may dispatch; no role or workspace key
  restricts it.
- **R2. A peer records its launcher.** A peer's records name the session and
  dispatch that launched it, through the same parent link a child's records
  use, and mark the dispatch as a peer dispatch. `niwa lineage show` names the
  launcher and says the session was started as a peer.
- **R3. A peer dispatch from outside any session.** A peer option given on a
  dispatch run from a plain terminal, with no launching session, is accepted
  and the session is recorded the same way a parentless dispatch is today,
  with the peer mark recorded beside it. The mark changes no reader's answer
  there, since there is no launcher to stop following.
- **R3a. Peers and chains.** A peer may dispatch children and peers of its
  own like any session. A peer's child is directed by the peer and capped by
  the peer and, through it, by the peer's launcher. A peer started by a peer
  is capped by both launchers in turn. When `--parent-from` names the
  launching session's instance, the session it names is the peer's launcher.

### The cap keeps following the launcher

- **R4. A peer is never wider than its launcher at launch.** A peer dispatch
  asking for a level, named authority or tool server the launcher doesn't hold
  is refused with the same refusal a child dispatch gets.
- **R5. A peer is capped on every later read.** Every read of a peer's grant
  (`niwa authority check`, `niwa authority show`, the workspace gate, a
  dispatch the peer runs) caps it by its launcher's grant as it stands at that
  read, exactly as a child's is capped.
- **R6. No path sheds the launcher.** No dispatch option, record field or
  later command lets a session start work with no launcher recorded when it
  was run from inside a session, and none lets a recorded peer stop being
  capped by its launcher.

### The readers that mean "reports to" leave a peer alone

- **R7. The supervising seat of a peer is a person.** `niwa authority check`
  for a peer names no dispatcher and names a person as the seat its reserved
  steps go to. Every point answer that would name decider `dispatcher` for a
  child names `person` for a peer, with a source carrying the same
  no-dispatcher wording niwa already appends for a parentless session. The answer
  uses only the state, decider and author-exclusion words the workspace gate
  and shirabe accept today; the launcher is reported under a separate,
  new key that no existing reader treats as the dispatcher.
- **R8. A launcher can't direct a peer.** Run by the launcher or by any
  session above it, `niwa mode set`, `niwa wait`, `niwa retire` and any later
  command that changes a session's authority refuse a peer as not one of the
  caller's own, with today's refusal wording for a session outside the caller's
  subtree. The same commands on a child of the same launcher succeed as today.
  A person may still act on a peer as on any dispatched session.
- **R9. A peer's workflow questions go to a person.** niwa sets no koto
  dispatcher for a peer, removes any it would otherwise inherit from the
  launcher's environment, and records none, so that resume, retask and the
  session-start correction don't restore the launcher. A question the peer
  raises through shirabe reaches the person's pending list and is not
  delivered to the launcher.
- **R10. A peer isn't the launcher's orphan.** The session watcher doesn't
  treat a peer as an orphan when its launcher's job entry reads as absent
  (the condition that starts orphan handling for a child today), and doesn't
  name the launcher in any orphan request.
- **R11. A launcher doesn't decide a peer's staged documents.** `niwa watch`
  doesn't make a peer's launcher the session eligible to decide what the peer
  stages.
- **R12. Readers that must keep following the launcher do.** The cap (R4, R5),
  `niwa lineage show` (R2), principal and purpose inheritance, and listings
  that report the parent session keep reading the launcher for a peer; a
  listing that reports a parent also reports that the session is a peer.

### Compatibility and the record's growth

- **R13. An older niwa reads a peer as a child.** A niwa built before this
  feature reads a peer's records without error and treats the session as an
  ordinary child of its launcher: still capped, with the launcher as its
  director. No older reader sees a peer as holding more than the same
  dispatch as a child would.
- **R14. The authority record grows without loss.** Any rewrite of a session's
  authority record after launch, by this feature or any later one, keeps every
  field it doesn't own as it found it, including fields added by a newer niwa.
  Two features that each add a field can both rewrite the record without
  either losing the other's.
- **R15. New fields fail narrow.** Any field added to the authority record is
  defined so that a reader that ignores it sees the session as holding no
  more than with the field present. A field that would make a session hold
  more is never placed where an existing reader counts entries as held.
- **R16. A launcher can't change a peer's authority later.** When a later
  feature lets a session change the authority of sessions it dispatched, the
  caller check it uses excludes peers (R8). A person may change a peer's
  authority.

### The option and its errors

- **R17. Dispatch option mistakes are usage errors.** Under `niwa dispatch
  --json`, each of these reports reason `usage`, names the option, and
  launches nothing: a misspelled option; a malformed value for the peer
  option; an empty `--mcp-server` entry, an invalid server name, or more
  servers than the limit; and an empty or relative `--parent-from`
  (niwa#876).
- **R18. Options are checked before the policy.** `niwa dispatch` checks its
  own options before it reads the workspace's authority policy, so an option
  mistake is reported over a policy error.

### The dispatch skill and shirabe

- **R19. The skill says which kind to start.** The `/dispatch` skill tells an
  agent to start a child for work it will direct and read the result of, and
  a peer when its person asked it to start work that isn't its own, and shows
  the option for each.
- **R20. The skill names the profile choice.** The skill's launch step names
  `--profile`, says when to pass it (the session has a role the workspace
  declares a profile for) and that omitting it applies the workspace's
  default profile, if one is set (niwa#601).
- **R21. shirabe doesn't downgrade a peer to a child.** When shirabe's worker
  dispatch is asked to start a peer and the host's niwa doesn't offer the peer
  option, it launches nothing and says the host's niwa is too old to start a
  peer. It never starts a child in its place.

### Authority text for a peer

- **R22. Authority text names a person for a peer.** Any text niwa gives a
  session about whom it escalates to, including the authority block niwa draft
  PR #827 plans, names a person as a peer's escalation target and names the
  launcher only as the session that launched it. The amendments that work
  needs are proposed in this feature's design and landed by that work's
  holder. This feature delivers the line-by-line amendments in its design and
  the record and check fields the amended text is rendered from.

### Non-functional

- **R23. No new cost on a child dispatch.** A child dispatch writes the same
  records with the same fields as today apart from fields this feature
  defines as absent-means-child.
- **R24. Documentation.** niwa's authority guide and lineage guide describe
  peers: how to start one, what the launcher keeps (the cap) and loses
  (direction), and how an older niwa reads one.

## Acceptance Criteria

Each criterion runs in a throwaway workspace whose ceiling allows all three
named authorities, from inside a dispatched session (the launcher) unless it
says otherwise. "The released niwa before this feature" means the latest niwa
release that doesn't carry the peer option, pinned by version in the test.

Starting a peer and its records:

- [ ] A dispatch with the peer option starts a peer; the same dispatch without
  it starts a child whose records match a golden fixture taken from the
  commit before this feature, apart from fields whose absence means child
  (R1, R23).
- [ ] A launcher running under a role with no named authority can start a
  peer (R1).
- [ ] `niwa lineage show` for the peer names the launching session and says it
  was started as a peer (R2).
- [ ] A peer dispatch run from a plain terminal outside any session succeeds,
  records the peer mark, and `niwa authority check` for it answers exactly as
  for the same dispatch without the mark (R3).
- [ ] A peer dispatches a child: `niwa authority check` in that child names the
  peer as dispatcher, and narrowing the peer's launcher's role narrows the
  child (R3a).
- [ ] A peer started by a peer reports `merge-pr` not held when either
  launcher's role loses it (R3a, R5).

The cap:

- [ ] Peer dispatches asking for a wider level, for a named authority the
  launcher doesn't hold, and for a tool server the launcher doesn't hold are
  each refused with the refusal a child dispatch gets (R4).
- [ ] After narrowing the launcher's role to drop `merge-pr`, with no new
  dispatch: `niwa authority check --point merge-pr` and `niwa authority show`
  in the peer report it not held, the workspace gate refuses the peer's
  `gh pr merge`, and a `niwa dispatch --grant merge-pr` run by the peer is
  refused as wider than its dispatcher (R5).
- [ ] No combination of the peer option with `--parent-from` or any other
  dispatch option, run inside a session, produces a session whose records
  name no launcher; a test edits a peer's record to drop its parent ids and
  `niwa authority check` then reports the record unusable rather than
  uncapped (R6).

The readers that mean "reports to":

- [ ] Under level `supervised`, `niwa authority check` in the peer names no
  dispatcher, every point names decider `person`, and every state, decider
  and author-exclusion value is one the workspace gate and shirabe's posture
  reader accept today; a child of the same launcher names decider
  `dispatcher` (R7).
- [ ] From the launcher, and from the session that dispatched the launcher,
  `niwa mode set`, `niwa wait` and `niwa retire` on the peer are each refused
  with today's outside-the-subtree wording; each succeeds on a child the
  launcher dispatches beside it; a person at a terminal succeeds on the peer
  (R8).
- [ ] The subtree function every caller-checked command uses (today `mode
  set`, `wait` and `retire`) returns the child and not the peer for the
  launcher. The later authority-change command checks its caller through
  that function, and its tests repeat the refusal on a peer (R8, R16).
- [ ] With `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` set in the
  launcher's environment, the peer's launch record and launch environment
  hold neither, and a resume, a retask and a session start of the peer set
  neither (R9).
- [ ] A question the peer raises with `shirabe question raise` appears in
  `/shirabe:pending` run at the workspace root by a person, and the
  launcher's session receives no message about it (R9).
- [ ] A coordinator run in a peer addresses a step it can't take to a person;
  the same run in a child addresses it to its dispatcher (R7, R22).
- [ ] With the launcher's job entry removed, the session watcher reports no
  orphan for the peer and does for a child of the same launcher (R10).
- [ ] `niwa watch` doesn't name the peer's launcher as the coordinator for a
  pull request on the peer's branch, and does for a child's (R11).
- [ ] The peer's principal and purpose are inherited from the launcher as a
  child's are, and `niwa list --json` reports the launcher as parent with
  the peer mark beside it (R12).

Compatibility and the record:

- [ ] The released niwa before this feature reads the peer's authority record
  and lineage entry without error and reports the session as a child of its
  launcher holding the same grant (R13).
- [ ] A test rewrites an authority record holding two fields this niwa doesn't
  know, one placed by each of two simulated features in turn, and the result
  holds both byte for byte (R14).
- [ ] A test removes each field this feature adds from a peer's record and
  shows every reader's answer is the same as or narrower than with it (R15).

The option, the skill and shirabe:

- [ ] Each mistake R17 lists prints a `niwa.refusal/v1` document with reason
  `usage` naming the option, and no instance, record or job is created
  (R17).
- [ ] With the workspace's authority policy made invalid, a dispatch with a
  mistyped option reports the option mistake, not the policy (R18).
- [ ] The `/dispatch` skill's text says to start a child for work the agent
  will direct and read the result of and a peer when its person asked it to
  start work that isn't its own, and shows the option for each (R19).
- [ ] Manual check, recorded with the build's pull request: a fresh session
  given the skill and asked to start work "for me, not for you" starts a
  peer, and asked to start a unit it will direct starts a child, in each of
  three runs (R19).
- [ ] The skill's launch step names `--profile`, when to pass it, and that
  omitting it applies the workspace's default profile (R20).
- [ ] shirabe's worker dispatch asked for a peer, against a stub niwa whose
  `niwa dispatch --help` doesn't list the peer option, exits non-zero, prints
  that the niwa is too old to start a peer, and runs no dispatch (R21).

Text and docs:

- [ ] The design lists, line by line, the amendments niwa draft PR #827's
  requirements and plan need for a peer (R22).
- [ ] The authority guide says how to start a peer, that its launcher still
  caps it, which commands a launcher can no longer run on it, where its
  questions go, and how an older niwa reads one; the lineage guide says how
  `niwa lineage show` marks a peer (R24).

## Out of Scope

- Changing a running session's authority after launch. A later feature adds
  it; this one fixes only that a launcher can't use it on a peer (R16).
- A session passing on an authority it doesn't hold.
- A role-level or workspace-level switch restricting who may start peers.
- Editing niwa draft PR #827. This feature proposes its amendments (R22).
- A peer with no recorded launcher, or turning an existing child into a peer
  or a peer into a child after launch.
- Changing who a peer reports to after launch, or naming a specific person
  other than the workspace's own pending list.

## Known Limitations

- A peer is still capped by its launcher, so a launcher that loses an
  authority takes it from its peers too. That's intended, but it means a
  peer's authority can change because of a session that doesn't direct it.
- `niwa retask` doesn't check its caller today, so a launcher can still
  retask a peer by name. This feature doesn't add a caller check to retask.
- An older niwa on the same host reads a peer as a child, so during a mixed
  rollout the launcher may see a peer in its subtree and its watcher may
  treat it as an orphan.

## Decisions and Trade-offs

- **Keep the parent link and add a mark, rather than a second link.** A peer's
  records keep the launcher in the parent link the cap already walks, and add
  a mark that says the launcher doesn't direct it. A separate "capped by" link
  would duplicate the cap walk and give older readers a session with no parent
  at all, which they would read as parentless and so uncapped by any
  dispatcher. Keeping one link means an older niwa sees a child, the narrower
  reading.
- **Any dispatching session may start a peer.** The owner ruled that no role
  or workspace switch gates peers for now; one can follow if peers are misused.
- **The open framing details from the brief** (the option's name, how the
  record marks a peer, what `niwa authority check` prints, whether koto
  changes, and what shirabe does on an older niwa) are requirements-level
  only where R7, R9 and R21 fix the behavior; the names and encodings are
  settled in the design.
