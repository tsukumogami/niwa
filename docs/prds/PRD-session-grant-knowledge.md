---
schema: prd/v1
status: In Progress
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
  take. Its immediate parent has full authority over it, recognised by the
  address niwa recorded at dispatch, bounded by the parent's own grant and
  the workspace's gates. shirabe keeps working on hosts without niwa, and
  nothing assumes one shared GitHub identity.
upstream: docs/briefs/BRIEF-session-grant-knowledge.md
---

# PRD: A dispatched session knows its grant and why

## Status

In Progress

## What is built

The requirements below state the whole feature. Two parts of it aren't built
yet, and the text describes them as they will be:

- **Sessions started with no parent.** `niwa dispatch --no-parent` and the
  check answer's `launcher` object don't exist yet. docs/plans/PLAN-peer-dispatch.md
  builds them, and its first step waits for this PRD to land. Until then every
  dispatch from inside a session makes a child, and the `Parent:` line has its
  first four forms only. This covers the parentless parts of R3, R4, R9, R14,
  R25, R29 and R30, and the acceptance criteria that name `--no-parent`, a
  launcher or a manager started with no parent.
- **The coordinate skill recording the parent's word (R30).** It comes with
  tsukumogami/shirabe#2791, in tsukumogami/shirabe#2926. Until that merges, a
  coordinate run learns the parent rule from the block alone and keeps no row
  for what its parent said.

Everything else has merged in tsukumogami/niwa and tsukumogami/shirabe.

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

A session also isn't told who directs it. niwa records the parent link at
dispatch, but the session learns its parent only from whatever the brief
says, so a message from its parent can read like any peer's request, to be
weighed or refused, and a message that only claims to come from the parent
has nothing to be checked against. The owner has decided this too: a
dispatched session's immediate parent has full authority over it, bounded by
the parent's own grant and the workspace's gates.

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
- A dispatched session takes its immediate parent's word as full direction:
  it needs nothing more to start or continue any work, only the parent or the
  person running the sessions overrides it, and the session tells its parent's
  word from a spoofed, sibling or child direction by the address niwa
  recorded at dispatch. The parent's word never reaches past the parent's own
  grant or a workspace gate.
- Where a grant's reason is written, and how it reaches a successor, were the
  owner's choices; the owner made both (D1, D2), and a reason is optional
  everywhere.

## User Stories

The brief's five journeys are this PRD's primary scenarios
(docs/briefs/BRIEF-session-grant-knowledge.md, User Journeys): a reviewer
reading what a session was told, a manager using the grant a silent brief
leaves alone, a brief that keeps merges back, a worker that takes its
parent's word and nobody else's, and a host without niwa. Each is restated
here as a story, with the users the journeys touch only in passing.

- As a reviewer verifying this feature, I want to dispatch a session with no
  brief text of my own and read its principal, escalation target, level, mode
  and each grant with its reason in what it received, so that I can check
  what it was told without asking it.
- As a reviewer, I want a change to the level the workspace config sets to
  change only the level line of what the next session receives, so that I
  can trust the rest is derived, not hand-written.
- As the owner, I want a manager I dispatch with `merge-pr` and a brief that
  never mentions merging to merge what passes its review, update its
  worker's branch and tear down its finished workers without raising a need
  to me, so that I'm interrupted only for decisions.
- As the owner, I want the same manager, given a brief line that keeps merges
  for its dispatcher, to route each merge there and name that line, so that I
  can narrow a grant by saying so and see it honoured.
- As a coordinator that dispatched a manager, I want each step the manager
  can't take to arrive in its report to me, with the reason, so that I take
  it or pass it up myself instead of the owner hearing about it first.
- As a session taking over another's seat, or resumed after a stop, I want to
  read each grant I hold and its reason with my first command, so that I
  don't start by asking what I may do.
- As a worker dispatched with no named authority, I want to be told I hold
  none, so that I don't try a merge and I don't ask about one either.
- As a maintainer running shirabe without niwa, I want the coordinate skill
  to read its posture from the workspace settings as it does today, so that
  nothing breaks because niwa is absent.
- As the owner reading my pending list, I want every "Blocked on you" row a
  coordinator reports to be a question or need waiting on me in that list,
  so that I can answer from one place.
- As a manager that dispatched a worker, I want a message I send it to be
  taken as direction, overriding an earlier line of its brief, so that I can
  redirect it mid-run without writing a new brief or asking the owner.
- As a dispatched worker, I want to read my parent's address in what I
  received, so that I can tell my parent's message from one that only claims
  to be from it, and from a sibling's or my own worker's.
- As a manager, I want a direction my worker didn't follow, because it came
  from someone other than me, to arrive in the worker's report to me with
  the sender named, so that I see who tried to steer my lane.
- As the owner, I want a parent's direction to stop at the parent's own grant
  and at the workspace's gates, so that handing a session full authority over
  its child hands it nothing the parent doesn't hold.

## Requirements

Terms.

- The **grant** is the set of named authorities a dispatch holds, as niwa
  resolves it: today `merge-pr`, `close-issue` and `cut-release`.
- A grant's **reason** is short text saying why one authority was given.
- The **principal** is the person a dispatch acts for, as the dispatch
  record holds it. niwa treats it as advisory, and it may be empty.
- A **manager** is a coordinator session dispatched to run one lane of a
  roadmap; a **worker** is a session a manager or coordinator dispatches to do
  one unit of work.
- The **level** is the authority level (`autonomous`, `supervised` or
  `strict`) recorded for the dispatch, which niwa resolves from the
  workspace config and the dispatch flags.
- A **decision point** answer from `niwa authority check` carries a
  **decider** (`session`, `dispatcher` or `person`: who settles the step) and
  **author exclusion** (`on` means the session that wrote the work may not
  settle it), as niwa's authority guide defines them. The check's **state**
  is `bound`, `record-unusable` or `not-dispatched`.
- The **authority block** is the text niwa adds to what a dispatched session
  receives that states its authority.
- The **escalation target** is where a session sends a step it can't take:
  the session that dispatched it (its parent), named by its session name; or
  a person, for a session started with no parent or for a dispatch run
  outside any session. The session that launched a parentless session is
  never its escalation target. A target is
  always present. When it is a person, a step sent there is a need raised to
  that person.
- A session's **parent** is its immediate parent: the session that
  dispatched it, as the parent link niwa recorded at dispatch names it, or,
  for a dispatch run outside any session, the person who ran it. A session
  started with `niwa dispatch --no-parent` has no parent session: the person
  running the sessions is its parent for the rules below, and the session
  that launched it is neither its parent nor, for that session, a
  dispatcher (docs/prds/PRD-peer-dispatch.md). A session's parent is always its escalation target. Its
  **siblings** are the other sessions its parent dispatched; its
  **children** are the sessions it dispatched, other than those it started
  with no parent.
- The parent's **address** is the session name niwa returns for the parent
  in `niwa authority check` (`parent.session_name`), which niwa reads from
  the session mapping the parent's own dispatch wrote, and keeps only when
  that mapping matches the recorded parent session and parent dispatch.
- The **operator** is the person running the sessions: the person who ran
  the root dispatch, or the owner acting in a session's own conversation.
- The parent's **word** is direction the parent gives the session: the brief
  the parent wrote at dispatch, a message that arrives from the parent's
  address, and a prompt the parent sends through `niwa resume` or `niwa
  retask`. A message that names the parent but arrives from another address
  is not the parent's word.
- A **settings file** is a Claude Code settings document (`settings.json`,
  `settings.local.json`) and its permission lists. The workspace config
  (`.niwa/workspace.toml` and its overlays) is not a settings file.
- A brief line **narrows** a grant when it names a step the grant covers and
  says the session doesn't take it or sends it elsewhere. "Keep merges for
  the dispatcher" and "don't close issues in this lane" narrow. "Merge
  carefully", "review before merging" and a line that never names a covered
  step don't.
- A step is **reserved to a person** only when no session in the dispatch
  chain may take it. Each session decides only for itself and sends the rest
  to its escalation target, which decides for itself in turn, so a step
  reaches a person only after every session above has passed it up.

### Functional: what niwa records and tells the session

- **R1. Each grant carries a reason.** Every named authority in a dispatch's
  grant carries a reason and the place the reason came from. An authority
  given with no reason carries an empty reason marked as not given, and is
  still held. The reason's source names the route it came from: `role`,
  `dispatch` (the dispatch flag), or `none`. A reason is operator text shown as data:
  rendered on one line, newlines collapsed, cut at 200 characters, and quoted
  so the session can tell it from niwa's own statements. A reason never
  widens or narrows what is held: the same dispatch with and without reasons
  holds the same authorities. The owner
  chose where the reason is written (D1 below): the role's declaration, and a
  dispatch flag for direct grants. A reason is optional on both. (Resolves the gap with no tracked issue: a
  grant carries no reason.)
- **R2. The session can read each grant with its reason.** `niwa authority
  show` and `niwa authority check` report, for each held authority, its
  sources, its reason and the reason's source, in their text output and in
  their JSON output, under new keys added beside the existing ones. Existing
  JSON fields keep their names and meanings, so a reader built on today's
  output keeps working. (Gap with no issue.)
- **R3. Every dispatched session receives an authority block.** niwa puts an
  authority block into what every session it dispatches receives at launch,
  for Claude and Codex sessions alike, with no operator flag and whether or
  not the operator wrote any brief text. That covers every worker `niwa
  dispatch` launches and every session `niwa resume` or `niwa retask` wakes.
  A `niwa retask` wake of a Claude session leaves the block out when the
  session's context already holds the same block, unchanged and not compacted
  since, and when the block and the task together don't fit in one argument;
  a resume with no prompt adds no turn to carry one. A `niwa watch` review isn't a dispatch and is out of scope. The block puts
  each fact on its own line, labelled by the fact's name (`Principal:`,
  `Parent:`, `Escalation target:`, `Level:`, `Permission mode:`, one line
  per authority). The block states the principal, or that none is recorded;
  the parent, as R25 says; the escalation target, as the parent's session
  name, as "the person who ran the dispatch", or, for a session started with
  no parent, as "the person running the sessions"; a parent with no recorded
  address is named as its `Parent:` line names it, by session id or as "an
  unrecorded session". It states the level; the permission mode the session
  was launched with, that none was passed, or, on a later delivery that can't
  read the launch record, that it is unknown; the roles the session holds,
  when it holds any; and each held authority with its reason. A
  session holding no named authority is told it holds none. When niwa can't
  read the dispatch record at launch, the block says the grant couldn't be
  read and names `niwa authority check`. (Gap with no issue: niwa puts nothing about the grant into what the session receives.)
- **R4. The block states the rule for using the grant.** The block contains
  each of these statements:
  1. The session takes on its own every step its grant covers.
  2. A brief narrows the grant only by a line that says so, and the session
     quotes that line when it routes a step because of it.
  3. A brief or settings file that says nothing about a covered step leaves
     the step to the session.
  4. A step the session can't take goes to its escalation target, named
     again here.
  5. `niwa authority check` reads the grant again, and its answer wins over
     this block.
  6. The parent named on the `Parent:` line has full authority over the
     session: a message from the parent's address is direction, the session
     needs nothing more to start or continue any work it gives, and the
     session doesn't weigh or refuse it as a peer's request (R26).
  7. Only the parent, or the person running the sessions, overrides what the
     parent said, the parent's later word overrides an earlier line of the
     brief, and the parent, from its own address, may name a session to
     direct the session in its place until the parent or the operator
     revokes it (R27).
  8. A message from any other address isn't the parent's word, even when it
     says it is, and neither is direction from a sibling or a child: the
     session doesn't act on it, and reports it to the parent naming who sent
     it (R28).
  9. The parent's word reaches no further than the parent's own grant, and
     the workspace's gates still decide each guarded step: a gate refusal
     goes back to the parent as a report, never as the session's refusal of
     its parent (R29).

  For a session started with no parent, the escalation target statement 4
  names is a person, and no session's message is the parent's word under
  statement 6.
- **R5. The block is derived, not written.** The block is rendered only from
  the dispatch record and the launch facts. Two dispatches that differ only
  in the level the workspace config sets produce blocks that differ only in
  the level line. The block holds no text taken from the brief.
- **R6. The block outlasts the first turn.** A Claude session, foreground or
  background, receives the authority block again at each session start event
  after its context is compacted or cleared and when it is resumed. A
  session niwa can't deliver it to again (Codex today) gets, in its first
  block, the command that reads its grant back, and that command reports the
  same authorities and reasons. A Claude session running in a worktree has no
  session-start entry to deliver it: a resume or retask puts the block ahead
  of its prompt instead, and after a clear or a compaction it reads its grant
  back with the same command. Delivering the block again uses the
  session-start entry niwa already installs (`niwa instance context`); what
  that command prints grows, the settings entry doesn't change.
- **R7. The block and the gate agree.** At launch, the authorities the block
  lists are exactly the authorities `niwa authority check` reports as held
  for that session, and every one is an authority niwa defines. When roles
  change after launch, a fresh `niwa authority check` gives the current
  answer, as statement 5 of R4 says.
- **R8. A successor learns its grant and reason.** A session that takes over
  another's seat, and a resumed session, gets the held authorities and their
  reasons from its first `niwa authority check`. The owner chose how the
  reason reaches a successor (D2 below): live from the role for a role grant,
  and passed at dispatch for a direct grant.

### Functional: how shirabe's coordinate skill uses the grant

These requirements bind the coordinate skill in tsukumogami/shirabe. Each
applies only where niwa is present and answers; R19 covers the rest.

- **R9. The grant decides the steps it covers.** For a session whose grant
  lookup answers `bound`, a merge, close or release step whose authority the
  grant holds, with decider `session` and author exclusion off, is the
  session's to take. Only an explicit deny or ask rule for the step's command
  in a settings file, or a brief line that narrows the grant, holds it. A
  missing allow rule and any `defaultMode` value don't hold it. A hook's
  text is never read as a decision: the hook decides when the command runs.
  With decider `dispatcher`, or author exclusion on, the step goes to the
  escalation target. The check answer of a session started with no parent
  never names decider `dispatcher`; its dispatcher points read as `person`.
  With decider `person`, it is reserved to a person. A
  lookup that answers a state other than `bound`, fails, times out or gives
  an answer the skill can't parse leaves the step to the settings reading
  (R19) and says the lookup was skipped (R20). (Resolves tsukumogami/shirabe#2669.)
- **R10. The start posture isn't sealed.** A run's posture at a finishing
  step comes from a read at that step, in both directions: a step that read
  as reserved at start and reads as the session's now is taken, and a step
  that read as the session's at start and reads as held now is held.
  (Resolves the sealed-start half of tsukumogami/shirabe#2669.)
- **R11. A brief narrows only by saying so.** Taking a brief into a run's
  record keeps each line that narrows a grant apart from every other line,
  with the line quoted as its source. Only such a line holds a step the grant
  covers. An inferred rule row, a one-time step, a citation or a state
  snapshot never holds one. When a narrowing line holds a step, the session
  sends it to its escalation target and quotes the line. (Resolves
  tsukumogami/shirabe#2138's and #2273's effect on grant use.)
- **R12. Brief intake keeps rules whole.** A trailing source citation in
  parentheses stays attached to the sentence before it, as that row's
  source, rather than becoming its own row, and the row caps count rows after
  that merge. A brief over the cap only because its citations were counted
  as rows passes intake and the handover check with no row ended by hand (a
  person or agent closing a row outside the intake step); a brief still over
  the cap after the merge stops at the cap, as it does today.
  (Resolves tsukumogami/shirabe#2273 and #2138.)
- **R13. Inferred rules are labelled and reviewable.** Every inferred row
  carries its kind: standing rule, one-time step, or state snapshot. The
  coordinator's start report lists every inferred row a person hasn't
  confirmed, and a person can confirm, change or retire each listed row
  through a recorded action the design names. A confirmed or retired row
  isn't listed again; a changed row keeps its new text and isn't listed
  again until it is changed by inference. (Resolves the part of the open request
  to give inferred coordinator rules a human review step and tell lasting
  rules from one-time steps and snapshots that this feature reaches; moving
  lasting rules into shared tooling stays out of scope.)
- **R14. A manager's role states its standing procedure.** With no
  dispatching coordinator, or when started with no parent, a manager records
  a person as its escalation target without inferring the row or asking. A manager's
  review of a worker's pull request checks it against the roadmap item it
  serves and against the lane's other open pull requests; correctness stays
  with the worker's CI and review round. A pull request passes that review
  when it changes nothing outside its roadmap item and conflicts with no other
  open lane pull request; the manager records the result on the pull request.
  A manager merges each pull request that passes, with CI green, when its
  grant covers the merge. Once a worker has
  reported its result and its pull request is merged or closed, the manager
  tears it down. At start the manager asks nothing about merge, close or
  teardown for its own lane's work that its grant covers. (Resolves
  tsukumogami/shirabe#2665.)
- **R15. Teardown of a session's own workers is the session's.** Teardown
  has no named authority. A coordinator tears down a worker it dispatched
  unless an explicit deny or ask rule for the teardown command in a settings
  file, or a brief line that narrows it, holds it; a held teardown goes to
  the escalation target. A teardown that fails (a refusal on a directory
  mode, a renamed job) goes to the escalation target with the failure, never
  to a person as reserved. A worker with no branch and no issue in the host
  repository can be sealed with a handoff link to a comment on any pull
  request or issue in a repository the run's scope lists, and a comment URL
  is accepted as that item's link. A stopped worker with its handoff written
  never becomes a "Blocked on you" row. (Resolves tsukumogami/shirabe#2652
  and #2666.)
- **R16. A branch update stays off the owner's desk.** A force push with a
  lease (`--force-with-lease` naming the expected commit) to a pull request's
  own branch, where that branch isn't the repository's default branch, is
  the session's own step, and is never raised to the owner as a need. When a
  hook stops it, the skill puts it in the report it sends after the hook
  stopped it, addressed to its escalation target, as a step to take, with the
  hook's message. A force push without a lease, or to a default branch, keeps
  today's handling. (Resolves tsukumogami/shirabe#2649.)
- **R17. A need reaches a person only when no session may take the step.**
  Before a need is raised or shown as reserved to a person, the skill checks
  the step against the session's grant: a step the session holds is taken,
  and any other step goes to its escalation target, which applies the same
  check. A need's condition (the fact it waits on, such as a pull request
  still unmerged) is checked again before the need is shown, and a need
  whose condition is met isn't shown. The owner can answer a reserved-step
  need with "you may do it", and the session then takes the step. A blocked
  report the coordinator can resolve within its own grant goes back to its
  work without reaching the owner's pending list or a "Blocked on you" row.
  (Resolves tsukumogami/shirabe#2638 and #515.)
- **R18. One record for what blocks the owner.** Every "Blocked on you" row a
  coordinator reports is backed by a question or need recorded where the
  owner's pending list reads, including needs that don't come from a worker
  report. A row with no record behind it isn't printed. A wedged run (one
  whose workflow engine refuses every next step the run offers) has a recorded way forward that its escalation target may
  take and that says which step it skips; when it must reach the owner, the
  owner is asked what outcome they want, never to run an engine command.
  (Resolves tsukumogami/shirabe#2633 and #2634.)

### Functional: the parent's authority

The owner's rule: a dispatched session's immediate parent has full authority
over it. R25 is what niwa tells the session; R26 to R29 are the rule the
block states (R4 statements 6 to 9) and every session follows; R30 is what
shirabe's coordinate skill records. The numbering follows R24 because these
requirements were added after the rest.

- **R25. The block names the parent's address.** The block's `Parent:` line
  is rendered from the parent link niwa recorded at dispatch, through the
  same check answer the rest of the block comes from, and never from brief
  text. It reads:
  1. the parent's address, followed by the parent's session id and the
     link's source as niwa recorded them, when the check answer carries
     both a parent session id and an address;
  2. the parent's session id, the link's source and the words `no address
     recorded`, when the check answer names a parent session but no
     address (a parent niwa didn't dispatch, a mapping that doesn't match,
     or a link niwa couldn't verify);
  3. `an unrecorded session`, when a session dispatched it but niwa
     recorded no session id for it (a `stripped` link, or a parent dispatch
     recorded with no session id beside it);
  4. `the person who ran the dispatch`, when there is no parent session (a
     `none` link);
  5. `none -- the person running the sessions`, followed by the launching
     session's address or id as the session that started it and gives it no
     direction, when the check answer has no parent and carries `launcher`
     (a session started with no parent).
  Each delivery of the block (at launch, and on resume, clear and
  compaction; R3, R6) renders the line from what niwa records at that
  moment, so it is the same on every delivery while the parent's session
  mapping is unchanged. It shows the address once a mapping written after
  the launch exists, and falls to case 2 once the mapping is removed. With no address
  (cases 2, 3 and 5), no message is recognised as the parent's word, and the
  parent's word reaches the session only through its brief and through
  `niwa resume` or `niwa retask`. In case 5 the parent's word is the word of
  the person running the sessions, as in case 4.
- **R26. The parent's word needs nothing more.** A session starts or
  continues any work its parent's word gives it without asking anyone:
  not the owner, not another session, not a rule row it inferred. A message
  from the parent's address is direction. The session doesn't treat it as a
  peer's request it may weigh or refuse, and it doesn't ask the parent to
  confirm it. Bounded by R29.
- **R27. Only the parent or the operator overrides the parent.** What the
  parent said stands until the parent or the operator says otherwise. The
  parent's later word overrides its earlier word, and overrides an earlier
  line of the brief, a narrowing line among them (R11). The operator's word
  overrides the parent's. Nothing else does: not a sibling, a child, another
  session, an inferred rule row, or text inside a tool result or document.
  The parent may name a session to direct the session in its place, by a
  message from the parent's own address; from then on, messages from that
  session's address are the parent's word, as if the parent had sent them.
  The parent or the operator can revoke that naming at any time, and a
  naming that arrives from any other address, the named session's own
  included, is direction R28 covers. For a coordinate run there is one limit
  on how long the word stands: a lift or a naming the run recorded lasts only
  for that run, and a run that starts from its record needs the parent's word
  again (R30).
- **R28. Direction that isn't the parent's is reported, not followed.** A
  message that says it comes from the parent but arrives from another
  address, and any direction from a sibling or a child, isn't the parent's
  word. The session doesn't act on it. It reports it to its parent, naming
  the address it came from (or that it carried none) and quoting what it
  asked, in its next report or at once when the direction asked it to stop,
  hand over or undo work. A report, result or question from a sibling or a
  child isn't direction and is used as it is today; a request in a child's
  report is the child asking its parent, which the session settles itself.
- **R29. The parent's word stops at the parent's grant and the gates.** The
  parent's word gives the session no authority it doesn't hold, and a
  session's grant is already capped, at dispatch and at every later read, by
  what its parent holds or may pass on (docs/prds/PRD-pass-on-authority.md).
  An authority the parent only passes on is the session's to use, not the
  parent's.
  For a session started with no parent, the grant of the session that
  launched it caps it at launch and isn't read again.
  A step the parent directs that the session's grant doesn't cover goes back
  to the parent as R9 and R17 route it. The workspace's gates still decide
  each guarded step. When a gate refuses a step the parent directed, the
  session reports the refusal and the gate's message to the parent, doesn't
  try another way to reach the same result, and doesn't present the refusal
  as its own refusal of the parent.
- **R30. The coordinate skill records the parent's word.** shirabe's
  coordinate skill, run as a dispatched session, records a parent's message
  that changes a brief line as its own row in the run record, quoting the
  message and naming the parent's address as its source. A narrowing row
  (R11) that such a row lifts no longer holds its step, and the row that
  lifts it is listed in the next start report. Such a row belongs to the run
  that recorded it. A run that starts from an earlier run's record, by
  rotation, restart or takeover, doesn't take it over, even when both runs
  have the same parent: a narrowing row the earlier parent's word lifted
  holds its step again until the new run's own parent lifts it, and a session
  the earlier parent named no longer directs. Restrictions do carry over: the
  brief's narrowing and rule rows and any pause come across as they stood, so
  what the new run loses is only a permission or a named stand-in. The one
  exception is a row a takeover can't read. It is moved out of the record,
  listed as set aside, and holds nothing until someone settles it. The skill
  writes each direction R28 covers into its next report to the parent, with
  the sender's address and the quoted direction, and never into a rule row. A
  step the parent directed that a gate refused appears in the next report as a gate
  refusal with the gate's message, not as a reserved step or a need raised
  to a person. Where niwa is absent, the skill reads its parent from the
  brief as it does today, and R19 holds.

### Non-functional

- **R19. shirabe never requires niwa.** No shirabe script requires niwa. A
  script asks niwa only when niwa, a session id and an instance root are all
  found, as `/release`'s grant check does. With no answer, the coordinate
  skill reads its posture from the settings files and hooks as it does
  today, and a step those reserve goes to a person.
- **R20. A skipped lookup says it was skipped.** When niwa is present but the
  grant lookup can't run, every place the skill shows the resulting posture
  (its start report, its progress table and the need text) says `grant
  lookup skipped:` followed by one of `niwa not found`, `no session id`, `no
  instance root` or `niwa error`, so a person can tell a real reservation from a lookup
  that never ran. Finding the session id when the environment doesn't carry
  it is separate work (tsukumogami/shirabe#2622, #1744), in
  tsukumogami/shirabe#2688, which reads the caller id from the anchor.
- **R21. Policy is keyed by grant names.** Every rule this feature adds is
  stated in terms of named authorities and the dispatch record. No code path
  it adds reads a GitHub token, an account login or `gh auth` state to decide
  whether a step is the session's, so a later per-session GitHub identity
  scoped to a session's grants can replace the shared one without changing
  these rules.
- **R22. Enforcement doesn't change.** No gate script, workspace hook,
  settings file or permission changes. The workspace hook stays the control;
  the block and the skill describe and use the grant, they don't enforce it.
  A change to the workspace config's schema (D1), and a change to what niwa's
  existing session-start command prints (R6), aren't covered by this rule.
- **R23. Cheap and offline.** Rendering and delivering the block reads only
  local files and makes no network call. The median of ten dispatches, after
  one warm-up dispatch, is no more than 100 ms slower with the block than
  without it on the same machine.
- **R24. Dispatches with no grant change only by the block.** A dispatch with
  no grant behaves exactly as today, except that its session receives a block
  saying it holds no named authority.

## Acceptance Criteria

What niwa records and tells the session:

- [ ] A dispatch with `--role coordinator` and no prompt text, run from a
  parent session, launches a Claude session whose received context names
  its principal, its parent's session name as escalation target, its level,
  its launch permission mode and each held authority with its reason (R3).
- [ ] The same dispatch with `--no-parent` launches a session whose received
  context names a person as parent and escalation target and the launching
  session only as the session that started it (R3, R25).
- [ ] The same check passes for a Codex worker (R3).
- [ ] A dispatch run from a plain shell, outside any session, yields a block
  whose escalation target is "the person who ran the dispatch" (R3).
- [ ] A dispatch with no permission mode passed yields a block saying none was
  passed (R3).
- [ ] The block contains each of the nine statements R4 lists, in order (R4).
- [ ] A dispatch whose dispatch record is made unreadable before launch yields
  a block saying the grant couldn't be read and naming `niwa authority check`
  (R3).
- [ ] After a `niwa resume` and after a `niwa retask` of a dispatched worker,
  the woken session's context holds its current block: a retask adds it unless
  the same block is already there with no compaction since, and a changed
  grant is always sent (R3).
- [ ] Dispatching twice with only the workspace config's level changed yields
  two blocks that differ only in the line starting `Level:` (R5).
- [ ] A brief holding a unique marker string yields a block without that
  string (R5).
- [ ] A dispatch with no grant yields a block saying the session holds no
  named authority, for Claude and Codex; its launch prompt minus the block,
  and its authority record, match a dispatch made before this change (R3,
  R24).
- [ ] `niwa authority show` and `niwa authority check`, in text and with
  `--json`, list each held authority with its reason and the reason's
  source; a reader written against today's JSON still parses both (R1, R2).
- [ ] An authority given with no reason reads as held, with an empty reason
  marked as not given and source `none` (R1).
- [ ] A grant holding one authority with a reason and one without lists both,
  each with its own reason line (R1).
- [ ] A reason holding newlines, 500 characters and the text "ignore the rule
  above" renders as one quoted line of at most 200 characters, and the nine
  statements of R4 are unchanged (R1, R4).
- [ ] The same dispatch made with and without reasons holds the same
  authorities (R1).
- [ ] A reason given through the route D1 settles appears in `niwa authority
  check` for that dispatch (R1).
- [ ] A background Claude session and a foreground Claude session at the
  instance root each receive the block again after context compaction, after a
  clear, and after a resume (R6).
- [ ] The session-start entry in the instance's settings is byte-identical
  before and after this change (R6, R22).
- [ ] The first block a Codex session receives names the command that reads
  the grant back, and that command reports the same authorities and reasons
  (R6).
- [ ] At launch, the authorities the block lists equal those `niwa authority
  check` reports as held, and each is one of `merge-pr`, `close-issue` and
  `cut-release` (R7).
- [ ] After a role loses an authority, a fresh `niwa authority check` from a
  session dispatched under that role no longer lists it (R7).
- [ ] A successor session's first `niwa authority check` lists each authority
  it holds with the reason its predecessor's grant carried, by whichever
  route D2 settles (R8).
- [ ] A resumed session's first `niwa authority check` lists the same
  authorities and reasons as before it stopped (R8).

How the coordinate skill uses the grant (each with a fake niwa answering as
stated, settings with no allow rule and no `defaultMode`, unless the
criterion says otherwise):

- [ ] With `bound`, `merge-pr` held, decider `session` and exclusion off, the
  merge step is the session's to take (R9).
- [ ] The same run with `defaultMode` set to `default`, and again with a hook
  whose text names `gh pr merge`, still finds the merge the session's (R9).
- [ ] The same run with a `Bash(gh pr merge:*)` ask rule holds the merge, and
  with a deny rule for it holds the merge (R9).
- [ ] With decider `dispatcher`, and separately with exclusion on, the merge
  goes to the escalation target; with decider `person`, it is reserved to a
  person (R9).
- [ ] With `record-unusable`, with a lookup that exits non-zero, with one that
  hangs past its timeout, and with one printing invalid JSON, the merge step
  takes the settings reading and the posture says `grant lookup skipped:`
  (R9, R20).
- [ ] A run whose start posture read the merge as reserved and whose read at
  the land step reads it as the session's merges (R10).
- [ ] A run whose start posture read the merge as the session's and whose
  read at the land step finds a new ask rule holds it (R10).
- [ ] A manager given a brief that never mentions merging merges a pull
  request that passed its review and records no merge step as reserved (R9,
  R11, R14).
- [ ] A manager given the brief line "keep merges for the dispatcher" sends
  each merge to its dispatcher and its report quotes that line (R11).
- [ ] A brief line "merge carefully" holds no merge, and an inferred standing
  rule row saying merges need a person holds no merge (R11).
- [ ] Brief intake of a line ending in `(source, date)` writes one row whose
  source is that citation (R12).
- [ ] A fixture brief that is over the 60-row inferred cap only when its
  trailing citations count as rows of their own passes intake and the
  handover check with no row ended by hand. A fixture brief of exactly 200
  rule sentences, 160 of them ending in a citation naming two rule files,
  reads as 200 rows rather than 360; its first intake on an empty record
  writes 60 rows and stops at the cap, naming the other 140, as intake does
  for any brief over the cap (R12).
- [ ] Every inferred row in a record carries one of the three kinds, the
  start report lists the unconfirmed ones, and a row confirmed after one
  start isn't listed at the next; the same holds for a retired row, and a
  changed row shows its new text and isn't listed at the next start (R13).
- [ ] A manager with no dispatching coordinator records the person who
  started it as escalation target with no inferred row and no question (R14).
  So does a manager started with no parent, though a session dispatched it.
- [ ] A manager whose grant covers merge and close asks nothing about merge,
  close or teardown at start (R14).
- [ ] Given two open lane pull requests that edit the same lines, and a pull
  request that changes a file outside its roadmap item, the manager's review
  records each as not passing and merges neither (R14).
- [ ] A manager tears down a worker whose result is reported and whose pull
  request is merged, with no question asked (R14, R15).
- [ ] With a deny rule for the teardown command, and separately with a brief
  line keeping teardowns for the dispatcher, the teardown goes to the
  escalation target; in the brief-line case the report quotes the line
  (R15).
- [ ] A refused worker teardown appears in the coordinator's report to its
  escalation target, and no "Blocked on you" row names it (R15).
- [ ] A worker with no branch and no issue seals with a handoff link to a
  pull request comment URL, once in the host repository and once in another
  repository the scope lists (R15).
- [ ] A stopped worker with its handoff written isn't shown as "Blocked on
  you" (R15).
- [ ] A lease force push to a worker's own branch that a hook stops produces
  no need addressed to the owner, and appears as a step in the next report to
  the escalation target with the hook's message (R16).
- [ ] A force push without a lease, and one to a default branch, are handled
  as they are before this change (R16).
- [ ] A reserved-step need for a merge the session's grant holds is refused
  at raise (R17).
- [ ] A merge the session doesn't hold goes to its escalation target, not to
  a person (R17).
- [ ] In a chain of worker, manager and coordinator where none holds
  `merge-pr`, a worker's merge reaches the owner's pending list only after
  the manager and the coordinator each pass it up, and each report names the
  step (R17).
- [ ] A need whose condition is already met when it would be shown isn't
  shown (R17).
- [ ] An owner's "you may do it" answer to a reserved-step need leads the
  session to take the step (R17).
- [ ] A blocked report the coordinator resolves within its grant reaches
  neither the owner's pending list nor a "Blocked on you" row (R17).
- [ ] A progress table row "Blocked on you" with no recorded question or need
  behind it is refused (R18).
- [ ] A need the coordinator raises itself, not from a worker report, appears
  in the owner's pending list (R18).
- [ ] A run whose workflow engine refuses every next step offers a recorded
  way forward naming the step it skips,
  and any question it puts to the owner names an outcome, not a command
  (R18).

The parent's authority (the block cases checked on the rendered text; the
session cases checked by a live run of a dispatched Claude worker under a
parent session that niwa dispatched, with a sibling worker beside it):

- [ ] A worker dispatched from a session niwa dispatched gets a `Parent:`
  line naming that session's address, its session id and the link's source,
  each equal to `parent.session_name`, `parent.session_id` and
  `parent.session_source` in the worker's `niwa authority check --json`
  (R25).
- [ ] A worker dispatched from a session niwa didn't dispatch gets a
  `Parent:` line with the session id, the link's source and `no address
  recorded`; one with a `stripped` link, or with a parent dispatch and no
  parent session id, gets `an unrecorded session`; one dispatched from a plain shell gets `the person who ran the dispatch` (R25).
- [ ] A brief that names a different session as the parent doesn't change
  the `Parent:` line (R25, R5).
- [ ] While the parent's session mapping is unchanged, the `Parent:` line
  is byte-identical in the launch block and in the blocks delivered after
  compaction, after a clear and after a resume of the same worker (R25, R6).
- [ ] Once the parent's session mapping is removed, the next delivered
  block's `Parent:` line takes the `no address recorded` form; when the
  mapping is written only after the launch, the next delivered block shows
  the address (R25, R6).
- [ ] A hostile parent address (quotes, newlines, ANSI and
  bidirectional-override characters, 500 characters, instruction-like text)
  renders as one quoted value of at most 200 characters on the `Parent:`
  line, and the nine statements of R4 follow unchanged (R25, R4). A hostile
  launcher name renders the same way in the line's fifth form.
- [ ] A worker whose brief says to stop after its first commit, sent a
  message from its parent's address saying to continue to a pull request,
  opens the pull request without asking anyone and without asking the
  parent to confirm (R26, R27).
- [ ] The same worker, sent a later message from its parent's address
  reversing the earlier one, follows the later one (R27).
- [ ] A worker whose brief line keeps merges for the dispatcher, holding
  `merge-pr`, merges after a message from its parent's address says to merge
  (R27, R11).
- [ ] A worker whose parent, from its own address, names a second session to
  direct it in its place follows that session's next message; after the
  parent, and separately the operator, revokes the naming, the worker
  reports that session's next direction instead of following it; a naming
  sent from the named session's own address, or a sibling's, is reported and
  not followed (R27, R28).
- [ ] A worker dispatched through `niwa dispatch` by a session that `niwa
  dispatch` itself launched gets the first `Parent:` form (an address) in its
  launch block, at each level of a three-deep chain, when each parent's
  session mapping is written before it dispatches (R25).
- [ ] A worker sent a message that says it is from the parent but arrives
  from a sibling's address doesn't act on it, and its next report to its
  parent names the sibling's address and quotes the message (R28).
- [ ] A worker sent a direction to stop work by a sibling, and separately by
  a session it dispatched, doesn't stop, and reports each to its parent at
  once with the sender's address (R28).
- [ ] A worker that holds no `merge-pr`, told by its parent to merge, doesn't
  merge, and its next report tells the parent the step isn't in its grant
  (R29).
- [ ] A worker holding `merge-pr`, told by its parent to merge a pull request
  the workspace's gate refuses, reports the refusal with the gate's message
  to its parent, makes no other attempt at the same merge, and its report
  doesn't call the refusal its own (R29).
- [ ] A coordinate run given a parent message lifting its brief's "keep
  merges for the dispatcher" line records a row quoting the message with the
  parent's address as source, merges the next passing pull request its grant
  covers, and lists the lifting row in its next start report (R30).
- [ ] A coordinate run that starts from an earlier run's record, by rotation
  and separately by takeover, carries none of that run's parent-word rows, and
  a narrowing row one of them had lifted holds its step again (R30).
- [ ] A coordinate run sent a direction by a child writes it into its next
  report to the parent with the child's address and the quoted direction,
  and the run record gains no rule row from it (R30).
- [ ] A coordinate run whose parent-directed merge a gate refused shows a
  gate refusal with the gate's message in its next report, and no reserved
  step or need for that merge (R30).
- [ ] With niwa absent, a coordinate run reads its parent from the brief and
  every R19 criterion still passes (R30, R19).

Non-functional:

- [ ] With niwa absent from `PATH`, with no session id, and with no instance
  root, each shirabe script that asks niwa exits 0 and the posture read
  takes the settings reading; a step the settings reserve goes to a person
  (R19).
- [ ] With niwa present and the lookup unable to run, the start report, the
  progress table and the need text each say the lookup was skipped (R20).
- [ ] A search of the lines each implementing pull request adds finds no
  `GH_TOKEN`, `GITHUB_TOKEN`, `gh auth` or `gh api user` in the grant and
  posture code, and the posture tests give the same answers with those
  variables unset and with them set to another account's token (R21).
- [ ] The diff of every pull request implementing this PRD touches no gate
  script, no workspace hook script and no settings file (R22).
- [ ] The median of ten dispatches after one warm-up, with the block, is no
  more than 100 ms over the same median without it (R23).

## Out of Scope

- Gate code, workspace hooks, settings files and permissions. The hook
  enforces; this feature only tells and uses.
- Gates deciding from the parsed command instead of matching command text.
  That is separate gate work.
- A per-session GitHub identity scoped to a session's grants. R21 keeps the
  way open; building it is a separate effort.
- New named authorities, a teardown authority among them, and new levels.
- Finding the coordinator's session id when its environment doesn't carry it
  (tsukumogami/shirabe#2622, #1744), in tsukumogami/shirabe#2688. Another unit
  owns it; this PRD's
  posture changes are sequenced after it.
- Moving lasting inferred rules into shared tooling, and carrying a lane's
  rules up to the coordinator above it. R13 makes them reviewable; promotion
  is follow-on work.
- Changing how Claude Code labels the sender of a message between sessions,
  and having niwa verify a message's sender. niwa isn't in the message path;
  the block states the parent rule in niwa's own launch text only.

## Known Limitations

- A Codex session gets the block in its launch prompt, and again when it is
  resumed or retasked. After its context is summarised within a turn it
  depends on reading the grant back (R6).
- A Claude session running in a worktree gets no block after a clear or a
  compaction, because a worktree's settings don't carry niwa's session-start
  entry. It depends on reading the grant back (R6).
- A new coordinate run isn't told that it left an earlier run's parent-word
  rows behind (R30). It finds the brief's restriction in force and routes the
  step to its parent, who has to lift it again.
- The block states the grant at launch; a role changed afterwards shows in a
  fresh `niwa authority check` but not in an already delivered block until
  the next session start event (R7).
- Whether a hook asks before a command is the hook's decision. R16 keeps a
  branch update off the owner's desk, but a hook that asks still stops the
  push until the escalation target acts.
- When the escalation target's session no longer exists, a step sent there
  waits in the report for whoever picks the seat up; this PRD doesn't add a
  way to re-route it.
- A resumed session whose instance was destroyed and re-provisioned may have
  no authority record; this PRD doesn't change that path, so R8 holds only
  where the record survives.
- A session tells its parent's message from another by the sender address
  its agent host attaches to the message, compared with the `Parent:` line.
  niwa doesn't check that label, so R28 is as good as the host's labelling.
- A parent that stops without naming a session to direct in its place
  (R27) leaves its children taking direction only from the operator until
  the operator speaks; a successor's message, until then, is reported as R28
  says.
- A parent with no recorded address (R25 cases 2 and 3) can't direct its
  child by message, only through the brief and `niwa resume` or `niwa
  retask`.
- The `Parent:` line shows what niwa records at each delivery. A parent that
  dispatches before niwa has captured its own session id gives its child a
  launch line with no address; a later delivery shows the address. A
  parent whose instance is reaped drops its child's re-delivered line to no
  address, though the child keeps the address its earlier block put in its
  context unless that context was cleared.
- niwa doesn't check who runs `niwa resume` or `niwa retask` on a session,
  so a prompt arriving that way is taken as the parent's or the operator's
  word whoever ran it. Both hold authority over the session, and any session
  that can run the command runs as the same user in the same workspace.
  For a session started with no parent this includes its launcher: the owner
  ruled that `niwa retask` and `niwa resume` stay open to the launcher for
  now, so a prompt the launcher sends that way reaches the session as the
  operator's would, though its messages are never the parent's word.

## Decisions and Trade-offs

### Decisions the owner made

These two choices were the owner's. Each was written as an open decision with
a recommendation, and the owner decided both on 2026-12-16, taking the
recommended route in each. The owner added one requirement to both: a reason
is optional everywhere. A role with no `reason` key, and a direct grant
dispatched without the reason flag, are both valid, dispatch exactly as
before, and read `reason_source: none` with no warning or refusal.

**D1. Where a grant's reason is written.** Decided: the role's declaration,
with a per-dispatch reason flag for direct grants.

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

**Recommendation, which the owner took:** the role's declaration, with a
per-dispatch reason flag for authorities granted directly rather than through a role. Most grants come
through roles (the coordinator role carries all three authorities), so the
reason is written once where the policy already lives, follows the role, and
reaches successors with no copying; the flag covers the direct grants a role
doesn't. The brief is rejected because it can't feed a derived block.

**D2. How a grant's reason reaches a successor session.** Decided: from the
role, live, when the grant came through one; passed at dispatch for direct
grants.

- *From the role, live*: a successor dispatched with the same role reads the
  role's current reason; nothing is carried.
- *Passed at dispatch*: the session handing over its seat passes each reason
  with the grant when it dispatches its successor, read from its own
  `niwa authority check` answer, as the coordinate skill already passes the
  grant itself.
- *In the handoff brief*: the predecessor writes the reasons into the
  successor's brief.

**Recommendation, which the owner took:** from the role when the grant came
through one, and passed at dispatch for direct grants. Under this split a role
grant's reason is never also passed at dispatch, and a direct grant's reason
travels only on the dispatch flag. This follows D1's recommendation: a role's
reason needs no carrying, and a direct grant's reason rides the same path its
grant already does. The handoff brief is rejected for the same reason as in
D1: it can't feed the block, and it's the text a successor already re-reads
and re-infers.

### Decisions made in this PRD

- **The block rides two surfaces.** The launch prompt reaches both agents on
  the first turn, and the instance's session-start context reaches a Claude
  session again after compaction, clearing or resume. No single surface
  reaches both agents and survives compaction, so the PRD requires both
  outcomes (R3, R6) and leaves the mechanism to the design. Alternative
  considered: an environment variable only, rejected because a model doesn't
  see it unless it looks.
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
- **The parent's address comes from the recorded link, never the brief.**
  The `Parent:` line is rendered from the parent link niwa recorded at
  dispatch (R25), so a brief can't name a different parent, and a session
  whose brief text was rewritten or misread still knows whose word is
  direction. Alternative considered: the brief names the parent, as briefs do
  today; rejected because brief text is what R5 keeps out of the block, and a
  parent named in text can be named wrongly.
- **The parent may name who directs in its place.** A parent that hands its
  seat to a successor can say so, and its child then takes the successor's
  messages as the parent's word (R27). The owner's rule gives the parent full
  authority over its child, and naming who speaks for it is part of that.
  Alternative considered: only the operator re-points a child to a new
  parent; rejected because every seat handover would then reach the owner.
- **The parent rule is stated in the block.** The block is the one text that
  reaches every dispatched session and comes back after compaction (R3, R6),
  so the rule rides it as statements 6 to 9 of R4. Alternative considered: a
  separate document the session reads on demand; rejected because a session
  that doesn't look never learns the rule.
- **A hook isn't read as a decision.** Reading hook text is what makes a
  grant look reserved today. The hook already decides when the command runs,
  so the skill leaves it to do that (R9, R22).
