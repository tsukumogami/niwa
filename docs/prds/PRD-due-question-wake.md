---
schema: prd/v1
status: Draft
problem: |
  A session that has to come back to a question once a time passes or some
  evidence exists can't ask to be woken then. niwa's scheduled
  `niwa watch --once` pass and the session observer's pass both run with
  nobody present, but neither knows a question can come due, so the session
  holding it sleeps until a person or a coordinator happens to remember it.
goals: |
  A session can attach a due condition to a question it holds, and when the
  condition is met the session is woken once, by the pass that already
  covers it, with the question in front of it. A question that isn't due
  stays asleep, a question answered first wakes nothing, no session is woken
  twice for one question, and no new resident process exists.
upstream: docs/briefs/BRIEF-due-question-wake.md
---

# PRD: A question that comes due wakes the session that holds it

## Status

Draft

## Problem Statement

Some questions can't be answered when they're asked. A worker that shipped
a release needs to look at production a week later. A review session needs
to re-check a finding once the author's follow-up pull request merges.
Today the session records the question with `shirabe question raise`, ends
its turn and goes idle, and nothing anywhere knows the question has a
"later" attached. koto's question record has no field for it.

When the time passes or the evidence shows up, the question is due and
nobody hears about it. The session wakes only if a person reopens it or a
coordinator's sweep stumbles on it. Keeping a session open to watch the
clock costs a live process for days, and a timer armed inside a session
dies with that session.

niwa already has two passes that run unattended. The scheduled pass runs
`niwa watch --once` on an OS timer (launchd, a systemd user timer, or
cron), and can resume a review session it staged, but only when the pull
request gets a new head. The session observer, `niwa observe run`, watches
the sessions `niwa dispatch` started and wakes one that's stuck on a
dialog, but leaves an idle session alone. Neither pass can tell that a
question a session holds has come due. Work that's meant to close on a
later production check is what makes this pressing: that check needs a
held question that wakes its session on time without anyone holding a
session open.

## Goals

- A developer, or the reviewer reading a staged review, lets a session set
  a question to come due by a time or by a piece of evidence, and stops
  thinking about it.
- When the question comes due, the session holding it is woken once, by
  the pass that already covers that session, and finds the question in
  front of it.
- A question that isn't due stays asleep, and a question answered or
  withdrawn before it comes due wakes nothing.
- No session is woken twice for one question, and no new resident process
  or in-session timer is needed.

## User Stories

1. **A review session's check comes due on the schedule.** As a reviewer
   reading a review session that `niwa watch --once` staged, I want the
   session to set its question to come due when the author's follow-up
   pull request merges, so that once it merges the next scheduled pass
   resumes the session with the question in front of it while I run
   nothing.
2. **A dispatched worker's production check wakes through the observer.**
   As a developer who dispatched a worker with `niwa dispatch` to ship a
   release, I want the worker to hold "is the new version healthy in
   production" due a week after release, so that the observer's pass wakes
   it once when the week is up and nothing else in niwa wakes it a second
   time.
3. **A question that isn't due stays asleep.** As the same developer, I
   want a question due tomorrow to leave its session idle through tonight's
   passes, so that a session is never woken early.
4. **A question answered early never wakes.** As a coordinator who answers
   a worker's held question before its due time, I want nothing to wake
   for it when the time passes, so that a closed question costs nothing.
5. **A wake that can't happen yet waits.** As a developer typing in a
   session when its question comes due, I want the wake held until I've
   stepped away, so that niwa never interrupts a person.

## Requirements

### Declaring a due condition

**R1. A due condition on a held question.** A session raising a question
can attach exactly one due condition to it. The condition is kept with the
question's own record in koto, and koto's listing of open questions shows
it. A question with no due condition behaves exactly as today.

**R2. A closed set of condition kinds.** A due condition is one of three
kinds, and nothing else:
- **time**: a UTC time, to the minute.
- **merged**: a named pull request, given as owner, repository and number,
  has merged.
- **tag**: a named tag exists in a named repository.

**R3. Strict parsing.** A condition that isn't exactly one of the three
kinds, or that carries free text, a URL, a command, or a repository outside
the workspace's configured repositories, is refused when the question is
raised, with an error naming the condition and the reason. A refused
condition records no question.

### Deciding that a question is due

**R4. Due means open and met.** A question comes due when its condition is
met and the question is still open: not answered, settled or withdrawn.
A question that is closed before its condition is met never comes due.

**R5. Evaluated on the scheduled pass.** The scheduled `niwa watch --once`
pass evaluates due conditions, for questions held by the review sessions it
staged and by sessions `niwa dispatch` started in that workspace. Each
condition is read with the access the pass already has: the clock for a
time condition, and the GitHub token the pass already uses for a merged or
tag condition.

**R6. Unreadable is not due.** A condition the pass can't read (GitHub
unreachable, a rate limit, a repository it can't see) counts as not due on
that pass, is recorded in the pass's status, and is read again on the next
pass.

### Waking the session that holds it

**R7. Review sessions wake from the scheduled pass.** When a question held
by a review session that `niwa watch --once` staged comes due, the same
scheduled pass wakes that session in place, under the same session id and
the same containment a review continuation runs under today, with a fixed
prompt that names the question's identity.

**R8. Dispatched sessions wake only through the observer.** The scheduled
pass never wakes a session `niwa dispatch` started. When such a session's
question comes due, the pass leaves a due notice for that session, naming
only the session and the question's identity, and the session observer's
pass reads it and wakes the session through its own wake path, the single
wake path for dispatched sessions.

**R9. Once per question.** Each question that comes due wakes its session
at most once, whichever path wakes it. A wake is recorded against the
question's identity before it is delivered, and a question with a recorded
wake is never woken again by either pass.

**R10. The question in front of the session.** The prompt a woken session
receives names the question's identity and says it has come due. It
carries no text read from the question record, a pull request, or anything
else the session or a third party wrote.

**R11. Deferred, not dropped.** When the session can't be woken on this
pass (a person active in it, a dialog standing, a background task running,
a hold for a person on it, the runner's daemon down, or, for a dispatched
session, the observer not allowed to act on this host), the wake waits for
a later pass and is not recorded as delivered. The reason shows in the
pass's status or the observer's record.

**R12. Holder gone.** When the session holding a due question no longer
exists, nothing is woken. The question stays open with its recipient, and
the pass records once that its holder is gone.

**R13. No new session records.** Waking a review session writes no session
mapping and no dispatch marker, and starts no session outside
`niwa dispatch` and `niwa watch --once`.

### Carrying on after the wake

**R14. A waiting shirabe run carries on.** A shirabe run that ended waiting
on a question carries on through its own entry point once that question
comes due, the same way it carries on when the question is answered. The
due signal is distinct from an answer: it reaches the run as "due", and
records no answer on the asker's behalf.

### Visibility

**R15. Readable record.** `niwa watch status` shows, for the last pass, how
many due questions it found, how many sessions it woke, how many wakes it
deferred and why, and how many due notices it left for the observer. The
observer's record shows each wake it delivered for a due question with the
question's identity.

### Non-functional

**R16. No resident process.** The feature adds no resident process and no
timer inside a session. Between scheduled passes, the only niwa process
running is the session observer, as before.

**R17. Timeliness.** A review session is woken within one scheduled
interval of its question coming due, and a dispatched session within one
scheduled interval plus one observer interval, absent a deferral under R11.

**R18. Bounded cost.** Reading open questions and their conditions fits the
pass's existing time budget. A slow or failing koto read skips the due step
for that pass and records why; it never fails the pass or delays its
review staging.

**R19. Works with koto absent.** On a host without koto, or with a koto too
old to record due conditions, the due step does nothing, and both passes
behave as they do today.

## Acceptance Criteria

The first four criteria are the feature's evidence, one each.

- [ ] **AC1 (review session woken by the scheduled pass).** A reviewer has
  a review session that `niwa watch --once` staged set a question to come
  due at a time two minutes ahead, runs nothing, and after the first
  scheduled pass past that time finds the same session (same session id)
  resumed with a prompt naming that question's identity.
- [ ] **AC2 (dispatched session woken once, by the observer).** A reviewer
  has a session `niwa dispatch` started set a question to come due at a
  time two minutes ahead. After the next scheduled pass and observer pass
  past that time, the observer's record shows one wake for that question's
  identity, the session is resumed with a prompt naming it, the scheduled
  pass's log shows a due notice and no wake of its own, and after three
  more passes of each there is still exactly one wake recorded for that
  question.
- [ ] **AC3 (not due stays asleep).** A reviewer sets a question to come
  due one day ahead, lets a scheduled pass and an observer pass run, and
  finds the session idle, not woken, with no wake and no due notice
  recorded for the question.
- [ ] **AC4 (answered early wakes nothing).** A reviewer sets a question to
  come due two minutes ahead, answers it before then, and after the first
  passes past that time finds no wake, no due notice and no deferral
  recorded for it.
- [ ] **AC5 (merged condition).** A question set to come due when a named
  pull request merges stays asleep while the pull request is open, and its
  session is woken by the first pass after it merges.
- [ ] **AC6 (tag condition).** A question set to come due when a named tag
  exists stays asleep until the tag is pushed, and its session is woken by
  the first pass after that.
- [ ] **AC7 (refused conditions).** Raising a question with a condition
  outside the three kinds, with free text or a URL in it, or naming a
  repository outside the workspace, fails with an error naming the reason,
  and no question is recorded.
- [ ] **AC8 (unreadable condition).** With GitHub unreachable during a
  pass, a merged condition is not treated as due, the pass's status names
  the unreadable condition, and the session is woken by the first pass
  after GitHub is reachable and the pull request has merged.
- [ ] **AC9 (deferral).** A question comes due while a person typed in its
  session within the last few minutes. The pass records a deferral with
  that reason and no wake; once the person has been idle past the
  patience window, a later pass wakes the session once.
- [ ] **AC10 (holder gone).** A question comes due after its session's
  instance was removed. No session is woken, the question is still open
  for its recipient, and the pass records "holder gone" once across
  repeated passes.
- [ ] **AC11 (no new session records).** After a review session is woken
  for a due question, its workspace has no new session mapping and no new
  dispatch marker.
- [ ] **AC12 (fixed prompt).** A question whose text and pull request
  carry an instruction-like string produces a wake prompt that contains
  neither, only the fixed wording and the question's identity.
- [ ] **AC13 (shirabe run carries on).** A `/scope` or `/work-on` run that
  ended waiting on a question with a due condition carries on past the
  wait when its session is woken for that question, without an answer
  being recorded, and the question's record still shows no answer.
- [ ] **AC14 (status).** After a pass that woke one review session,
  deferred one wake and left one due notice, `niwa watch status` reports
  those three counts and the deferral's reason.
- [ ] **AC15 (no resident process).** With scheduling installed and a due
  question pending, listing the host's processes between passes shows no
  niwa process other than `niwa observe run`.
- [ ] **AC16 (koto absent).** On a host without koto, a scheduled pass
  completes with the same outcome it has today and records that the due
  step was skipped.

## Out of Scope

- **The observer's wake path.** How the observer stops and wakes a
  dispatched session, its limits, its arming and its prompt rules belong to
  the session observer's own work. This feature leaves a due notice and
  relies on that path to act on it.
- **Any new resident process or timer.** Due questions ride the scheduled
  pass and the observer's pass that already exist.
- **Answering the question.** A woken session gets the question back; what
  it concludes, and whether it settles the question, is its own work.
- **Sessions outside niwa's two launch paths.** Sessions a person started
  by hand, or anything niwa neither dispatched nor staged for a review, are
  never woken.
- **Lineage and authority of watch-started sessions.** Which root share a
  review session runs under, and its place in a dispatch lineage, are
  settled elsewhere.
- **The next-stage trigger on an accepted artifact.** This feature may
  reuse that integration seam where it exists, but doesn't define it.
- **Reminders to people.** A due question wakes a session, not a person.
- **More condition kinds.** A published release, a CI result, a metric
  threshold or any condition needing a new credential are later work.

## Known Limitations

- **The observer has to be watching the session.** A dispatched session
  can only be woken through the observer while the observer still watches
  it. The observer today stops watching a session once it classes it
  finished (its process ended after a clean turn) or gone, so a dispatched
  session that holds a due question needs to stay in, or return to, the
  watched set until the question closes. That is a change to the observer,
  which belongs to the session observer's work. Until it lands, AC2 passes
  only for a session whose process is still alive and idle.
- **Up to one interval late.** A question is woken on the first pass after
  it comes due, so a time condition can fire up to one scheduled interval
  (five minutes by default) late, plus the observer's interval for a
  dispatched session.
- **Scheduling must be installed.** On a host where `niwa watch schedule`
  isn't installed, nothing evaluates due conditions; a person running
  `niwa watch --once` by hand gets the same evaluation.
- **One condition per question.** A question can't combine a time and a
  piece of evidence. A check that needs both is raised as two questions.

## Decisions and Trade-offs

**How a due condition is declared.** Decided: the session declares it when
it raises the question, as one condition from a closed set of three kinds
(a time, a merged pull request, an existing tag), stored on koto's question
record and shown in koto's open-question listing. Alternatives: a separate
niwa file per question, which would split the question's state across two
stores that can disagree; a free-form condition or a command to run, which
would let any text a session read become something niwa executes; time
only, which can't express "once the follow-up merges" and pushes every such
check into polling. The three kinds are the ones shirabe's coordinator
already uses as pause conditions, and each is one read the scheduled pass
can already make with its existing token.

**How the observer's pass learns a dispatched session's question has come
due.** Decided: the scheduled pass evaluates every due condition and, for a
dispatched session, leaves a due notice that names only the session and the
question's identity; the observer's pass reads the notice and wakes the
session through its own wake path. Alternatives: the observer evaluating
conditions itself, which would give it GitHub access and koto reads it
doesn't have today and would run them every two minutes; the scheduled pass
waking dispatched sessions directly, which would create a second wake path
for them. The notice keeps one evaluator and one wake path for each kind of
session.

**Due is a signal, not an answer.** Decided: a question coming due records
no answer. The session gets the question back and settles it itself.
Recording "due" as an answer would put words in the asker's mouth and would
let a coordinator's later answer look like a second answer.

**One wake per question, recorded before delivery.** Decided: the wake is
recorded against the question's identity before it's delivered, so a crash
mid-wake can lose a wake but never repeat one. Alternatives: record after
delivery, which risks a second wake after a crash; reuse the existing
delivery ledger, which keeps no question identity and holds only recent
entries.

## Downstream Artifacts

- `docs/designs/DESIGN-due-question-wake.md` (planned) -- how the due step,
  the due notice and the wake record are built.
