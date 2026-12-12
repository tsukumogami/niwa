---
schema: brief/v1
status: Draft
problem: |
  A developer with scheduled watch passes gets review sessions staged every
  few minutes, and the staged cap is their only control: it bounds how many
  run at once, but can't pause staging, order what's staged, clear a batch,
  or keep a busy day of requests inside what they meant to spend.
outcome: |
  The developer keeps the schedule running and steers it: they pause staging
  while heads-down and learn on resume what came in, see staged sessions in
  a predictable priority order, drop one source's batch in one command, and
  set a cost limit that holds back the excess with the reason shown.
motivating_context: |
  Scheduled passes turned `niwa watch --once` from a command the developer
  runs into a flow that keeps arriving on its own. The per-PR hardening
  capped how many review sessions can be live; it left every other
  attention and spending decision to the developer, with no tool to make it.
---

# BRIEF: staging controls for scheduled watch passes

## Status

Draft

Framing for the controls a developer uses to keep a scheduled watch flow
under their own direction. The downstream PRD owns the requirements (which
controls ship first, the priority rule, what a cost limit is measured in,
where the settings live); the downstream DESIGN owns how a pass applies
them. This brief frames the problem, the outcome, the journeys and the
boundary.

## Problem Statement

`niwa watch schedule install` puts `niwa watch --once` on the operating
system's timer. From then on a pass runs every few minutes with nobody
starting it, and each review request the developer receives turns into a
staged review session in the agent view. That's the point of scheduling,
and it changes who's in charge of the flow. A hand-run pass happens when the
developer decides to look; a scheduled one happens whether or not they want
anything new right now.

The one control over that flow is the staged cap, `watch_max_staged`: at
most five live staged sessions by default, at most three new ones per pass.
The cap answers "how many can run at once". It doesn't answer the questions
a developer actually has once sessions start arriving on their own:

- **I'm heads-down for the afternoon.** The only way to stop new sessions
  is `niwa watch schedule remove`, which tears out the install and its
  checks, and has to be re-run (with its proof pass) afterwards. Nothing in
  between says "not now" and keeps track of what was skipped, so coming back
  means reading the agent view cold and guessing what's new.
- **Which of these do I look at first?** Staged sessions show up in the
  agent view in whatever order Claude Code lists them. The pass already
  stages oldest-first, but that order is lost once a session exists, and
  nothing ranks a review on a PR that's blocking a release above one that
  isn't.
- **I don't want any of these.** After a reorg, a vacation or a bulk
  re-request, the developer may want every staged review gone. Today that's
  one `claude rm` per session, and the next pass cleans up after each.
- **This is costing more than I meant.** Each staged session runs a model
  against a pull request. A day with many requests runs as many sessions as
  the cap admits, pass after pass, and there's no limit the developer can
  set on how much staging they're willing to pay for, and no record of what
  was skipped when they'd want one.

The gap gets wider as sources multiply. A second source, such as Slack
threads, would share the same cap and the same agent view, and each of
these questions would then have to be answered per source as well.

## User Outcome

A developer who has scheduled watching set up keeps it installed and steers
what it does, instead of choosing between "everything it finds" and "remove
the schedule".

When they need to concentrate, they pause staging with one command. Passes
keep running on schedule and still notice new requests, but stage nothing.
When they resume, they're told how many requests came in while paused, and
the next pass picks those up under the usual cap.

When they sit down to review, they see what's staged in a priority order
they can predict and explain, and open the top one first.

When a batch is no longer wanted, they discard everything one source staged
in one action, and the agent view no longer lists any of it.

When they've decided how much staging they're willing to pay for, they set
that limit once. A pass that would go over it holds the excess back, and
the developer can see which requests were held and which limit held them.

The staged cap is unchanged throughout: these controls sit on top of it and
never let more sessions run than it allows.

## User Journeys

### Heads-down afternoon

A developer with a schedule installed starts an afternoon of focused work
and pauses staging. Two review requests arrive over the next three hours;
scheduled passes run, see them, and stage nothing. When the developer
resumes staging, they're told two requests arrived while paused, and the
next pass stages them.

### Morning triage

A developer comes back to six staged review sessions. They ask niwa what's
staged and get the list in priority order, with the reason each one sits
where it does, then open the first one with `niwa watch open`.

### Clearing a batch

A developer back from a week off finds a page of staged reviews, most for
PRs a teammate has since covered. They discard every session the PR source
staged in one command. The agent view lists none of them afterwards, and
the next pass treats those PRs the way it treats any dismissed review.

### Spending limit

A developer sets a cost limit for staging. A release week brings more
review requests than the limit allows. Passes stage up to the limit and hold
the rest back; the pass output and the schedule's status say how many were
held and that the cost limit held them. When the limit allows again, the
held requests are staged.

## Scope Boundary

### In

- A pause and resume for staging that leaves the installed schedule armed,
  with a count of what arrived while paused.
- A priority order for staged sessions that a developer can read and
  predict, shown by a niwa command.
- Discarding every staged session from one source in one action.
- A developer-set cost limit that a pass enforces, holding the excess back
  with the reason recorded where the developer looks (pass output and
  schedule status).
- Working with scheduled passes as they ship today, on every timer niwa
  installs, and with passes run by hand.
- A shape a second source can plug into, without building one.

### Out

- Changing the staged cap (the live-session limit and the per-pass bound)
  or the rules for continuing and discarding stale reviews. The new controls sit above
  the cap and never redefine it.
- A second staging source, such as Slack threads. The controls are designed
  so one can be added, and the PR source is the only one they act on here.
- Any resident niwa process or daemon. Controls take effect through state a
  pass reads at its start; nothing runs between passes.
- Reordering Claude Code's own agent view. Priority order is shown by niwa;
  how Claude Code lists sessions isn't niwa's to change.
- Waking a session when a question it holds comes due. That's separate
  work on question handling.
- Billing integration or reading the provider's real spend. What a cost
  limit counts is the PRD's call, inside what niwa can see locally.
- Posting, approving or otherwise acting on a review. Staged sessions still
  draft and wait.

## Open Questions

- Which of the four controls ship first, if not all at once.
- The priority rule: what signals rank one staged session above another.
- What a cost limit counts (sessions staged in a window, model time, or an
  estimate of spend) and over what period.
- Where the settings live: the developer's global config, the workspace,
  or the install record.
