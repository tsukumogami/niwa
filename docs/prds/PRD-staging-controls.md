---
schema: prd/v1
status: Draft
problem: |
  A developer with scheduled watch passes gets review sessions staged every
  few minutes, and the staged cap is their only control. It bounds how many
  sessions run at once but can't pause staging while they're heads-down,
  tell them what arrived meanwhile, order what's staged, clear one source's
  batch in one action, or keep a busy day inside the staging they meant to
  pay for.
goals: |
  The developer keeps the schedule installed and steers it: a pause that
  stages nothing until they resume and then tells them what arrived, a
  staged list in an order they can predict, a one-command discard per
  source, and a staging limit that holds the excess back with the reason
  shown, all on top of the unchanged staged cap and with nothing resident.
upstream: docs/briefs/BRIEF-staging-controls.md
---

# PRD: staging controls for scheduled watch passes

## Status

Draft

## Problem Statement

`niwa watch schedule install` puts `niwa watch --once --scheduled` on the
host's timer (a systemd user timer, a crontab block or a launchd agent). From
then on a pass runs every few minutes and each review request the developer
receives becomes a staged review session in Claude Code's agent view, with
nobody starting anything. The developer is no longer the one deciding when
the next session appears.

The staged cap, `watch_max_staged`, is the only control they have: at most
five live staged sessions by default and at most three fresh ones per pass.
It answers "how many at once" and nothing else. Today the developer can't:

- stop new sessions for an afternoon without `niwa watch schedule remove`,
  which tears out the install and has to be redone, proof pass included;
- find out, when they come back, how many requests arrived while they
  weren't looking;
- see staged sessions in a useful order. The pass decides oldest first, but
  that order is lost once sessions exist, and no niwa command lists them;
- clear a batch. Each staged session takes its own `claude rm`, and the next
  pass cleans up after each one;
- set any limit on how much staging they're willing to pay for. A day with
  many requests runs as many sessions as the cap admits, pass after pass,
  and nothing records what a limit would have held back.

This matters now because scheduled passes just shipped. Hand-run passes
hid the problem: the developer ran one when they wanted to look.

## Goals

- A developer who needs to concentrate pauses staging with one command,
  leaves the schedule installed, and on resume learns how many requests
  arrived while paused.
- A developer sitting down to review sees what's staged in a priority order
  they can predict and explain, and opens the top one first.
- A developer who no longer wants a batch discards everything one source
  staged in one action, and the agent view lists none of it afterwards.
- A developer sets a staging limit once; passes hold the excess back, and the
  pass output and the schedule's status say how many were held and which
  limit held them.
- The staged cap keeps working exactly as it does today, and no niwa process
  runs between passes on account of any of this.

## User Stories

- As a developer with a schedule installed, I want to pause staging for an
  afternoon of focused work and resume it later, so that no new review
  session appears while I'm heads-down and I still learn how many requests
  came in.
- As a developer coming back to several staged reviews, I want niwa to list
  them in priority order with the reason for each position, so that I open
  the one that matters most first.
- As a developer back from time off, I want to discard every review the pull
  request source staged in one command, so that a page of outdated sessions
  doesn't sit in my agent view.
- As a developer watching what staging costs, I want to set a limit on how
  many review sessions are staged in a day, so that a release week of
  requests can't run more sessions than I chose, and I can see what was held.
- As a developer who will later add a second staging source, I want these
  controls to name the source they act on, so that the same commands work
  when another source exists.

## Requirements

### Functional

**Pause and resume**

- **R1.** A developer can pause staging for a workspace with one command and
  resume it with another. Pausing and resuming change no file the schedule's
  install wrote, and leave the timer armed.
- **R2.** While a workspace is paused, a pass (scheduled or run by hand)
  polls and prunes as usual but stages no fresh review and continues no
  existing review. It prints one line saying staging is paused, since when,
  and how many requests are waiting.
- **R3.** While paused, each pass records the requests it would have staged
  fresh or continued, keyed by the request's identity (for a pull request,
  repository and number), so a request seen by several paused passes counts
  once.
- **R4.** Resuming prints how many distinct requests arrived while paused,
  split into new requests and updates to staged reviews. The next pass after
  resume handles them under the staged cap and the staging limit, the same as
  any other request. A request that stopped needing review while paused (its
  PR closed, or the review request was removed) is not counted at resume.
- **R5.** `niwa watch schedule status`, in text and in its JSON output, shows
  whether the workspace is paused, since when, and the current waiting count.
  It makes no network call to do so.
- **R6.** Pausing an already paused workspace, or resuming one that isn't
  paused, changes nothing and says so. Neither is an error.

**Priority order**

- **R7.** A niwa command lists every staged session in the workspace in
  priority order. Each row names the source, the request (for a pull request,
  repository and number), the handle, the session's state as the last pass
  recorded it (fresh, stale but kept, or halted), the reason for its position,
  and the command that opens it.
- **R8.** The priority rule is: a ready (non-draft) request comes before a
  draft one; within each group the oldest request comes first; ties break by
  repository and then number. Requests from different sources are ordered by
  the same rule using each source's own age and draft signal.
- **R9.** The list reads only local state, makes no network call, and works
  when no schedule is installed. With nothing staged it says so and exits 0.
  It offers JSON output with the same fields.
- **R10.** The rule uses no text a request's author writes (title, body,
  labels), so an author can't move their own request up the list.

**Discard by source**

- **R11.** A developer can discard every staged session from one named
  source with one command. For each one, niwa stops and removes its Claude
  Code session and discards the staged review the way a pass discards a
  dismissed one (the workspace's pre-removal check, niwa's removal rule and
  the on-reap command all apply).
- **R12.** After a discard that reports success, Claude Code's agent view
  lists none of that source's staged sessions, and the staged list (R7)
  shows none.
- **R13.** Discard never forces a removal. When a session can't be removed
  (Claude Code refuses it, its id wasn't captured at staging, or another niwa
  command holds its instance), the command names that session and the
  reason, carries on with the rest, and exits non-zero.
- **R14.** A discarded request stays recorded at the head it was staged
  against, so the next pass doesn't stage it again until the request changes
  (for a pull request, until its head moves), exactly as after a dismissal.
- **R15.** Discard takes the workspace's pass lock, so no pass runs while it
  works. If a pass holds the lock, discard waits a bounded time and then
  exits non-zero naming the holder, having changed nothing.
- **R16.** Naming a source that doesn't exist is refused and lists the
  sources that do. Today the only source is pull requests.

**Staging limit**

- **R17.** A developer sets a staging limit: the most fresh review sessions
  that may be staged in any rolling 24 hours, as a whole number. It is set and
  unset the same way `watch_max_staged` is, and an invalid value (negative,
  not a whole number) is refused without touching the config. Unset means no
  limit.
- **R18.** A pass stages at most the smaller of what the staged cap allows
  and what the staging limit has left in the last 24 hours. Requests over the
  limit stay unrecorded, so a later pass picks them up once the limit allows.
- **R19.** When the limit holds requests back, the pass prints one line
  naming the limit, how many were staged in the last 24 hours, how many were
  held, and when the limit next frees a place.
- **R20.** The schedule's outcome record and `niwa watch schedule status`
  (text and JSON) carry the held count and the reason (`staging limit`) for
  the last pass, beside the staged and deferred counts already there.
- **R21.** Continuing an existing review neither counts toward the limit nor
  is held by it.
- **R22.** Requests the staged cap holds back are reported with their own
  reason (`staged cap`), so the developer can tell which control held them.

### Non-functional

- **R23.** No new resident process. Every control takes effect when a pass,
  or the developer's own command, runs; nothing runs between passes.
- **R24.** The staged cap's values, defaults and per-pass bound of three are
  unchanged, and none of the new controls can let more sessions live than the
  cap allows.
- **R25.** All controls behave the same under every driver niwa installs
  (systemd, cron, launchd) and for a pass run by hand.
- **R26.** The status JSON (`niwa.watch.schedule.status/v1`) changes only by
  adding fields. A reader written for today's schema keeps working.
- **R27.** State written by these controls lives in niwa's per-workspace and
  per-user state, never in the repository's working tree or the workspace's
  shared configuration files.
- **R28.** Each control names the source it acts on, and the pull request
  source is one implementation of that. Adding a second source adds an
  entry, not a new command.

## Acceptance Criteria

Contained review sessions can't run live on the host where this work is
built, so each criterion below is checked by an automated test that drives a
pass, or a control's command, against a recorded poll and a stubbed Claude
Code. The three end-to-end checks at the end are run on a real host after the
release that ships the controls.

**Pause and resume**

- [ ] With the workspace paused, a pass whose poll returns two never-staged
      pull requests stages nothing, prints the paused line with a waiting
      count of 2, and exits as a completed pass.
- [ ] With the workspace paused, a staged review whose PR has a new head and
      whose session is idle is not continued.
- [ ] Three paused passes that each see the same two requests leave a waiting
      count of 2, not 6.
- [ ] Resume prints "2 arrived while paused" for the case above. The pass
      after resume stages both, subject to the staged cap.
- [ ] A request whose PR closed while paused is not in the resume count.
- [ ] Pausing and resuming leave the systemd unit files, the crontab block or
      the launchd plist byte-for-byte unchanged, and the timer armed.
- [ ] `niwa watch schedule status --json` shows the paused flag, the paused
      since time and the waiting count while paused, and none of them after
      resume. The command makes no network call (checked with the GitHub
      endpoint unreachable).
- [ ] Pausing twice, or resuming when not paused, exits 0 and says nothing
      changed.

**Priority order**

- [ ] With three staged sessions (a draft PR opened first, then two ready PRs
      opened in order), the list shows the two ready PRs oldest first, then
      the draft, and each row gives its reason.
- [ ] Changing a staged PR's title, body or labels doesn't change its
      position.
- [ ] The list succeeds with the GitHub endpoint unreachable and no schedule
      installed. With nothing staged it prints that nothing is staged and
      exits 0.
- [ ] The JSON output lists the same rows, in the same order, with the same
      fields.

**Discard by source**

- [ ] With three staged pull-request sessions, discarding the pull request
      source stops and removes all three sessions (checked against the
      stubbed Claude Code's calls), deletes the three staged records, runs
      the on-reap command for each, and exits 0. The staged list then shows
      none.
- [ ] The next pass after that discard stages none of the three while their
      heads are unchanged, and stages one again once its head moves.
- [ ] When Claude Code refuses to remove one of the three, discard removes
      the other two, names the refused one with the reason, keeps its record,
      and exits non-zero.
- [ ] A session whose id wasn't captured is named with the reason and left in
      place, and the command exits non-zero.
- [ ] With a pass holding the lock, discard exits non-zero after its wait,
      naming the holder, and every staged record is unchanged.
- [ ] Discard never passes an option that forces removal of unpushed work.
- [ ] Discarding an unknown source exits non-zero and lists the known
      sources.

**Staging limit**

- [ ] With the limit at 4 and 3 fresh stagings in the last 24 hours, a pass
      that has five eligible fresh requests and room under the staged cap
      stages 1, holds 4, and prints the limit line with when the next place
      frees.
- [ ] The outcome record and `niwa watch schedule status` (text and JSON)
      show held 4 with the reason `staging limit` after that pass.
- [ ] A staging that falls outside the 24-hour window no longer counts, and
      the next pass stages a held request.
- [ ] A continuation runs with the limit already reached.
- [ ] With the limit unset, a pass stages exactly what it stages today for the
      same poll and state.
- [ ] Setting the limit to `-1` or `two` is refused and leaves the config file
      unchanged.
- [ ] When the staged cap, not the limit, holds requests back, the output
      names `staged cap` as the reason.

**Cap and process**

- [ ] The existing staged-cap tests pass unchanged.
- [ ] A status JSON fixture from before this change still parses with
      today's reader.
- [ ] No control writes under the workspace's repositories or its shared
      configuration.

**On a real host, after release**

- [ ] A developer with scheduled watching pauses, is requested on a PR, waits
      past one interval and finds nothing new in the agent view, then resumes
      and sees a count of 1, and after the next interval finds the review
      staged.
- [ ] The same developer lists staged sessions and sees them in the priority
      order above, then discards the pull request source and finds no staged
      session from it in the agent view.
- [ ] The same developer sets a staging limit below the number of requests
      waiting, lets a pass run, and sees the excess held back with
      `staging limit` named in the pass output and in schedule status.
- [ ] Between passes, `pgrep -lx niwa` lists no niwa process other than the
      session watcher.

## Out of Scope

- **Changing the staged cap.** `watch_max_staged`, its default, the per-pass
  bound of three, and the continuation and stale-review rules stay as they
  are. The new controls sit on top.
- **A second source.** Slack threads, or any other source, aren't built here.
  The controls name a source so one can be added.
- **Rules that suppress or batch requests** by repository, author or time of
  day. They'd be a later control on the same model.
- **Reordering Claude Code's agent view.** niwa shows its own ordered list.
  How Claude Code orders its sessions isn't niwa's to change.
- **Reading real spend.** niwa sees no token or billing data, so the limit
  counts sessions, not money.
- **Waking a session when a question it holds comes due.** That's separate
  question-handling work.
- **A resident process of any kind,** including one that would resume staging
  at a set time.
- **Posting or acting on reviews.** Staged sessions still draft and wait.

## Known Limitations

- The staging limit counts sessions, not money. A long review on a large PR
  costs more than a short one, and the limit treats them the same.
- Continuations aren't limited. A developer with a small limit and many
  active PRs still has their staged reviews continued at each new head.
- Priority order uses what the last pass recorded. A PR that left draft since
  then moves up on the next pass, not immediately.
- Discard can't remove a session Claude Code refuses to remove, such as one
  holding unpushed work. It reports those instead.
- The arrival count covers what a paused pass saw. Requests that arrived and
  disappeared between two paused passes aren't counted.

## Decisions and Trade-offs

- **All four controls ship in this feature.** The three end-to-end checks
  need pause, the ordered list, discard and the limit, so none of them can
  wait for a later feature. Suppression and batching rules are deferred.
- **The limit counts fresh stagings per rolling 24 hours.** Alternatives were
  real spend (niwa sees no usage data) and a per-session budget passed to
  Claude Code at launch (Claude Code would enforce it, and a pass couldn't
  hold anything back or say why). A count is the one unit a developer can
  set and a reviewer can check locally.
- **Continuations don't count toward the limit.** A continuation reuses a
  session the cap already counts, the same reason the cap doesn't count it.
  Counting them is a small change if real use shows it's needed.
- **Pause holds continuations too.** "Nothing new while heads-down" should
  include a review waking up at a new head. Continuations already have a
  "wait for a later pass" path, so holding them adds no new state for the
  review. Prune keeps running, since it only removes sessions.
- **The priority rule uses draft state and age only.** Labels and titles are
  written by the PR's author and could be used to jump the queue. The time
  the review was requested would need one more GitHub call per PR, and the
  PR's age is already in the poll.
- **The limit is set per developer; pause is per workspace.** The limit is
  about the developer's own spending, so it sits beside `watch_max_staged` in
  their global config. Pause is a toggle for one workspace's schedule, so it
  lives in niwa's state for that workspace, never in a file shared with the
  team or in the install record.
- **Discarded requests stay recorded.** This matches what happens after a
  manual dismissal, and keeps a discard from being undone by the next pass.
