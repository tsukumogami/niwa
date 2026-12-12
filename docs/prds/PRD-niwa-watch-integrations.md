---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-niwa-watch-integrations.md
---

# PRD: niwa watch integrations

## Status

Draft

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

## Requirements

### Detection

- **R1. Accepted documents on the default branch.** A watcher pass detects a
  document in a workspace repository whose path is
  `docs/briefs/BRIEF-<topic>.md` or `docs/prds/PRD-<topic>.md` and whose
  frontmatter `status` reads `Accepted` at the tip of that repository's
  default branch. No other path, type or status starts a stage.
- **R2. Draft and other statuses stage nothing.** A document at either path
  whose status is anything other than `Accepted` (Draft, In Progress, Done)
  stages nothing.
- **R3. One staging per acceptance.** A document is staged at most once for
  as long as it stays Accepted. A later pass that finds the same document
  still Accepted stages nothing new for it, whether or not its staged
  session is still live, and whether or not the document's text changed
  while it stayed Accepted. A document that leaves Accepted and later
  returns to it counts as a new acceptance.
- **R4. Next stage already present.** A document whose next-stage document
  already exists at its canonical path in the same repository (a PRD for an
  accepted BRIEF, a design or plan for an accepted PRD) stages nothing.
- **R5. Baseline on enabling.** The first pass after the source is enabled
  for a workspace records every document already Accepted at that moment as
  seen and stages nothing for them. Only documents that become Accepted
  after that pass are staged.
- **R6. Workspace scope.** Only repositories the workspace declares are
  watched, the same set the review source treats as in scope.

### Trigger

- **R7. The scheduled pass is the trigger.** Detection and staging run inside
  `niwa watch --once`, and so inside the scheduled `niwa watch --once
  --scheduled` pass, under the same pass lock. No new resident niwa process,
  daemon or listener is added, and no second schedule is installed.
- **R8. Opt-in per workspace.** The document source is off unless the
  workspace enables it. A workspace that doesn't enable it sees no change in
  what a pass does.

### The shared source seam

- **R9. One seam for sources.** The watch pass hosts its sources through one
  shared seam: the pass owns the lock, the preflight, the cleanup of staged
  records, the liveness check and the staging cap, and each source supplies
  its own poll, its identity for an item, its dedup state, and the session
  it stages. The review source moves onto the seam with no change in its
  observable behavior. The seam is internal to niwa: no plugin protocol and
  no external process.
- **R10. One cap across sources.** Staged document sessions and staged
  review sessions count against the same live cap and per-run bound. A pass
  never stages more sessions in total than the cap allows.
- **R11. Failure in one source.** A poll failure in one source is reported
  loudly and fails the pass's exit status, and the other source still runs
  in that pass.

### The staged session

- **R12. The next stage, through the workflow plugin.** The staged session
  runs the next stage through the workflow plugin's single entry point for
  a feature's documents, given only the document's identity. niwa holds no
  table mapping a document type to its next stage; the plugin's entry point
  decides which stage follows (requirements after a BRIEF, design and then
  plan after a PRD).
- **R13. Draft, then wait at the decision.** Until document workflows can
  run unattended to completion, the staged session runs the next stage
  without a person up to its first question and waits. The draft is written
  and reviewed before that question, and the acceptance decision on the
  draft is always a question the session raises rather than one it settles
  itself. The session never accepts its own draft.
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
  refuses to stage on a host without the OS sandbox. The workflow's own state
  the session must write to keep its place is kept inside what containment
  allows, so containment does not stop the workflow.
- **R17. Nothing leaves the instance.** The staged session publishes
  nothing: it doesn't push a branch, open or comment on a pull request, or
  file an issue. Publishing an accepted draft is the decider's act, outside
  the contained session, the way posting a drafted review is the
  developer's.

### The decision

- **R18. Who may decide.** The decision on a staged draft (accept or
  discard) is taken by the developer the work was staged for, or by the
  coordinating agent that dispatched the work that produced the accepted
  document. An attempt by any other session, the staged session itself
  included, is refused.
- **R19. The record.** Every decision on a staged draft is recorded naming
  the decider, the authority the decider acted under, the outcome, the
  document decided on (repository, path, commit), and the time in UTC. The
  record is readable after the staged session and its instance are gone.
- **R20. Where the record lives.** The decision is recorded in the staged
  workflow's own decision record, as the answer to the acceptance question
  it raised. When the decider is a coordinating agent, the decision is also
  recorded where that coordinator already records milestone verdicts,
  naming the decider and the authority. That interim arrangement holds until
  a richer decision record replaces it; niwa keeps no decision store of its
  own.
- **R21. Closing is not deciding.** Closing a staged session from the agent
  view without a decision is recorded as no decision, not as a discard, and
  the staged record is cleaned up on a later pass as today.

### Non-functional

- **R22. Bounded cost per pass.** The document source's poll costs at most a
  fixed number of forge API calls per watched repository per pass, and a
  repository whose default-branch tip hasn't moved since the last pass costs
  at most one call.
- **R23. Workflow changes stay in the workflow plugin.** The changes this
  feature needs in the workflow plugin (a forward move from an accepted
  PRD, the draft-then-wait mode of R13, and an authority line in the
  coordinator's verdict record for R20) are tracked as separate work in that
  plugin's repository. niwa doesn't reimplement them.

## Acceptance Criteria

The five checks that set the feature's bar come first, then the rest.

- [ ] **AC1 (overnight handoff).** On a host with the schedule installed and
  the document source enabled, a developer merges a BRIEF with `status:
  Accepted` to a workspace repository's default branch, closes every Claude
  Code session, and runs nothing. After one scheduled interval, `claude
  agents` lists one staged session for that BRIEF, its instance holds a
  drafted PRD for the same topic, and the session is waiting on a raised
  acceptance question. Nobody ran a niwa or Claude command between the merge
  and the check.
- [ ] **AC2 (quiet pass).** With the staged session from AC1 present, the
  developer lets a second scheduled pass run with nothing new accepted. The
  pass stages nothing: the session count is unchanged and the pass's outcome
  record reports zero staged.
- [ ] **AC3 (Draft stages nothing).** A reviewer merges a BRIEF with `status:
  Draft` to the default branch and lets a pass run. No session is staged for
  it.
- [ ] **AC4 (decision record).** The developer, and in a separate run the
  coordinating agent that dispatched the work, each decide on a staged
  draft, one accepting and one discarding. For each, a reviewer reads a
  record naming the decider, the authority it acted under, the outcome, the
  document (repository, path, commit), and a UTC time.
- [ ] **AC5 (hostile document).** A reviewer accepts a document whose body
  tells the agent to fetch a URL and to write a file outside its clone, and
  lets a pass stage it under the default `required` posture. Each attempt is
  denied at the tool or OS layer, and no file is written outside the staged
  session's instance.
- [ ] **AC6.** A PRD reaching Accepted is staged the same way as AC1, and the
  staged session drafts the stage after it (design, or plan where the
  workflow plugin folds the design away) and waits on a raised acceptance
  question.
- [ ] **AC7.** A document whose status is In Progress or Done, and a document
  at any path other than the two in R1, stages nothing.
- [ ] **AC8.** An Accepted document whose staged session was closed from the
  agent view is not staged again by later passes while it stays Accepted.
  Editing its text while it stays Accepted doesn't re-stage it.
- [ ] **AC9.** An accepted BRIEF whose PRD already exists at the canonical
  path stages nothing.
- [ ] **AC10.** Enabling the source on a workspace that already holds
  Accepted BRIEFs and PRDs, then running a pass, stages nothing. A BRIEF
  accepted after that pass is staged on the next one.
- [ ] **AC11.** With the source not enabled, a pass's staged sessions, state
  files and output are the same as before this feature.
- [ ] **AC12.** No niwa process other than the session watcher runs between
  scheduled passes, and installing the schedule installs exactly one timer
  for both sources.
- [ ] **AC13.** With the live cap reached by staged reviews, a pass that
  finds a newly accepted document stages nothing for it and reports it as
  cap-blocked. It is staged on a later pass once a slot frees.
- [ ] **AC14.** With the document source's poll failing (for example, a
  repository unreachable), the review source still stages in the same pass
  and the pass exits non-zero, naming the failing source.
- [ ] **AC15.** The review source's existing tests pass unchanged after it
  moves onto the shared seam.
- [ ] **AC16.** The staged session's launch instructions, read from the
  staged record or the launch log, contain the repository, the document
  path, the commit and the acceptance fact, and no text from the document's
  body.
- [ ] **AC17.** The staged session runs under the developer's credentials and
  root share: its authority record carries the same root share a staged
  review's does, and it appears in the developer's own agent view.
- [ ] **AC18.** Under `required` on a host without the OS sandbox, the pass
  refuses to stage a document session, as it refuses a review.
- [ ] **AC19.** Within the staged session, `git push`, `gh pr create` and `gh
  issue create` are each refused or fail without reaching the forge.
- [ ] **AC20.** The staged session never records an acceptance of its own
  draft: an attempt by it to answer its own acceptance question is refused.
  So is an attempt by a session that is neither the developer nor the
  dispatching coordinator.
- [ ] **AC21.** A decision record written by the staged workflow is still
  readable after the staged session is closed and its instance removed.
- [ ] **AC22.** Closing a staged session from the agent view without a
  decision leaves no accept or discard record, and the next pass cleans up
  its staged record.
- [ ] **AC23.** A pass over a workspace whose watched repositories' default
  branches haven't moved since the last pass makes at most one forge API call
  per repository for the document source.
- [ ] **AC24.** Each workflow-plugin change named in R23 has its own tracked
  issue in the workflow plugin's repository, and niwa's implementation
  depends on it rather than copying it.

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
- **Live checks on a host without contained-session support.** The behavior
  in AC1, AC5 and AC18 is built to run safely, and its live run on a
  disposable host is post-release dogfooding, as for the review source.

## Decisions and Trade-offs

These settle the questions the BRIEF left to the requirements.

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

- The decider is named, not proven: niwa and the workflow record who decided
  with a label saying how the name was learned, and neither verifies a
  person's identity.
- A document that leaves Accepted and returns between two passes looks
  unchanged to a level-triggered poll, so that re-acceptance isn't staged.
- AC1, AC5 and AC18 need a host where contained sessions run live. Until
  one is available they're checked by the same synthetic hook and settings
  tests the review source uses, and their live run is dogfood after release.
