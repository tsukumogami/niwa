---
schema: prd/v1
status: Draft
problem: |
  A session niwa dispatches with named authority isn't told what it holds or
  why. The dispatch record carries no reason for a grant, and nothing about
  the session's principal, escalation target, level, mode or grant reaches it
  at launch. shirabe's coordinate skill, the one reader that asks, caps the
  grant by settings and hook text, seals that reading at start, and turns
  brief silence into inferred rules, so a granted manager sends merges, force
  pushes and teardowns it may take to the owner.
goals: |
  Every dispatched session starts knowing who directs it, what it may do and
  why, with no operator action, and acts on the grant it holds: a brief
  narrows a grant only by saying so, and silence leaves the step to the
  session. A person is asked only for a step no session in the chain may
  take. shirabe keeps working on hosts without niwa, and nothing assumes one
  shared GitHub identity.
upstream: docs/briefs/BRIEF-session-grant-knowledge.md
---

# PRD: A dispatched session knows its grant and why

## Status

Draft

## Problem Statement

niwa lets an operator hand one dispatched session the authority to merge pull
requests (`merge-pr`), close issues (`close-issue`) or cut releases
(`cut-release`), and withhold it from another. It writes the resolved grant,
the authority level and the dispatching session into an authority record in
the dispatched instance before the worker starts. It doesn't tell the
session. The launch prompt's only niwa-written text is the keep-alive
instruction, and the instance's start-of-session context lists repositories
and worktree rules but nothing about authority. A session learns it holds a
grant only if a skill happens to run `niwa authority check`, and even then it
learns what it holds, never why: the record has no field for a reason.

The one skill that asks reads the answer the opposite way from how the
operator meant it. shirabe's coordinate skill takes the stricter of the grant
and its own reading of the settings files' permission lists and of hook text.
niwa passes the permission mode on the command line, which that reading
never sees, so a manager holding `merge-pr` still reads its merges as
reserved for a person (tsukumogami/shirabe#2669). The skill seals that
reading at the run's start and only lets later reads tighten it. Teardown has
no named authority, so it always comes out reserved. A brief is taken in
sentence by sentence as inferred standing rules, so a brief that never
mentions merging can't be told apart from one that keeps merges back
(tsukumogami/shirabe#2273, #2138).

The cost lands on the owner. Managers dispatched with merge authority ask a
person to merge every pull request, raise a lease-pinned force push to a
worker's own branch as an owner need (tsukumogami/shirabe#2649), report
refused or impossible teardowns as "Blocked on you" (tsukumogami/shirabe#2652,
#2666), send steps the coordinator could take to the owner
(tsukumogami/shirabe#2638, #515, #2634), show blocked rows the owner's own
pending list can't see (tsukumogami/shirabe#2633), and leave the owner to
restate a manager's job on every new lane (tsukumogami/shirabe#2665). It
matters now because the owner has decided which rule wins: a session acts on
the grant it holds, and a brief narrows it only by saying so. Every reader
built on the opposite rule keeps producing these interruptions until the
session is told its grant and the skill follows it.

## Goals

- The operator decides what a session may do once, at dispatch, and that
  decision reaches the session: it starts knowing its principal, the session
  it escalates to, its authority level, its permission mode, and each named
  authority it holds with the reason it was given, whether or not the
  operator wrote any of that into the brief.
- A session acts on what it holds without asking. A brief narrows a grant only
  by saying so, and the session names the line when it routes a step
  elsewhere because of it. Silence in a brief or a settings file leaves the
  step to the session.
- The owner is asked only for a step no session in the chain may take, and
  what they're told they're blocking matches what their pending list shows.
- Where a grant's reason is written, and how it reaches a successor, stay the
  owner's choices; everything else here is specified without them.

## User Stories

The brief's four journeys are this PRD's primary scenarios
(docs/briefs/BRIEF-session-grant-knowledge.md, User Journeys): a reviewer
reading what a session was told, a manager using the grant a silent brief
leaves alone, a brief that keeps merges back, and a host without niwa. Each
is restated here as a story.

- As a reviewer verifying this feature, I want to dispatch a session with no
  brief text of my own and read its principal, escalation target, level, mode
  and each grant with its reason in what it received, so that I can check
  what it was told without asking it.
- As a reviewer, I want a change to the workspace's level to change only the
  level line of what the next session receives, so that I can trust the
  rest is derived, not hand-written.
- As the owner, I want a manager I dispatch with `merge-pr` and a brief that
  never mentions merging to merge what passes its review, update its
  worker's branch and tear down its finished workers without raising a need
  to me, so that I'm interrupted only for decisions.
- As the owner, I want the same manager, given a brief line that keeps merges
  for its dispatcher, to route each merge there and name that line, so that I
  can narrow a grant by saying so and see it honoured.
- As a maintainer running shirabe without niwa, I want the coordinate skill
  to read its posture from the workspace settings as it does today, so that
  nothing breaks because niwa is absent.
- As the owner reading my pending list, I want every "Blocked on you" row a
  coordinator reports to be a question or need waiting on me in that list,
  so that I can answer from one place.

## Requirements

Terms. The **grant** is the set of named authorities a dispatch holds, as
niwa resolves it. A grant's **reason** is short text saying why the
authority was given. The **authority block** is the text niwa adds to what a
dispatched session receives that states its authority. The **escalation
target** is the session that dispatched this one (its parent), or the person
who ran the dispatch when it ran outside any session. A brief line
**narrows** a grant when it names a step the grant covers and says the
session doesn't take it or sends it elsewhere. A step is **reserved to a
person** only when no session in the dispatch chain may take it.

### Functional: what niwa records and tells the session

- **R1. Each grant carries a reason.** Every named authority in a dispatch's
  grant carries a reason and the place the reason came from. A grant with
  no reason given carries an empty reason and says so; it is still held. The
  reason never widens or narrows what is held. Where the reason is written
  is the owner's choice (D1 below); this requirement holds whichever way it
  is settled. (Resolves the gap with no tracked issue: a grant carries no
  reason.)
- **R2. The session can read each grant with its reason.** `niwa authority
  show` and `niwa authority check` report, for each held authority, its
  sources and its reason, in text and in their JSON forms. Adding the reason
  doesn't change the meaning of any existing field, so readers built on
  today's output keep working. (Gap with no issue.)
- **R3. Every dispatched session receives an authority block.** niwa puts an
  authority block into what every session it dispatches receives at launch,
  for Claude and Codex sessions alike, with no operator flag and whether or
  not the operator wrote any brief text. The block states: the principal;
  the escalation target, named so the session can address it; the
  authority level; the permission mode the session was launched with (or
  that none was passed); and each held authority with its reason. A session
  holding no named authority is told so. (Gap with no issue: niwa puts
  nothing about the grant into what the session receives.)
- **R4. The block states the rule for using the grant.** The block tells the
  session, in plain words, that it takes on its own every step its grant
  covers; that a brief narrows the grant only by a line that says so, which
  the session names when it acts on it; that a brief or settings file silent
  on a covered step leaves the step to the session; and that a step it can't
  take goes to its escalation target, not to a person, unless it has no
  escalation target. It tells the session how to read its grant again
  (`niwa authority check`) and that a fresh read wins over the block.
- **R5. The block is derived, not written.** The block is rendered only from
  the dispatch record and launch facts. Two dispatches that differ only in
  the workspace's level produce blocks that differ only in the level line.
  The block holds no text taken from the brief.
- **R6. The block outlasts the first turn.** A Claude session whose context
  is compacted, cleared or resumed receives the authority block again. A
  session for which niwa can't deliver it again (Codex today) is told in the
  first block how to read its grant back, and reading it back gives the same
  facts.
- **R7. The block and the gate agree.** Every authority the block says is
  held is one the workspace gate would find held through the same lookup at
  that moment, and the block never names an authority niwa doesn't define.
  When roles change after launch, a fresh `niwa authority check` is the
  answer and the block says so (R4).
- **R8. A successor learns its grant and reason.** A session that takes over
  another's seat, and a resumed session, can read each grant it holds with
  its reason from its first command. How the reason reaches a successor is
  the owner's choice (D2 below); this requirement holds whichever way it is
  settled.

### Functional: how shirabe's coordinate skill uses the grant

These requirements bind the coordinate skill in tsukumogami/shirabe. Each
applies only where niwa is present and answers; R19 covers the rest.

- **R9. The grant is authoritative for the steps it covers.** For a session
  whose grant lookup answers `bound`, a merge, close or release step whose
  authority the grant holds, with decider `session` and author exclusion
  off, reads as the session's to take. Only an explicit deny or ask rule in
  a settings file, or a brief line that narrows the grant, overrides it. A
  missing allow rule, a `defaultMode` other than bypass, and a hook whose
  text merely mentions the step's command are not decisions and don't
  override it. (Resolves tsukumogami/shirabe#2669.)
- **R10. The start posture isn't sealed.** A run's posture at a finishing
  step comes from a read at that step. A posture captured at the run's start
  never makes a later step stricter than the fresh read. (Resolves the
  sealed-start half of tsukumogami/shirabe#2669.)
- **R11. A brief narrows only by saying so.** Taking a brief into a run's
  record keeps each line that narrows a grant apart from every other line,
  with the line quoted as its source. Only such a line holds a step the grant
  covers. An inferred rule row, a one-time step, a citation or a snapshot
  never holds one. When a narrowing line holds a step, the session routes it
  to its escalation target and names the line. (Resolves
  tsukumogami/shirabe#2138's and #2273's effect on grant use.)
- **R12. Brief intake keeps rules whole.** A trailing source citation stays
  attached to the sentence before it, as that row's source, rather than
  becoming its own row. A director-sized brief whose rules mostly cite rule
  files passes intake and the handover check without rows ended by hand.
  (Resolves tsukumogami/shirabe#2273 and #2138.)
- **R13. Inferred rules are labelled and reviewable.** Every inferred row
  carries its kind (standing rule, one-time step, or state snapshot), and
  the coordinator's start report lists inferred rows a person hasn't
  confirmed, so a person can confirm, change or retire them in one pass.
  (Resolves the part of the open request to give inferred coordinator rules
  a human review step and tell lasting rules from one-time steps and
  snapshots that this feature reaches; moving lasting rules into shared
  tooling stays out of scope.)
- **R14. A manager's role states its standing procedure.** With no
  dispatching coordinator, a manager reports to the person who started it,
  without inferring the row or asking. A manager reviews its workers' pull
  requests for alignment with the roadmap and with each other, not for
  correctness, and merges each one that passes when its grant covers the
  merge. It tears down each worker it dispatched once that worker's work is
  done. It isn't asked about merge, close or teardown for its own lane's
  work when its grant covers them. (Resolves tsukumogami/shirabe#2665.)
- **R15. Teardown of a session's own workers is the session's.** Teardown
  has no named authority. A coordinator tears down a worker it dispatched
  unless an explicit deny or ask rule covers the teardown command or a brief
  line narrows it. A teardown that fails (a refusal on a directory mode, a
  renamed job) goes to the coordinator's escalation target with the failure,
  never to a person as "reserved". A worker with no branch and no issue in
  the host repository can be sealed with a handoff link to a comment on any
  pull request or issue in scope, and a comment URL is accepted as that
  item's link. A stopped worker with its handoff written never becomes a
  "Blocked on you" row. (Resolves tsukumogami/shirabe#2652 and #2666.)
- **R16. A routine branch update never becomes an owner need.** A
  lease-pinned force push to a pull request's own non-default branch is
  routine for the work in flight. The skill never raises it to the owner.
  When a hook stops it, the skill records it as an item for the escalation
  target, not as an urgent need. (Resolves tsukumogami/shirabe#2649.)
- **R17. A need reaches a person only when no session may take the step.**
  Before a need is raised or shown as reserved to a person, the skill checks
  the step against the session's grant and its escalation target: a step the
  session holds is taken, and a step its escalation target may take goes
  there. A need's condition is checked again before it is shown, and a met
  need isn't shown. The owner can answer a reserved-step need with "you may
  do it". A blocked report the coordinator can resolve within its own grant
  returns to its work without passing through the person-facing surface.
  (Resolves tsukumogami/shirabe#2638 and #515.)
- **R18. One record for what blocks the owner.** Every "Blocked on you" row a
  coordinator reports is backed by a question or need recorded where the
  owner's pending list reads, including needs that don't come from a worker
  report. A row with no record behind it isn't printed. A run the workflow
  itself wedged has a recorded way forward its escalation target may take,
  which says what it skips; when it must reach the owner, the owner is asked
  for the intent, not an engine command. (Resolves
  tsukumogami/shirabe#2633 and #2634.)

### Non-functional

- **R19. shirabe never requires niwa.** No shirabe script requires niwa. A
  script asks niwa only when niwa, a session id and an instance root are all
  found, as `/release`'s grant check does. With no answer, the coordinate
  skill reads its posture from the workspace settings and hooks as it does
  today, and a step those reserve goes to a person.
- **R20. A skipped lookup says it was skipped.** When the grant lookup can't
  run on a host where niwa is present, the skill says so wherever it shows
  the resulting posture, so a person can tell a real reservation from a
  lookup that never ran. Finding the session id when the environment doesn't
  carry it is separate work (tsukumogami/shirabe#2622, #1744).
- **R21. Policy is keyed by grant names.** Every rule this feature adds is
  stated in terms of named authorities and the dispatch record. Nothing
  assumes one shared GitHub token or account, so a later per-session GitHub
  identity scoped to a session's grants can replace the shared one without
  changing these rules.
- **R22. Enforcement doesn't change.** No gate, workspace hook, settings file
  or permission changes. The workspace hook stays the control; the block and
  the skill describe and use the grant, they don't enforce it.
- **R23. Cheap and offline.** Rendering and delivering the block reads only
  local files, makes no network call, and adds no more than 100 ms to a
  dispatch or a session start on a machine where `niwa authority show`
  already runs.
- **R24. Workspaces that grant nothing see nothing new but the block.** A
  dispatch with no grant behaves exactly as today, except that its session
  receives a block saying it holds no named authority.

## Acceptance Criteria

- [ ] A dispatch with `--role coordinator` and no prompt text launches a
  session whose received context contains its principal, its parent session
  as escalation target, its level, its launch permission mode and each held
  authority with its reason (R3).
- [ ] The same check passes for a Codex worker (R3).
- [ ] Dispatching twice with only the workspace level changed yields two
  blocks that differ only in the level line (R5).
- [ ] A dispatch with no grant yields a block saying the session holds no
  named authority, and nothing else about the session changes (R3, R24).
- [ ] `niwa authority show --json` and `niwa authority check --json` list
  each held authority with a reason and its source; a JSON reader written
  against today's output still parses both (R1, R2).
- [ ] An authority granted with no reason reads as held, with an empty
  reason marked as not given (R1).
- [ ] A Claude session whose context is compacted receives the block again
  at its next session start event (R6).
- [ ] The first block a Codex session receives names the command that reads
  the grant back, and that command reports the same authorities and reasons
  (R6).
- [ ] After a role loses an authority, a fresh `niwa authority check` from a
  session dispatched under that role no longer lists it, and the block's text
  says a fresh read wins (R4, R7).
- [ ] A session that takes over a seat reads each held authority with its
  reason from its first command, by whichever route D2 settles (R8).
- [ ] The block contains no text from the brief: a brief holding a unique
  marker string yields a block without it (R5).
- [ ] With a fake niwa answering `bound` with `merge-pr` held, decider
  `session`, exclusion off, and settings with no allow rule and
  `defaultMode` unset, the coordinate skill's merge step reads as the
  session's to take (R9).
- [ ] The same run with an explicit `Bash(gh pr merge:*)` ask rule holds the
  merge (R9).
- [ ] A run whose start posture read `confirm` for merge, and whose fresh
  read at the land step reads permit, merges (R10).
- [ ] A manager given a brief that never mentions merging merges a pull
  request that passed its review and records no merge step as reserved (R9,
  R11, R14).
- [ ] A manager given the brief line "keep merges for the dispatcher" routes
  each merge to its dispatcher and its report quotes that line (R11).
- [ ] Brief intake of a line ending in `(source, date)` writes one row whose
  source is that citation (R12).
- [ ] A seeded director brief of about 200 rule sentences, most citing two
  rule files, passes intake and the handover check with no rows ended by
  hand (R12).
- [ ] Every inferred row in a record carries a kind, and the start report
  lists the unconfirmed ones (R13).
- [ ] A manager with no dispatching coordinator records its reports-to as
  the person who started it with no inferred row and no question (R14).
- [ ] A manager whose grant covers merge, close and teardown is asked about
  none of them at start (R14).
- [ ] A refused worker teardown appears in the coordinator's report to its
  escalation target, and no "Blocked on you" row names it (R15).
- [ ] A verdict-only worker seals with a handoff link to a pull request
  comment URL in another in-scope repository (R15).
- [ ] A lease-pinned force push to a worker's own branch that a hook stops
  produces no need addressed to the owner (R16).
- [ ] A reserved-step need for a merge the session's grant holds is refused
  at raise (R17).
- [ ] A need whose condition is already met when it would be shown isn't
  shown (R17).
- [ ] A blocked report the coordinator resolves within its grant returns to
  the hub without a person-facing surface entry (R17).
- [ ] A progress table row "Blocked on you" with no recorded question or need
  behind it is refused (R18).
- [ ] On a host with shirabe and koto and no niwa, the coordinate skill's
  posture read finishes and reads its posture from the settings and hooks
  (R19).
- [ ] A posture shown after a skipped lookup says the lookup was skipped
  (R20).
- [ ] A search of the changes finds no shirabe script that exits or fails
  when niwa is missing (R19).
- [ ] No gate script, workspace hook or settings file is changed by any pull
  request that implements this PRD (R22).
- [ ] Dispatch with the block adds no more than 100 ms over dispatch without
  it, measured over ten runs on the same machine (R23).

## Out of Scope

- Gate code, workspace hooks, workspace settings and permissions. The hook
  enforces; this feature only tells and uses.
- Gates deciding from the parsed command instead of matching command text.
  That is separate gate work.
- A per-session GitHub identity scoped to a session's grants. R21 keeps the
  way open; building it is a separate effort.
- New named authorities, a teardown authority among them, and new levels.
- Finding the coordinator's session id when its environment doesn't carry it
  (tsukumogami/shirabe#2622, #1744). Another unit owns it; this PRD's
  posture changes are sequenced after it.
- Moving lasting inferred rules into shared tooling, and carrying a lane's
  rules up to the coordinator above it. R13 makes them reviewable; promotion
  is follow-on work.
- Settling where a grant's reason is written and how it reaches a successor
  (D1, D2). This PRD recommends; the owner decides.

## Known Limitations

- A Codex session gets the block once, in its launch prompt. After its
  context is summarised it depends on reading the grant back (R6).
- The block states the grant at launch; a role changed afterwards shows in a
  fresh `niwa authority check` but not in an already delivered block until
  the next session start event (R7).
- Whether a hook asks before a command is the hook's decision. R16 keeps a
  routine force push off the owner's desk, but a hook that asks still stops
  the push until its escalation target acts.
- A resumed session whose instance was destroyed and re-provisioned may have
  no authority record; this PRD doesn't change that path, so R8 holds only
  where the record survives.

## Decisions and Trade-offs

### Open decisions the owner makes

These two choices are the owner's. Each is written as an open decision with a
recommendation; nothing in this PRD settles either, and the requirements
above hold whichever way each is decided.

**D1. Where a grant's reason is written.** Open.

- *A dispatch flag*: the dispatcher passes a reason with each `--grant` or
  `--role`. Every dispatch can say why, but every dispatcher (people and the
  coordinate skill) has to write one each time, and a successor's dispatcher
  has to copy it.
- *The role's declaration*: each role in the workspace config carries the
  reason its authorities are given. It's written once, reviewed with the
  workspace config, and follows role changes the way grants already do. A
  direct `--grant` outside any role has no reason unless a flag is added too,
  and older niwa versions refuse a role table holding a key they don't know,
  so the workspace config would need a newer niwa before it can use one.
- *The brief*: the reason lives in the brief's text. Nothing new in niwa, but
  niwa doesn't parse briefs, so the block (R5) can't carry it, and brief text
  is exactly what sessions misread today.

**Recommendation:** the role's declaration, with a per-dispatch reason flag
for authorities granted directly rather than through a role. Most grants come
through roles (the coordinator role carries all three authorities), so the
reason is written once where the policy already lives, follows the role, and
reaches successors with no copying; the flag covers the direct grants a role
doesn't. The brief is rejected because it can't feed a derived block.

**D2. How a grant's reason reaches a successor session.** Open.

- *From the role, live*: a successor dispatched with the same role reads the
  role's current reason; nothing is carried.
- *Passed at dispatch*: the session handing over its seat passes each reason
  with the grant when it dispatches its successor, read from its own
  `niwa authority check` answer, as the coordinate skill already passes the
  grant itself.
- *In the handoff brief*: the predecessor writes the reasons into the
  successor's brief.

**Recommendation:** from the role when the grant came through one, and passed
at dispatch for direct grants. This follows D1's recommendation: a role's
reason needs no carrying, and a direct grant's reason rides the same path its
grant already does. The handoff brief is rejected for the same reason as in
D1: it can't feed the block, and it's the text a successor already re-reads
and re-infers.

### Decisions made in this PRD

- **The block rides two surfaces.** The launch prompt reaches both agents on
  the first turn, and the instance's session-start context reaches a Claude
  session again after compaction or resume. No single surface reaches both
  agents and survives compaction, so the PRD requires both outcomes (R3, R6)
  and leaves the mechanism to the design. Alternative considered: an
  environment variable only, rejected because a model doesn't see it unless
  it looks.
- **This PRD's rule governs where shirabe's coordinator-authority PRD
  differs.** tsukumogami/shirabe's coordinator authority-settled-steps PRD
  holds a step on any record row, holds every step on a skipped lookup, and
  keeps teardown on the settings posture. The owner's rule is narrower on
  record rows (only a narrowing brief line holds, R11), separates a skipped
  lookup from a reservation (R20, and R19's fallback), and leaves a silent
  teardown to the session (R15). The plan amends that PRD rather than
  replacing it; its read-at-the-step and never-widen rules stand.
  Alternative considered: framing this feature as that PRD's ungated subset,
  rejected because that PRD reads silence as a reservation, which the owner
  ruled out.
- **Teardown follows the general rule without a new authority.** Adding a
  teardown authority would need a gate change, which is out of scope. A
  session's own workers are its to tear down under the silence rule, and an
  explicit deny or ask rule or a brief line still narrows it (R15).
- **A skipped lookup on a niwa host doesn't hold everything.** Holding every
  step when the lookup is skipped would keep today's behaviour for most
  sessions. The skill falls back to the settings reading and says the lookup
  was skipped (R19, R20); fixing the lookup is the other unit's work.
