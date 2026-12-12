---
schema: brief/v1
status: Draft
problem: |
  A session that has to come back to a question later, once a time passes
  or some evidence exists, can't ask to be woken when that happens. The
  question sits on the record and its session stays asleep until a person
  or a coordinator remembers it, or someone keeps a session open to watch.
outcome: |
  A developer lets a session set a question to come due by a time or by a
  piece of evidence and walks away. After the pass that sees it due, that
  session is woken once with the question in front of it. Nothing stays
  open in between, and a question answered first wakes nothing.
motivating_context: |
  Released work is meant to close on a production check made some time
  after release, and a held question is the natural place for that check
  to wait. niwa now has two passes that run with nobody at the keyboard:
  the scheduled `niwa watch --once` pass and the session observer's pass.
  Neither has a reason to wake a session for a question it holds.
---

# BRIEF: A question that comes due wakes the session that holds it

## Status

Draft

Framing only. The downstream PRD settles how a due condition is declared
and how the observer's pass learns that a dispatched session's question
has come due, and owns the acceptance criteria.

## Problem Statement

Some questions can't be answered yet. A worker that released a change
wants to look at production a week later. A review session wants to
re-check a finding once a dependency's pull request merges. Today the
session records the question, ends its turn and goes idle. From then on
nothing knows the question has a "later" attached to it.

When the time passes or the evidence shows up, the question is due, but
nobody hears about it. The session wakes only if a person happens to
remember it and reopens it, or a coordinator's own sweep stumbles on it.
The alternative is worse: hold a session open, or arm a timer inside it,
just to watch the clock, which dies with the session and costs a live
process for days.

niwa already runs two things with nobody present. A scheduled pass runs
`niwa watch --once` on an OS timer and can resume a review session it
staged, but only when the pull request gets a new head. The session
observer, `niwa observe run`, watches the sessions `niwa dispatch`
started and wakes one that's stuck on a dialog, but leaves idle sessions
alone. Neither one can tell that a question a session holds has come due,
so neither wakes anything for it.

## User Outcome

A developer, or the reviewer reading a staged review, lets a session say
"this question comes due at this time" or "when this evidence exists",
and then stops thinking about it. Nobody keeps a session open. When the
question comes due, the session that holds it is woken once, by the pass
that already covers it, and finds the question in front of it so it can
carry on. A question that isn't due yet stays asleep through every pass.
A question somebody answers first is simply done: its due time passes and
nothing wakes. A session is never woken twice for the same question by
two different parts of niwa.

## User Journeys

### A review session's check comes due on the schedule

A reviewer is reading a review session that `niwa watch --once` staged.
The session holds a question it can only answer after the author's
follow-up pull request merges, and it sets that question to come due
when the merge happens. The reviewer closes the agent view and runs
nothing. A few days later the follow-up merges. After the next scheduled
pass, the reviewer finds the review session resumed with the question in
front of it and its re-check under way.

### A dispatched worker's production check wakes through the observer

A developer dispatches a worker with `niwa dispatch` to ship a release.
The worker holds a question, "is the new version healthy in production",
set to come due a week after the release, and goes idle. When the week
passes, the session observer's pass wakes the worker with the question
in front of it. The developer reads the observer's record and sees one
wake for that question. Nothing else in niwa woke the worker a second
time for it.

### A question that isn't due stays asleep, and one answered early never wakes

The same developer has a session holding a question due tomorrow. They
check after tonight's scheduled passes and find the session still idle,
not woken. On another session, they answer the held question themselves
before its due time. When the time passes, nothing wakes for it, because
there's nothing left to come back to.

## Scope Boundary

**In scope:**

- A way for a session to attach a due condition, a time or a piece of
  evidence, to a question it holds, kept with the question's record.
- Deciding, during a pass that already runs, whether a held question has
  come due, and treating an answered or withdrawn question as never due.
- Waking a review session that `niwa watch --once` staged, from the
  scheduled pass itself, when a question it holds comes due.
- Telling the session observer's pass that a dispatched session's
  question has come due, so its existing wake path wakes it.
- Waking each due question's session once, with the question in front
  of it, and keeping a record of that wake.
- The change to the shirabe entry point a woken session resumes through,
  so a run waiting on a question carries on when the question comes due.

**Out of scope:**

- The observer's wake path itself: how it stops and wakes a dispatched
  session, its limits, and its arming. That belongs to the session
  observer's own work; this feature only tells it that a question is due.
- Any new resident process or timer. Due questions ride the scheduled
  pass and the observer's pass that already exist.
- Answering the question. A woken session gets the question back; what
  it concludes is its own work.
- Waking sessions a person started by hand, or anything launched outside
  `niwa dispatch` and `niwa watch --once`.
- Session lineage and the authority a watch-started session runs under.
- The integration seam that starts a next stage when an artifact is
  accepted. This feature may reuse that seam, but doesn't define it.
- Reminders to people. A question that comes due wakes a session, not a
  person's inbox.

## Downstream Artifacts

- `docs/prds/PRD-due-question-wake.md` (planned) -- the requirements and
  acceptance criteria for due questions and their wake.
