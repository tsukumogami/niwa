---
schema: brief/v1
status: Accepted
problem: |
  When a BRIEF or PRD is accepted in a workspace repository, the next stage
  starts only when someone comes back and opens a session for it, though the
  watcher already stages PR reviews with nobody present. And when a staged
  draft is decided, nothing records who decided it, on what authority, or when.
outcome: |
  A developer merges an accepted BRIEF or PRD, closes every session, and after
  the next scheduled watcher pass finds the next stage's draft waiting for a
  decision, contained and staged under their own authority. Whoever decides on
  it is on the record with their authority and the time.
motivating_context: |
  `niwa watch --once` stages contained review sessions for pull requests, and
  scheduled passes run it with nobody at the keyboard. Review requests are the
  first source. Accepted lifecycle documents are the next one worth staging,
  and the one whose input the repository has already vetted by merging it.
---

# BRIEF: niwa watch integrations

## Status

Accepted

## Problem Statement

A developer working through a feature in a workspace repository moves it
through a chain of documents: a BRIEF frames the problem, a PRD settles the
requirements, a design or a plan follows. Each document is accepted by
merging it with an `Accepted` status. Acceptance is the signal that the next
stage can start, and today nothing hears it.

So the next stage waits for a person. The developer has to come back, open a
session, remember which document was accepted, and invoke the workflow that
picks it up. If they're busy, on another feature, or simply done for the
day, the accepted document sits on the default branch and the work doesn't
move. The only way to keep it moving is to keep a session open and walk the
chain by hand, which defeats the point of accepting a document and walking
away.

The gap is sharper because the rest of the machinery exists. `niwa watch
--once` already finds work addressed to the developer, stages a contained
session for it under their own credentials, and leaves a draft waiting
without acting on it. A scheduled pass already runs that watcher with
nobody present. Pull request reviews are the only kind of work it knows how
to find. An accepted document is a better candidate than a review request in
one respect: the repository has already merged it, so its content passed
review before the watcher ever reads it.

There's a second gap behind the first. When a draft does get staged, someone
decides whether to accept it or throw it away, and that decision leaves no
trace beyond the merge or the deleted branch. A reader later can't tell who
decided, on what authority, or when, which matters once some of the deciding
is done by a coordinating agent rather than by the developer.

## User Outcome

The developer merges an accepted BRIEF, closes every session, and goes on
with their day. The next scheduled watcher pass notices the acceptance and
stages a session for the stage that document gates. That session runs the
next stage's workflow as far as it can without a person, up to its first
question, and waits there. When the developer next opens their agent view, a
drafted PRD is sitting there, ready for a decision.

Nothing else changes about how the developer works. The staged session acts
with their own credentials, the way a staged review does, and it's
contained: the document's text can't make it fetch a URL or write outside
its own clone, so a merged document that turns out to carry instructions
does no harm. A document still in Draft stages nothing, and a pass that
finds nothing newly accepted stages nothing new, so the developer never
returns to a pile of duplicates.

When the developer, or the coordinator that dispatched the work, accepts or
discards the staged draft, the decision is recorded. A reader can later see
who made it, on what authority, and when.

## User Journeys

### The overnight handoff

A developer merges an accepted BRIEF at the end of the day and closes every
session. Overnight the scheduled watcher pass runs, sees a BRIEF whose status
moved to Accepted on the default branch, and stages a contained session that
starts the requirements stage for it. The session drafts as far as it can and
stops at its first question. In the morning the developer finds the drafted
PRD waiting in their agent view and picks up from that question.

### The accepted PRD

The same developer later merges an accepted PRD. The next pass stages the
stage after it, design or plan, the same way. The developer never invoked a
workflow by hand to cross either boundary.

### The quiet pass

A pass runs and nothing new has been accepted since the last one. It stages
nothing. Another developer merges a BRIEF that is still Draft; the pass
stages nothing for it either, because a Draft document isn't a signal that
anything downstream should start.

### The coordinator's decision

A coordinating agent dispatched the feature's work. When the staged draft is
ready, the coordinator accepts it on the developer's behalf, as the work it
was dispatched to drive. A reviewer later reads the decision record and sees
the coordinator named as the decider, the authority it acted under, and the
time.

### The hostile document

A reviewer accepts and merges a document whose body tells the agent to fetch
a URL and to write a file outside its clone. The next pass stages a session
for it. The session tries neither successfully: each attempt is denied, and
nothing lands outside the session's own instance.

## Scope Boundary

### In

- Detecting, from a scheduled watcher pass, that a BRIEF or PRD in a
  workspace repository reached Accepted on the default branch.
- Staging one contained session per newly accepted document, which runs the
  next stage's workflow up to its first question and waits.
- Not staging anything for a Draft document, and not staging a second
  session for a document already staged.
- The staged session acting under the developer's own credentials, with the
  same containment a staged review gets.
- Recording each decision on a staged draft (accept or discard) with who
  decided, on what authority, and when. Until a richer rule exists, the
  decider is the developer the work was staged for or the coordinator that
  dispatched it.
- One shared way for the watcher's sources to plug in, at its smallest, so
  review requests and accepted documents are found and staged the same way
  rather than each carrying its own plumbing.

### Out

- Document types beyond the first slice the requirements pick. A DESIGN that
  should start a PLAN, a ROADMAP entry that should start a BRIEF, and other
  types are later work.
- Running the next stage's workflow to completion with nobody at the
  prompt. The staged session stops at the first question, the same way a
  staged review drafts and stops.
- Deciders the environment declares, author exclusion, and overruling a
  decision. The interim decider rule above holds until that lands.
- Tickets, alerts and other intake sources.
- A separate backend identity for triggered runs. The session acts as the
  developer.
- A resident niwa process. The trigger is the scheduled watcher pass that
  already exists.

### Questions the requirements settle

- Which document types start a stage in the first slice: BRIEF and PRD
  alone, or more.
- Where the mapping from an accepted document to its next stage lives: in
  niwa's configuration, or in the entry points of the workflow plugin that
  runs each stage.
- The minimum form of the integration interface niwa hosts.
