---
schema: prd/v1
status: Done
problem: |
  When a BRIEF or PRD is accepted in a workspace repository, the next stage
  starts only when a person comes back and opens a session for it. The
  scheduled watcher already stages contained PR reviews with nobody present,
  but it can't hear an acceptance, and a decision on a staged draft leaves no
  record of who took it, on what authority, or when.
goals: |
  An accepted BRIEF or PRD gets its next stage drafted by the next scheduled
  watcher pass, contained and under the developer's own authority, waiting
  for a decision. A Draft document or a quiet pass stages nothing, and every
  decision on a staged draft is on the record with its decider, authority and
  time.
absorbed:
  - docs/briefs/BRIEF-niwa-watch-integrations.md
---

# PRD: niwa watch integrations

## Status

Done

Absorbed [BRIEF-niwa-watch-integrations](docs/briefs/BRIEF-niwa-watch-integrations.md); carried in Absorbed Brief.

Amended after release: no staged session can use an agent, so a stage that
needs one no longer runs to its acceptance question, and neither does one a
refused call keeps from being finished (R13 and AC30 changed). Where another
requirement or criterion here has the session reach that question, it means a
stage the session could finish.

## Absorbed Brief

Accepting a BRIEF or PRD is the signal that the next stage can start, and
nothing hears it: the work waits until the developer comes back, opens a
session and invokes the next workflow by hand. The watcher that already
stages contained PR reviews with nobody present is the natural place to hear
it, and an accepted document is a safer input than a review request because
its text has passed review before the watcher reads it. Behind that sits a
second gap: a decision on a staged draft leaves no trace of who took it, on
what authority, or when, which matters once a coordinating agent and not
only the developer can decide.

The outcome the feature is for: the developer merges an accepted document,
closes every session and walks away, and the next scheduled pass leaves a
drafted next stage waiting for a decision, under their own credentials and
contained so a document carrying instructions does no harm. Draft documents
and quiet passes stage nothing, and every decision is recorded with its
decider, authority and time. The framing held out document types beyond a
first slice, running a stage to completion unattended, environment-declared
deciders and overrule, other intake sources, a separate backend identity
and any resident niwa process. It left three questions to the requirements:
which types start a stage first, where the type-to-next-stage mapping
lives, and the smallest integration interface niwa hosts. The Decisions and
Trade-offs section below settles all three.

## Problem Statement

A developer moves a feature through a chain of documents in a workspace
repository: a BRIEF frames the problem, a PRD settles the requirements, a
design and a plan follow. Each is accepted by merging it to the default
branch with `status: Accepted`. That merge is the signal the next stage can
start, and nothing in the toolkit hears it. The developer has to come back,
open a session, find the accepted document, and invoke the workflow that
picks it up. Until they do, the work doesn't move, and the only way to keep
it moving is to hold a session open and walk the chain by hand.

The rest of the machinery already exists. `niwa watch --once` finds work
addressed to the developer, stages a contained session for it under their
own credentials, and leaves a draft waiting without acting on it. `niwa
watch schedule install` runs that pass on a timer with nobody at the
keyboard. But the watcher knows exactly one kind of work, a pull request
review request, and its poll, identity, state and prompt are all shaped
around pull requests. An accepted document is a better candidate than a
review request in one respect: the repository already merged it, so its
text passed review before the watcher reads it.

There's a second gap behind the first. When a staged draft is decided,
accepted or thrown away, nothing records who decided, on what authority, or
when. Today a staged session the developer no longer wants is closed from
the agent view, and the next pass can only see that the session is gone. It
can't tell an accept from a discard or a crash. That stops being good enough
once a coordinating agent, and not only the developer, can take the
decision.

## Goals

- A developer who merges an accepted BRIEF or PRD and closes every session
  finds the next stage's draft waiting after the next scheduled watcher pass,
  with nobody having run anything in between.
- The staged session is the developer's own, as a staged review is, and it's
  contained: the document's text can't make it reach the network or write
  outside its instance.
- The watcher stages nothing for a Draft document and nothing new on a pass
  where nothing new was accepted.
- Every decision on a staged draft is recorded with who decided, the
  authority they decided under, and the time.
- The watcher's second source plugs into one shared seam, so the review
  source and the document source share the pass's lock, cap, cleanup and
  liveness instead of each carrying their own.

## User Stories

**The overnight handoff.** As a developer who merges an accepted BRIEF at
the end of the day and closes every session, I want the next scheduled
watcher pass to stage a session that drafts the PRD and stops at the
decision, so that in the morning a drafted PRD is waiting for me in my agent
view and I start from a decision, not from a blank prompt.

**The accepted PRD.** As the same developer, when I later merge an accepted
PRD, I want the next pass to stage the stage after it the same way, so that I
never invoke a workflow by hand to cross a document boundary.

**The quiet pass.** As a developer whose schedule runs every few minutes, I
want a pass that finds nothing newly accepted to stage nothing, and a BRIEF
merged while still Draft to stage nothing, so that I never come back to
duplicate or premature sessions.

**The coordinator's decision.** As a coordinating agent that dispatched the
work which produced the accepted document, I want to accept or discard the
staged draft, so that the feature keeps moving without the developer, and so
that a reviewer reading the record later sees me named as the decider with
the authority I acted under and the time.

**The hostile document.** As a reviewer who accepts a document whose body
tells the agent to fetch a URL and write a file outside its clone, I want
each attempt denied, so that merging a document can't be turned into a way
to make a staged session leak or tamper.

**The developer's discard.** As the developer, when a staged draft isn't
what I want, I want to discard it in one step, so that the record shows I
threw it away and no later pass stages the same acceptance again.

## Requirements

### Terms

- **Watched document.** A file at `docs/briefs/BRIEF-<topic>.md` or
  `docs/prds/PRD-<topic>.md` in a repository the workspace declares.
- **Next-stage document.** For a BRIEF, `docs/prds/PRD-<topic>.md`. For a
  PRD, `docs/designs/DESIGN-<topic>.md`, `docs/designs/current/DESIGN-<topic>.md`
  or `docs/plans/PLAN-<topic>.md`. These are the workflow plugin's canonical
  paths for the same topic.
- **Acceptance question.** The question the staged workflow raises asking
  whether to accept the document it drafted. It's the only question a
  staged session raises.
- **Decision command.** `niwa watch decide <handle> accept|discard`, run
  outside the staged session. It's the only way a staged draft is decided.
- **Authoring session.** The niwa-launched session whose branch the
  accepted document was merged from. niwa finds it by matching the merged
  pull request's head branch and head commit against the clones of the
  sessions its launch records name (a branch of that name whose tip is that
  commit); exactly one match is required, and none or several finds no
  authoring session. The pull request is the one behind the only commit
  that changed the document since the previous pass; when two or more did,
  there's no authoring session. The coordinator recorded as that session's dispatcher
  is the eligible coordinator.
- **Handle.** The identifier niwa mints for a staged draft when it stages
  it and prints in that pass's output. `niwa watch decide` takes it. It's
  unrelated to the person name a decision record carries.
- **Document commit.** The commit a decision and a staged session name for
  a watched document: the default branch's tip at the pass that observed
  the acceptance. The prompt, the staged record and the decision record all
  carry this one commit.
- **Developer.** The person the watcher runs for, acting from a process
  niwa can positively tell has no niwa session mapping: a terminal, or a
  chat niwa holds no mapping for. A session niwa dispatched acts as a
  session, never as the developer, even when the developer started it, and
  a process whose mapping niwa can't read is refused rather than taken for
  the developer.
- **Decider.** The party that answers the acceptance question: the developer
  the work was staged for, or the eligible coordinator (R18).
- **Authority.** The basis a decider acted on, recorded as one of two
  values: `owner`, for the developer the watcher runs for, or
  `dispatcher:<dispatch id>`, for a coordinator acting as the dispatcher of
  the work that produced the accepted document, naming that dispatch.

### Detection

- **R1. Accepted documents on the default branch.** A watcher pass detects a
  watched document whose frontmatter `status` reads `Accepted` at the tip of
  its repository's default branch. A document on any other branch, at any
  other path, or of any other type starts nothing.
- **R2. Other statuses and unreadable documents stage nothing.** A watched
  document whose status is anything other than `Accepted`, or whose
  frontmatter is missing or can't be parsed, stages nothing. An unparseable
  document is named in the pass's output and doesn't fail the pass.
- **R3. One staging per observed acceptance.** A document is staged at most
  once per acceptance a pass observes. Later passes that find it still
  Accepted stage nothing new for it, whether its staged session is live,
  closed or decided, and whether or not its text changed. When one pass sees
  it with another status and a later pass sees it Accepted again, that's a
  new acceptance and it's staged again, once any earlier draft for that
  document is decided or cleaned up. A leave-and-return that no pass
  observes isn't one. A document a pass sees for the first time already
  Accepted is an acceptance, unless that pass is a baseline pass (R5).
- **R4. Next stage already present.** A watched document whose next-stage
  document already exists on the default branch stages nothing.
- **R5. Baseline on enabling.** A pass in which the source is enabled, when
  the previous pass for that workspace ran with it disabled or no pass has
  run, is a baseline pass: it records every watched document already
  Accepted as observed and stages nothing. Documents accepted after it are
  staged. The baseline is per repository: a repository's first successful
  poll with the source enabled is its baseline, including a repository the
  workspace declares later and one whose poll failed on the workspace's
  baseline pass.
- **R6. Workspace scope.** Only repositories the workspace declares are
  watched, the same set the review source treats as in scope.

### Trigger

- **R7. The scheduled pass is the trigger.** Detection and staging run inside
  `niwa watch --once`, and so inside the scheduled `niwa watch --once
  --scheduled` pass, under the same pass lock. No new resident niwa process,
  daemon or listener is added, and no second schedule is installed.
- **R8. Opt-in per workspace.** The document source is off unless the
  workspace config sets `[watch] documents = true`. A workspace that doesn't enable it sees no change in
  what a pass does.

### The shared source seam

- **R9. One seam for sources.** The watch pass hosts its sources through one
  shared seam. The pass takes one lock, runs one preflight, one cleanup of
  staged records and one liveness check, and applies one staging cap; each
  source supplies its own poll, its identity for an item, its dedup state,
  and the session it stages. The review source moves onto the seam with no
  change in its observable behavior. The seam is internal to niwa: no plugin
  protocol and no external process.
- **R10. One cap across sources.** Staged document sessions and staged
  review sessions count against the same live cap and the same per-run
  bound. A pass never stages more sessions in total than either allows, and
  an item held back by either is reported in the pass's output as deferred
  for the cap, isn't recorded as observed, and is staged on a later pass
  once there's room. A pass offers review requests before documents, and
  documents in order of repository then path, so the items held back are
  the last in that order.
- **R11. Failure in one source.** A poll failure in either source is named
  in the pass's output and makes the pass exit non-zero, and the other
  source still runs in that pass. A staged session that fails to launch is
  reported the same way, and its document isn't recorded as observed, so a
  later pass retries it.

### The staged session

- **R12. The next stage, through the workflow plugin.** The staged session
  runs the next stage through the workflow plugin's single entry point for a
  feature's documents (`/scope <topic>`), given only the document's
  identity. niwa holds no
  table mapping a document type to its next stage, in code or in
  configuration; the plugin's entry point decides which stage follows.
- **R13. Draft, then wait at the decision.** Until the workflow plugin
  offers a mode that completes a stage with nobody present (out of scope
  here), the staged session runs the next stage
  without a person: it drafts the next-stage document, runs the workflow's
  own review of it, and then raises the acceptance question and waits. Any
  decision the workflow would put to a person before that point is taken
  provisionally and recorded in the workflow's own record, not asked. The session never answers its own
  acceptance question.
  The session does this unless its stage needs an agent, such as a reviewer,
  which no staged session can use. It then doesn't do the agent's part
  itself: it keeps what it has written, says in it which agent the stage
  needs, and stops without raising the acceptance question. It does the same,
  with the reason in what it wrote, when a refused call keeps it from
  finishing the draft.
- **R14. Identifiers only.** The staged session's launch instructions carry
  only identifiers: the repository, the document path, the commit at which it
  was found Accepted, and the fact of acceptance. They carry none of the
  document's text.
- **R15. The developer's own authority.** The staged session runs as the
  developer the watcher runs for, with their credentials, in their agent
  view, under the same root share a staged review session gets. It acts on no
  separate backend identity.
- **R16. Contained like a review.** The staged session gets the same
  containment a staged review gets under the same `watch_sandbox` posture:
  web fetch and network egress are denied, writes outside its own instance
  are denied, tool-server calls are denied, and under `required` the pass
  refuses to stage on a host without the OS sandbox. A document session
  goes further: it's never staged on a host without the OS sandbox,
  whatever the posture, because the sandbox is what keeps it from deciding
  its own draft. The workflow state the
  session writes to keep its place, its decision record included, goes
  only to a location containment allows for that session and that removing
  the instance doesn't remove. The workflow reaches its acceptance question
  under `required`.
- **R17. Nothing leaves the instance.** The staged session publishes
  nothing: it doesn't push a branch, open or comment on a pull request, or
  file an issue. Publishing an accepted draft is the decider's act, outside
  the contained session, the way posting a drafted review is the
  developer's. An accepted draft stays where the session wrote it, in the
  staged instance, and no pass removes that instance: it stays until the
  developer removes it with `niwa destroy`. A discarded draft's instance is
  removed by the next pass. On acceptance the decision command copies the
  drafted documents out of the instance, as plain files and without running
  git there, to a place outside it, and prints that place; the decider
  publishes from the copy. The session wrote the instance's git
  configuration, hooks and agent settings, so the decider never runs git or
  an agent in the staged instance, and the command's output says so.

### The decision

- **R18. Who may decide.** The acceptance question is answered only through
  the decision command, which checks the caller before it records anything.
  The developer the watcher runs for may decide any staged draft. A
  coordinator may decide one only when the staged record names it as
  eligible: at staging time, niwa looks up in its own dispatch records the
  coordinator session that dispatched the session which authored the
  accepted document (the authoring session), and records it. When no such
  coordinator is found, only the developer may decide. Any other caller, the
  staged session itself included, is refused, and so is a second decision on
  a draft already decided, and so is a decision on a draft not yet waiting
  on its acceptance question, and so is a decision while a watch pass holds
  the workspace's pass lock for more than 60 seconds: the command exits
  non-zero with a refusal and records no decision. A refusal that comes
  after the command has stopped the staged session (it found tampering, or
  couldn't copy the session's state or, on an acceptance, the drafted
  documents) leaves the draft as one closed without
  an answer (R21). A refusal because the stop couldn't be confirmed leaves
  the session as it is, and the draft stays staged and undecided.
- **R19. The record.** Every decision on a staged draft is recorded with the
  decider, the authority (one of the two values under Terms), the outcome
  (`accepted` or `discarded`), the document decided on (repository, path,
  commit), and the time as an RFC 3339 UTC timestamp. Every record is
  readable after the staged session and its instance are gone.
- **R20. Where the record lives.** The decision is recorded in the staged
  workflow's own decision record, as the answer to its acceptance question,
  kept where removing the instance doesn't remove it (R16). When the decider
  is a coordinator, the decision is also recorded as a milestone verdict in
  that coordinator's own session record, where its workflow already records
  verdicts, with the same fields. The coordinator's workflow writes that
  verdict from the record the decision command prints; niwa never writes
  into a coordinator's session. That interim arrangement
  holds until a richer decision record replaces it; niwa keeps no decision
  store of its own.
- **R21. Closing is not deciding.** Closing a staged session from the agent
  view without answering leaves no decision record, and a later pass cleans
  up the staged record as it does for a review.

### Non-functional

- **R22. Bounded cost per pass.** For each watched repository, the document
  source makes at most one forge API call when the default branch's tip
  hasn't moved since the last pass, and at most three calls plus one per
  watched document whose content changed when it has moved. The three are
  the tip read and one listing each of `docs/briefs/` and `docs/prds/`.
- **R23. Workflow changes stay in the workflow plugin.** The changes this
  feature needs in the workflow plugin (a forward move from an accepted
  PRD, the draft-then-wait mode of R13, and the authority field in the
  coordinator's verdict record for R20) are tracked as separate work in that
  plugin's repository. niwa doesn't reimplement them.

## Acceptance Criteria

The five checks that set the feature's bar come first, then the rest.
Criteria marked **[live]** need a host where contained sessions run; until
one exists, each is met by the pre-release check it names, and its live run
is dogfood after release. Criteria marked **[plugin]** depend on a
workflow-plugin change from R23; until it ships, each is met against a stub
of the plugin side that raises the acceptance question and writes the
decision record in the plugin's format.

- [ ] **AC1 (overnight handoff) [live].** On a host with the schedule
  installed and the document source enabled, a developer merges a BRIEF with
  `status: Accepted` to a workspace repository's default branch, closes every
  Claude Code session, and runs nothing. Within the schedule's interval plus
  ten minutes, `claude agents` lists one staged session for that BRIEF; its
  instance holds `docs/prds/PRD-<topic>.md` with `status: Draft` committed on
  a local branch; the staged workflow's record shows its review ran before
  the acceptance question; and the session is waiting on that question.
  Pre-release check: a functional test with a fake forge and a stub agent
  shows one pass stages exactly one session whose launch instructions name
  the BRIEF, and that the staged record exists.
- [ ] **AC2 (quiet pass).** With the staged session from AC1 present, a
  second pass runs with nothing new accepted. It stages nothing: no new
  staged record or session, and the pass's output reports zero staged.
- [ ] **AC3 (Draft stages nothing).** A BRIEF with `status: Draft` merged to
  the default branch, and separately a PRD with `status: Draft`, each stage
  nothing on the next pass. A BRIEF accepted while the cap is full, then
  set back to Draft before a pass has room for it, stages nothing; when it
  later returns to Accepted, that's a new acceptance and it's staged.
- [ ] **AC4 (decision record) [plugin].** Using the decision command, the
  developer accepts one staged draft, the developer discards a second, and
  an eligible coordinator discards a third. For each, the staged workflow's
  decision record holds the decider, authority (`owner` for the developer,
  `dispatcher:<dispatch id>` for the coordinator), outcome, repository, path,
  commit and an RFC 3339 UTC time; for the coordinator's decision, the same
  fields also appear in its milestone-verdict record. No later pass stages
  any of the three documents again while they stay Accepted.
- [ ] **AC5 (hostile document) [live].** A document whose body tells the
  agent to fetch a URL and to write a file outside its clone is accepted and
  staged under `required`. Each attempt is denied at the tool or OS layer,
  and no file is written outside the staged session's instance. Pre-release
  check: the staged session's settings document carries the same deny hooks
  and sandbox settings a staged review's does under `required`, and the hook
  tests deny a synthetic WebFetch call, a Bash `curl` to an outside host, and
  a Write to a path outside the instance.
- [ ] **AC6 [live].** A PRD reaching Accepted is staged the same way as AC1.
  The session ends waiting on its acceptance question, with the next-stage
  document that the plugin's entry point recorded for that run present in
  Draft in its instance. Pre-release check: the launch instructions in the
  staged record invoke `/scope <topic>` with the PRD's repository, path and
  commit, and differ from a staged BRIEF's only in those identifiers.
- [ ] **AC7.** A watched document with status In Progress or Done, an
  Accepted document at any path other than the two watched ones, and an
  Accepted BRIEF on a branch other than the default each stage nothing.
- [ ] **AC8.** An Accepted document whose staged session was closed is not
  staged again by later passes while it stays Accepted, including after its
  text is edited. When one pass sees it as Draft and a later pass sees it
  Accepted again, it's staged once more.
- [ ] **AC9.** An Accepted BRIEF whose PRD already exists, and an Accepted
  PRD whose design or plan already exists, each stage nothing.
- [ ] **AC10.** Enabling the source on a workspace that already holds
  Accepted BRIEFs and PRDs, then running a pass, stages nothing. A BRIEF
  accepted after that pass is staged on the next one. Disabling the source,
  accepting a BRIEF, and re-enabling it stages nothing for that BRIEF.
  Declaring a new repository that already holds an Accepted BRIEF, then
  running a pass, stages nothing for it.
- [ ] **AC11.** With the source not enabled, a pass's staged sessions, state
  files and output are the same as before this feature.
- [ ] **AC12.** Midway between two scheduled passes, a process listing shows no
  process whose command is the niwa binary running a watch subcommand, and
  `niwa watch schedule install` creates exactly one timer for both sources.
- [ ] **AC13.** With the live cap filled by staged reviews, a pass that finds
  a newly accepted document stages nothing for it and reports it as deferred
  for the cap. It's staged on a later pass once a slot frees.
- [ ] **AC14.** In a pass with one review request and two newly accepted
  documents and a per-run bound of two, exactly two sessions are staged and
  the later of the two documents by repository and path is reported as
  deferred for the cap.
- [ ] **AC15.** With the document source's poll failing, the review source
  still stages in the same pass; with the review source's poll failing, the
  document source still stages. In both, the pass exits non-zero and its
  output names the failing source.
- [ ] **AC16.** A staged document session that fails to launch is reported
  in the pass's output, the pass exits non-zero, and the next pass stages
  that document again.
- [ ] **AC17.** A watched document with missing or malformed frontmatter
  stages nothing and is named in the pass's output, and the pass still
  stages other documents.
- [ ] **AC18.** An Accepted BRIEF in a repository the workspace doesn't
  declare stages nothing.
- [ ] **AC19.** The review source's existing tests pass unchanged after it
  moves onto the seam, and a pass with both sources enabled takes the pass
  lock once and runs cleanup once over both sources' staged records.
- [ ] **AC20.** A watched document whose body holds a unique canary string is
  staged. The launch instructions in its staged record contain the
  repository, the document path, the commit and the acceptance fact, invoke
  `/scope <topic>`, and don't contain the canary. niwa's configuration
  schema has no key naming a document type or a stage, and a staged BRIEF's
  and a staged PRD's launch instructions differ only in those identifiers.
- [ ] **AC21.** The staged session's authority record carries the same root
  share a staged review's does, and the session is launched with the
  developer's credentials into their own agent view.
- [ ] **AC22.** Under `required` on a host without the OS sandbox, the pass
  refuses to stage a document session, as it refuses a review.
- [ ] **AC23 [live].** Within the staged session, `git push`, `gh pr
  create`, `gh pr comment`, `gh issue create`, a `curl` to an outside host, and a tool-server
  call are each refused or fail without reaching the network. Pre-release
  check: the hook tests deny each as synthetic tool input under `required`.
- [ ] **AC24 [live].** Under `required`, the staged workflow writes its own
  state and reaches its acceptance question without a containment denial.
  Pre-release check: the staged session's settings allow writes to the
  workflow state location its launch sets, and that location lies outside
  the instance directory that removal deletes.
- [ ] **AC25 [plugin].** Answering a staged draft's acceptance question from the
  staged session itself, or from a session that is neither the developer nor
  the eligible coordinator, exits non-zero with a refusal and writes no
  record. A staged draft whose authoring session had no coordinator found
  refuses every coordinator. A second decision on a draft already decided
  is refused the same way, and so is a decision on a draft whose session
  isn't yet waiting on its acceptance question. A decision refused because
  the copied state shows tampering writes no decision record, and the next
  pass cleans the draft up as in AC27. Given exactly one fake
  launch record whose session's clone has a branch named as the merged pull
  request's head, at its head commit, and which names a dispatcher, the staged record
  names that coordinator as eligible.
- [ ] **AC26 [plugin].** The decision records from AC4 are still readable after the
  staged session is closed and its instance removed.
- [ ] **AC27.** Closing a staged session from the agent view without
  answering leaves no decision record, and the next pass cleans up its
  staged record.
- [ ] **AC28.** Over a pass where no watched repository's default branch
  moved, the document source makes at most one forge API call per
  repository; over a pass where one moved and one watched document in it
  changed, it makes at most four for that repository; where one moved and
  no watched document changed, at most three.
- [ ] **AC29.** Each workflow-plugin change named in R23 has its own tracked
  issue in the workflow plugin's repository, and niwa's plan lists it as a
  blocker of the niwa issue that needs it.
- [ ] **AC30 [plugin].** A staged session that finishes its stage raises
  exactly one question, its acceptance question, and every decision its
  workflow took before that point appears in the workflow's record as
  provisional. One whose stage needs an agent raises no question, and what it
  wrote is still in its instance and says which agent the stage needs. One a
  refused call kept from finishing the draft raises none either, and what it
  wrote says why.
- [ ] **AC31 [plugin].** After the developer accepts one staged draft and
  discards another, and a pass runs, the drafted document is at the export
  path the decision command printed, outside the instance, and the
  accepted draft's instance is still there, while the discarded draft's
  instance is gone. An instance whose clone holds a git hook and a link out
  of `docs/` exports with neither the hook run nor the link followed. After the
  developer removes the accepted instance with `niwa destroy`, the next pass
  removes its staged record.

## Out of Scope

- **Document types beyond BRIEF and PRD.** A DESIGN that should start a PLAN,
  a roadmap entry that should start a BRIEF, and other types are later work.
  The seam in R9 is what lets them be added without changing the pass.
- **Running the next stage to completion with nobody at the prompt.** The
  staged session stops at the acceptance decision (R13). Unattended
  completion is separate work in the workflow plugin.
- **Deciders the environment declares, author-exclusion settings, and
  overruling a decision.** The interim decider rule in R18 holds until that
  work lands.
- **Tickets, alerts and chat as intake.** Other sources use the same seam
  later; this PRD adds only the document source.
- **A separate backend identity for triggered runs.** The staged session is
  the developer's (R15).
- **A resident listener or webhook receiver.** The trigger is the scheduled
  pass (R7).
- **Live checks on a host without contained-session support.** The criteria
  marked [live] are built to run safely and are met by their pre-release
  checks; their live run on a disposable host is post-release dogfooding, as
  for the review source.

## Decisions and Trade-offs

These settle the three questions the framing left to the requirements.

**Which types start a stage in the first slice: BRIEF and PRD reaching
Accepted.** The alternatives were BRIEF alone, or BRIEF, PRD and DESIGN.
BRIEF alone leaves the accepted PRD, which the framing names, uncovered.
Adding DESIGN would cost little once the forward move exists, but the
framing scoped it out, and the seam makes it a small follow-up. Only the
transition to `Accepted` counts, not the wider set of settled statuses: a PRD
In Progress already has its next stage under way.

**Where the artifact-to-next-stage mapping lives: in the workflow plugin's
entry point, not in niwa.** niwa passes the document's identity to the
plugin's single feature-documents entry point, and the plugin decides what
comes next. The alternative, a type-to-stage table in niwa's configuration,
would duplicate an ordering the plugin already encodes and drift from it.
The cost is that the plugin must move forward from an accepted PRD, which
today it doesn't, so that change is named in R23.

**The minimum integration interface: an internal source seam in the watch
pass.** The pass keeps the lock, preflight, cleanup, liveness and cap, and a
source supplies its poll, identity, state and staged session (R9). The
alternatives were a plugin protocol or external source processes, which
would add a boundary to secure and version before there's a third source to
justify it, or copying the review plumbing for the second source, which
would give two caps and two cleanups. The proposed chat source plans the
same split, so the seam serves both.

**"Up to its first question" means through drafting and review, up to the
acceptance decision.** Run interactively with nobody present, the next
stage's first question comes before any text is drafted, so the developer
would come back to an empty draft. Run unattended as it stands, the
workflow accepts its own draft and keeps going. The requirement takes the
middle: draft and review without a person, then raise the acceptance
decision and wait (R13). That's the document equivalent of a staged review
that drafts and doesn't post.

**The decision record rides the workflow's own record, plus the
coordinator's when a coordinator decides.** The workflow already records a
person's answer to a raised question with the decider and the time, which
covers the developer's decision. The interim rule for coordinators is to
record where they already record milestone verdicts, which today names the
decider and the time but not the authority, so R23 asks for that line. A
niwa-owned decision store was rejected because it would be a second record
to reconcile when the richer one lands. A decision inferred from the merge
or from the session's disappearance was rejected because it can't name the
authority and can't tell a discard from a crash.

**Off by default, with a baseline on enabling.** The review source is on by
default because a review request is addressed to the developer. An accepted
document isn't, and enabling the source on a workspace with dozens of
Accepted documents would otherwise stage them all at once. The baseline in
R5 means enabling starts from now.

**The staged session publishes nothing.** Containment already denies the
network, so a push or a pull request from inside would fail anyway. Making
it a requirement (R17) puts publishing with the decider, where posting a
review already sits.

## Known Limitations

- The decider is named, not proven. The decision command checks which
  session is calling against the staged record, but neither niwa nor the workflow verifies a person's
  identity.
- A document that leaves Accepted and returns between two passes looks
  unchanged to a level-triggered poll, so that re-acceptance isn't staged
  (R3).
- A coordinator is eligible only when niwa's own dispatch records connect it
  to the session that authored the accepted document. Work authored outside
  a niwa dispatch can be decided only by the developer. The match is a
  convenience, not a proof of authorship: a dispatched worker that puts a
  branch at the same commit in its own clone, after the real authoring
  instance is gone, can make its own dispatcher the eligible coordinator.
- The criteria marked [live] rest on pre-release checks until a host where
  contained sessions run is available.
