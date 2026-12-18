---
schema: brief/v1
status: Accepted
problem: |
  The review sessions `niwa watch` stages for a developer sit outside the
  session list they use for everything else. Nothing names what they're
  for, the draft is a file nobody prints, a follow-up can't reach them, and
  the only discard removes every review at once.
outcome: |
  Each drafted review shows up in the developer's one session list, from
  bunki or a terminal, marked as a PR reviewer. The developer reads the
  draft, asks for a change, and discards the reviews they don't want one at
  a time, and a finished draft shows among what waits on them.
motivating_context: |
  The requirements for this feature were written first, because the work
  was routed straight to requirements whose open points were about naming,
  listing and signalling rather than the problem itself. This brief puts
  the framing under those requirements so their choices have an upstream
  to be checked against.
---

# BRIEF: Watch session roles

## Status

Accepted

The requirements that pick this up asked the feature's owner whether
bunki's own plans would take on the label, the filter and the other parts
asked of bunki. The owner settled it: this feature builds them, as the
requirements record.

## Problem Statement

`niwa watch --once` stages a contained agent session for each pull request
where the developer is asked to review. The session reads the change and
writes a draft review, with no network and an instruction never to post.
That part works.

What doesn't is everything after. The developer's list of sessions, in a
terminal or in bunki, comes from `niwa sessions`, and it lists only
sessions `niwa dispatch` started. A review session isn't there, so it
isn't anywhere the developer looks. Nothing marks a session as a
reviewer, so even a developer who finds one can't tell it from other
work. The draft sits in a file inside the review's instance with no
command that prints it. Asking the session to change its draft means
finding its instance by hand, since `niwa retask` refuses it. And the only
way to get rid of a review they don't want is a discard that removes
every review in the workspace together.

The list of what waits on the person has the same gap. A finished draft is
waiting on the developer, but no record says so: bunki can only guess from
a session's state, and the terminal can't tell at all.

## User Outcome

The developer opens their session list and sees each drafted review in it,
labelled PR reviewer, with the pull request's title. They narrow the list
to reviews when they want only those. They read a draft, ask the session
to change something, and read its reply. They discard the reviews they
won't post, one at a time. A finished draft appears among what waits on
them because a record says it does, not because a list guessed.

Three properties make that the outcome worth building:

**One list.** Reviews sit beside the developer's other sessions in the
same list, from the same commands bunki reads, not in a second place to
check.

**Every step works from a terminal.** Each thing the developer does from
bunki is a niwa command they can run without bunki installed.

**Nothing about containment changes.** Labelling, listing and following up
on a review session leave it exactly as contained as it is today: no new
network, no new write path, no new credential.

## User Journeys

### Finding a review in the morning

A developer opens bunki and sees two sessions labelled PR reviewer, each
with its pull request's title, among their dispatched work. One of them is
also in Waiting on you because its draft is finished.

### Reading and changing a draft from a terminal

A developer without bunki lists their sessions, picks the review by name,
and prints its draft. They ask the session to tighten one comment, then
read the reply and the updated draft.

### Discarding one review

A developer decides one pull request doesn't need their review. They
discard that review alone; the others stay as they were.

### A review left alone

A developer ignores a finished review for days. It stays in the list and
among what waits on them, and nothing removes it until they discard it.

## Scope Boundary

### In

- Marking each session `niwa watch` stages for a pull-request review with a
  role of its own, apart from the dispatch roles.
- Listing review sessions in `niwa sessions` and filtering the list by
  that role.
- Printing a review's draft, and sending a review session a follow-up.
- Discarding one review at a time.
- Raising a record of a finished draft among what waits on the person.
- What bunki shows and does for review sessions, stated as requirements on
  bunki.

### Out

- Posting a review to the pull request; that is its own security design.
- Turning the review source on and off, and the screen that connects it.
- Waking a review session when its need is settled; that belongs to the
  wake work.
- Roles for other sources and for document sessions.
- Changing the dispatch roles or what `--role` filters.

## Downstream Artifacts

- `docs/prds/PRD-watch-session-roles.md` -- the requirements: the role
  field, the listing and filter, the draft and follow-up commands, the
  single-review discard, the review need and its wait, and the bunki half.

## References

- `docs/designs/current/DESIGN-niwa-watch-once-pr-review.md` -- the review
  staging and containment this feature builds on.
