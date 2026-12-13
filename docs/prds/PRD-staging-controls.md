---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-staging-controls.md
---

# PRD: staging controls for scheduled watch passes

## Status

In Progress

Absorbed [BRIEF-staging-controls](docs/briefs/BRIEF-staging-controls.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** Once `niwa watch schedule install` puts passes on a
timer, review sessions appear every few minutes with nobody starting them,
and the staged cap is the developer's only control. It bounds how many run
at once, but it can't pause staging during focused work, say what arrived
meanwhile, order what's staged, clear a batch, or keep staging inside what
the developer meant to spend. Their only other move is removing the
schedule.

**The outcome a user should get.** The developer keeps the schedule
installed and steers it. They pause staging while heads-down and learn on
resume how many requests came in. They see what's staged in an order they
can predict and open the top one first. They discard one source's batch in
one action and the agent view no longer lists it. They set a staging limit
once, and a pass holds the excess back and says which limit held it. The
staged cap stays as it is, and nothing runs between passes.

**Journeys.** A heads-down afternoon (pause, two requests arrive, resume
reports two, the next pass stages them); morning triage (six staged
sessions listed in priority order, the first opened with
`niwa watch open`); clearing a batch after a week off (one discard, nothing
from that source left in the agent view, and the next pass treats those
PRs as dismissed); and a spending limit in a release week (passes stage up
to the limit, hold the rest with the reason shown, and stage them once the
limit allows).

**Boundary.** In: pause and resume with an arrival count, a readable
priority order, discard by source, a staging limit with the reason shown,
every driver niwa installs and hand-run passes, and a shape a second source
plugs into. Out: changing the staged cap or the stale-review rules, building
a second source, any resident process, reordering Claude Code's agent view,
waking a session for a question that comes due, reading real spend, and
acting on reviews.

## Problem Statement

`niwa watch schedule install` puts `niwa watch --once --scheduled` on the
host's timer (a systemd user timer, a crontab block or a launchd agent). From
then on a pass runs every few minutes and each review request the developer
receives becomes a staged review session in Claude Code's agent view, with
nobody starting anything. The developer is no longer the one deciding when
the next session appears.

The staged cap, `watch_max_staged`, is the only control they have: at most
five live staged sessions by default and at most three new ones per pass.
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
  many review sessions are staged in any 24 hours, so that a release week of
  requests can't run more sessions than I chose, and I can see what was held.
- As a developer who will later add a second staging source, I want these
  controls to name the source they act on, so that `niwa watch staged` and
  `niwa watch discard --source <name>` work unchanged when another source
  exists.

## Requirements

### Terms

- **Source**: where staged reviews come from. Today there is one, named
  `github` (pull requests where the developer is a requested reviewer). A
  staged record with no source field belongs to `github`.
- **Request**: one item a source offers for review. For `github` it's a pull
  request, identified by repository and number. Each source defines its own
  identity, its age (for `github`, the PR's creation time) and whether an
  item is a draft (a source with no draft signal treats every item as ready).
- **New staging**: a pass creating a new review session for a request. A
  continuation (an existing staged review woken at a new head) is not a new
  staging. A staging counts once niwa has created its session; one whose
  session creation failed doesn't count. A counted staging keeps counting
  after it's discarded or pruned.
- **Held**: a request a pass could have staged as a new staging but didn't because of a
  control. Held requests leave no staged or handled record, so a later pass
  sees them again.
- **Session watcher**: `niwa observe run`, the observer process niwa already
  starts; it isn't part of a pass.

Times in JSON output are RFC 3339 in UTC, as in today's status output, and
text output prints the same form, for example `2026-12-12T10:05:00Z`. Tests
use an injectable clock and lock timeout.

### Functional

**Pause and resume**

- **R1.** `niwa watch pause` pauses staging for the workspace and
  `niwa watch resume` resumes it. Neither changes a file the schedule's
  install wrote, and the timer stays armed. Both work whether or not a
  schedule is installed.
- **R2.** Pause and resume take the workspace's pass lock, waiting up to 60
  seconds as `niwa watch schedule` commands do, so a pass already running
  finishes under the old setting and the next pass sees the new one. If the
  wait runs out they exit non-zero, naming the holder, and change nothing.
- **R3.** While paused, every pass (scheduled or run by hand) polls and
  prunes as usual but stages no new review and continues no existing one.
  It prints one line: `staging paused since <time>: <n> waiting`, and exits
  as a completed pass. Pause takes precedence over the staging limit: a
  paused pass reports nothing as held.
- **R4.** While paused, each pass records the requests it would have staged
  as new stagings or continued, keyed by source and request identity, so a request
  seen by several paused passes counts once.
- **R5.** `niwa watch resume` prints
  `<n> arrived while paused (<new> new, <updates> updates to staged reviews)`,
  counting distinct requests the paused passes recorded that still need
  review. `new` counts requests with no staged review; `updates` counts
  staged reviews whose request moved to a new head. A request whose PR
  closed or whose review request was removed is not counted, and neither is
  a request staged by hand since it was recorded. Resume makes no network call, so "still
  needs review" is as of the last paused pass. The next pass after resume
  handles them under the staged cap and the staging limit, like any other
  request.
- **R6.** `niwa watch schedule status`, in text and JSON, shows whether the
  workspace is paused, since when, and the current waiting count. It makes
  no network call to do so.
- **R7.** Pausing a paused workspace, or resuming one that isn't paused,
  prints `already paused` or `not paused`, changes nothing and exits 0.

**Priority order**

- **R8.** `niwa watch staged` lists every staged session in the workspace in
  priority order. Each row has: the source; the request (for `github`,
  `owner/repo#number`); the handle; the state the last pass recorded, one of
  `fresh`, `stale` (stale but kept) or `halted` (continuation halted); the
  reason for its position; and the command that opens it
  (`niwa watch open <handle>`).
- **R9.** The rule is: ready before draft; within each group the oldest
  request first; ties broken by repository, then number, as text and
  numbers. Requests from different sources are compared by the same rule on
  each source's own age and draft signal. A row's reason is `ready` or
  `draft` followed by `, opened <time>`, for example
  `ready, opened 2026-12-10T09:00:00Z`.
- **R10.** `niwa watch staged` reads only local state, makes no network call,
  and works when no schedule is installed. With nothing staged it prints
  `nothing staged` and exits 0. `--json` prints the same rows in the same
  order with the same fields.
- **R11.** The rule uses no text a request's author writes (title, body,
  labels), so an author can't move their own request up the list.

**Discard by source**

- **R12.** `niwa watch discard --source <name>` discards every staged
  session from that source, in every state (`fresh`, `stale`, `halted`). For
  each, niwa stops and removes its Claude Code session, a session mid-turn
  included, and discards the staged review the way a pass discards a
  dismissed one: the workspace's pre-removal check, niwa's removal rule and
  the on-reap command all apply.
- **R13.** Before acting, discard lists what it will remove and asks for
  confirmation at a terminal. `--yes` skips the question. Without a terminal
  and without `--yes` it refuses and changes nothing.
- **R14.** After a discard that exits 0, Claude Code's agent view lists none
  of that source's staged sessions, and `niwa watch staged` shows none.
- **R15.** Discard never forces a removal. When a session can't be removed
  (Claude Code refuses, its id wasn't captured at staging, the pre-removal
  check fails, or another niwa command holds its instance), discard names
  the session and the reason, keeps its staged record, carries on with the
  rest, and exits non-zero.
- **R16.** A discarded request stays recorded at the head it was staged
  against, so no pass stages it again until the request changes (for
  `github`, until its head moves), as after a dismissal.
- **R17.** Discard takes the workspace's pass lock with the same 60-second
  wait as R2. When the wait runs out it exits non-zero naming the holder,
  with every staged record unchanged.
- **R18.** A source name that doesn't exist is refused with the list of
  known sources. A known source with nothing staged prints `nothing staged
  from <name>` and exits 0.

**Staging limit**

- **R19.** `niwa config set watch-daily-stage-limit <n>` sets
  `[global].watch_daily_stage_limit`: the most new stagings allowed in any
  rolling 24 hours, counted across all of the developer's workspaces on the
  host. `niwa config unset watch-daily-stage-limit` removes it, which means
  no limit. `0` is allowed and holds every new staging. A negative or
  non-whole value is refused and the config file is left unchanged.
- **R20.** A staging counts toward the limit for exactly 24 hours from the
  moment it was staged. A staging made exactly 24 hours ago no longer counts.
- **R21.** A pass stages at most the smaller of the room the staged cap
  leaves (the live limit and the per-pass bound of three together, as today)
  and what the limit has left. Requests beyond that are held.
- **R22.** When the limit holds requests, the pass prints one line:
  `staging limit <limit>: <used> staged in the last 24h, <n> held, next place
  frees at <time>`, where `<n>` counts only requests the limit held and the
  time is the oldest counted staging plus 24 hours. With nothing counted
  (only possible at limit 0) the line ends `<n> held` with no time.
- **R23.** Every held request is attributed to one control: to the staging
  limit when what the limit had left was smaller than the cap's room, and to
  the staged cap otherwise, including when the two are equal. The outcome record and
  `niwa watch schedule status` (text and JSON) keep today's `deferred` count
  as the staged cap's held count and add a `held_by_limit` count, so the
  developer can tell which control held what.
- **R24.** A continuation neither counts toward the limit nor is held by it.
- **R24a.** Passes in different workspaces update the shared staging ledger
  one at a time, so two passes running together can't exceed the limit
  between them.
- **R24b.** A pass whose poll fails reports the failure as today and changes
  neither the pause record nor the ledger. A missing pause record means not
  paused and a missing ledger means nothing counted. A pause record or ledger
  that can't be read fails the pass with a message naming the file, and
  stages nothing.

**Interactions**

- **R24c.** Discard and `niwa watch staged` work the same whether or not the
  workspace is paused.

### Non-functional

- **R25.** No new resident process. Every control takes effect when a pass,
  or one of these commands, runs; nothing runs between passes.
- **R26.** The staged cap's values, default and per-pass bound of three are
  unchanged, and no control can let more sessions live than the cap allows.
- **R27.** Pause, resume and the limit act inside the pass itself, so they
  behave the same under every driver niwa installs (systemd, cron, launchd)
  and in a pass run by hand.
- **R28.** The status JSON (`niwa.watch.schedule.status/v1`) changes only by
  adding fields. A reader written for today's schema keeps working.
- **R29.** Pause state lives in niwa's per-workspace state and the staging
  ledger in niwa's per-user state. Neither is written into the workspace's
  repositories, its shared configuration, or the schedule's install record.
- **R30.** Each control takes the source as data. Adding a second source
  registers one more entry; it adds no command and no flag.

## Acceptance Criteria

Contained review sessions can't run live on the host where this work is
built, so each criterion below, apart from the last group, is checked by an
automated test that drives a pass or a command against a recorded poll and
a stubbed Claude Code. The last group runs on a real host after the release
that ships the controls.

**Pause and resume**

- [ ] With the workspace paused, a pass whose poll returns two never-staged
      PRs stages nothing, prints `staging paused since <time>: 2 waiting`
      with the pause time, and exits 0.
- [ ] With the workspace paused, a staged review whose PR has a new head and
      whose session is idle is not continued.
- [ ] With the workspace paused, a staged review whose PR closed is pruned.
- [ ] Three paused passes that each see the same two PRs leave a waiting
      count of 2.
- [ ] With one never-staged PR and one staged PR at a new head seen while
      paused, resume prints `2 arrived while paused (1 new, 1 updates to
      staged reviews)`. The pass after resume stages the new PR and
      continues the other.
- [ ] A PR that closed while paused, and a PR whose review request was
      removed while paused, are left out of the resume count.
- [ ] With the staged cap at 2, one live staged session and four PRs waiting
      at resume, the next pass stages exactly 1.
- [ ] Pause and resume leave the systemd unit files, the crontab block and
      the launchd plist byte-for-byte unchanged.
- [ ] With a pass holding the lock, pause exits non-zero after the
      60-second wait naming the holder, and the workspace isn't paused.
      Resume under the same conditions exits non-zero and the workspace
      stays paused.
- [ ] The paused line and the status JSON's pause time are RFC 3339 in UTC.
- [ ] `niwa watch schedule status`, text and `--json`, shows the paused flag,
      the pause time and the waiting count while paused, and none after
      resume, with the GitHub endpoint unreachable.
- [ ] Pausing twice prints `already paused`; resuming when not paused prints
      `not paused`. Both exit 0 and change no state file.
- [ ] Pause and a hand-run pass work with no schedule installed: the pass
      stages nothing.

**Priority order**

- [ ] With three staged sessions (a draft PR opened first, then two ready
      PRs opened in order), `niwa watch staged` lists the two ready PRs
      oldest first and then the draft, with reasons `ready, opened <t1>`,
      `ready, opened <t2>` and `draft, opened <t0>`.
- [ ] Two ready PRs opened at the same time in `a/x` #9 and `a/x` #10 list
      #9 first; in `a/x` and `a/y`, `a/x` first.
- [ ] Rows show source `github`, `owner/repo#number`, handle, state and
      `niwa watch open <handle>`, with one row each in state `fresh`,
      `stale` and `halted`.
- [ ] Changing a staged PR's title, body or labels doesn't change its
      position.
- [ ] The list succeeds with the GitHub endpoint unreachable and no schedule
      installed. With nothing staged it prints `nothing staged` and exits 0.
- [ ] `--json` gives the same rows, in the same order, with the same fields.

**Discard by source**

- [ ] With three staged `github` sessions, `niwa watch discard --source
      github --yes` calls the stubbed Claude Code to stop and remove all
      three, deletes the three staged records, runs the on-reap command for
      each, and exits 0. `niwa watch staged` then prints `nothing staged`.
- [ ] A staged session in state `stale` and one in state `halted` are both
      discarded.
- [ ] The next pass stages none of the three while their heads are
      unchanged, and stages one again once its head moves.
- [ ] Each of these leaves its session's record in place, is named with its
      reason, and makes discard exit non-zero while the other sessions are
      removed: Claude Code refuses removal; the session id wasn't captured;
      the pre-removal check fails; another niwa command holds the instance.
- [ ] With a pass holding the lock, discard exits non-zero after 60 seconds
      naming the holder, and every staged record is unchanged.
- [ ] No stubbed Claude Code call carries an option that forces removal of
      unpushed work.
- [ ] Without a terminal and without `--yes`, discard refuses and changes
      nothing. At a terminal, discard lists the sessions it will remove, and
      answering no changes nothing.
- [ ] A session mid-turn is stopped and then removed.
- [ ] Discard works the same with the workspace paused.
- [ ] `--source slack` (not registered) exits non-zero and lists `github`.
      `--source github` with nothing staged prints `nothing staged from
      github` and exits 0.

**Staging limit**

- [ ] `niwa config set watch-daily-stage-limit 4` writes the key, `0` is
      accepted, and `niwa config unset watch-daily-stage-limit` removes it.
      Setting `-1`, `1.5` or `two` is refused and leaves the config file
      unchanged byte-for-byte.
- [ ] With the limit at 4, 3 new stagings in the last 24 hours (the oldest
      at T) and five eligible PRs with room for 3 under the cap, a pass
      stages 1, holds 4, and prints `staging limit 4: 3 staged in the last
      24h, 4 held, next place frees at <T+24h>`.
- [ ] After that pass the outcome record and `niwa watch schedule status`
      (text and JSON) show `held_by_limit` 4 and `deferred` 0.
- [ ] With the limit at 10 and room for 2 under the cap, a pass with five
      eligible PRs stages 2 and reports `deferred` 3 and `held_by_limit` 0.
- [ ] With the limit at 3, 0 counted stagings and room for 3 under the cap,
      a pass with five eligible PRs stages 3 and reports `deferred` 2 and
      `held_by_limit` 0.
- [ ] A staging whose session creation failed doesn't count; a counted
      staging that is later discarded still counts.
- [ ] Two passes in two workspaces run together with the limit 1 left stage
      1 between them.
- [ ] A pass whose poll fails leaves the pause record and the ledger
      unchanged. A corrupt ledger fails the pass naming the file, stages
      nothing; a missing one counts nothing.
- [ ] With the limit 0, the pass line reads `staging limit 0: 0 staged in
      the last 24h, <n> held` with no time.
- [ ] A staging made exactly 24 hours before the pass doesn't count; one
      made 23 hours 59 minutes before does.
- [ ] Stagings made by passes in two workspaces both count toward the one
      limit.
- [ ] With the limit 0, a pass stages no new review and reports every
      eligible PR as held by the limit.
- [ ] With the limit reached and a staged review at a new head, the pass
      continues it, and the 24-hour count and `held_by_limit` are unchanged.
- [ ] A held PR leaves no staged or handled record, and a later pass with
      room stages it.
- [ ] With the limit unset, a pass stages exactly what it stages today for
      the same poll and state.
- [ ] A paused pass with the limit reached reports `held_by_limit` 0.

**Cap, drivers, sources and state**

- [ ] The existing staged-cap tests pass unchanged.
- [ ] The pass under `--scheduled` and without it honors pause and the
      limit identically, and the command line each driver installs
      (systemd, cron, launchd) is the `--scheduled` pass.
- [ ] A status JSON fixture from before this change still parses with
      today's reader.
- [ ] With a stub second source registered in a test, `niwa watch staged`
      lists its sessions under the shared rule, and `discard --source
      <stub>` removes only its sessions, with no new command or flag.
- [ ] Running every command above leaves the repositories' trees and the
      workspace's shared configuration unchanged (compared by content hash
      before and after), and the pause state and ledger appear only under
      niwa's per-workspace and per-user state directories.

**On a real host, after release**

- [ ] With scheduled watching installed, the developer pauses, is requested
      on a PR, waits past one installed interval and finds nothing new in
      the agent view; resumes and sees `1 arrived while paused`; after the
      next interval finds the review staged.
- [ ] `niwa watch staged` shows staged sessions in the order above.
      `niwa watch discard --source github` then leaves no staged session
      from it in Claude Code's agent view.
- [ ] With a staging limit below the number of waiting requests, a pass
      holds the excess and names `staging limit` in the pass output and in
      `niwa watch schedule status`.
- [ ] Between passes, `pgrep -lx niwa` lists nothing but the session
      watcher.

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
- The resume count is as of the last paused pass, since resume makes no
  network call.
- The arrival count covers what a paused pass saw. Requests that arrived and
  disappeared between two paused passes aren't counted.

## Decisions and Trade-offs

- **All four controls ship in this feature.** The three end-to-end checks
  need pause, the ordered list, discard and the limit, so none of them can
  wait for a later feature. Suppression and batching rules are deferred.
- **The limit counts new stagings per rolling 24 hours.** Alternatives were
  real spend (niwa sees no usage data) and a per-session budget passed to
  Claude Code at launch (Claude Code would enforce it, and a pass couldn't
  hold anything back or say why). A count is the one unit a developer can
  set and a reviewer can check locally.
- **Continuations don't count toward the limit.** A continuation reuses a
  session the cap already counts, the same reason the cap doesn't count it.
  Counting them is a small change if real use shows it's needed. This was
  decided provisionally during scoping and the owner has since confirmed it.
- **Pause holds continuations too.** "Nothing new while heads-down" should
  include a review waking up at a new head. Continuations already have a
  "wait for a later pass" path, so holding them adds no new state for the
  review. Prune keeps running, since it only removes sessions. This was
  decided provisionally during scoping and the owner has since confirmed it.
- **The priority rule uses draft state and age only.** Labels and titles are
  written by the PR's author and could be used to jump the queue. The time
  the review was requested would need one more GitHub call per PR, and the
  PR's age is already in the poll.
- **The limit is set per developer and counts across their workspaces;
  pause is per workspace.** The limit is about the developer's own spending,
  so it sits beside `watch_max_staged` in their global config and counts
  stagings from every workspace on the host. Pause is a toggle for one workspace's schedule, so it
  lives in niwa's state for that workspace, never in a file shared with the
  team or in the install record.
- **A hand-run pass honors pause.** A pause that a hand-run pass ignored
  would let a habit undo it. The developer who wants to look while paused
  reads `niwa watch staged` and the waiting count, or resumes.
- **Discard asks first.** It removes sessions in bulk, so it lists them and
  asks at a terminal; `--yes` serves scripts.
- **Discarded requests stay recorded.** This matches what happens after a
  manual dismissal, and keeps a discard from being undone by the next pass.
