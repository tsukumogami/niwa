---
schema: prd/v1
status: In Progress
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
  stays asleep, a question closed first wakes nothing, no session is woken
  twice for one question, and no new resident process exists.
absorbed:
  - docs/briefs/BRIEF-due-question-wake.md
---

# PRD: A question that comes due wakes the session that holds it

## Status

In Progress

Absorbed [BRIEF-due-question-wake](docs/briefs/BRIEF-due-question-wake.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** Some questions can't be answered when they're asked:
a production check a week after a release, a re-check once a follow-up
pull request merges. A session that raises one today ends its turn and
goes idle, and nothing knows the question has a "later" attached, so it
wakes only if a person or a coordinator happens to remember it. Holding a
session open for days to watch the clock, or arming a timer inside it that
dies with the session, are the only alternatives. niwa already runs two
passes with nobody present, the scheduled `niwa watch --once` pass and the
session observer's pass, and neither can tell that a held question has come
due.

**The outcome a user should get.** A developer, or the reviewer reading a
staged review, lets a session set a question to come due at a time or when
a piece of evidence exists, and stops thinking about it. When it comes due,
the session holding it is woken once, by the pass that already covers it,
with the question in front of it. A question not yet due stays asleep, one
answered first wakes nothing, and no two parts of niwa wake a session twice
for one question.

**Who it serves.** The reviewer of a review session `niwa watch --once`
staged, the developer who dispatched a worker with `niwa dispatch`, and the
coordinator who may answer a held question before it comes due.

**Where it ends.** In: attaching a due condition to a held question,
deciding on an existing pass that it has come due, waking a staged review
session from the scheduled pass, telling the observer's pass that a
dispatched session's question is due, the observer waking that session
through the act it already has, waking once with a record, and a
waiting shirabe run carrying on. Out: changes to how the observer stops,
wakes and limits a session (except the shared lock its acts now take,
under Out of Scope), any
new resident process or timer, answering the question, sessions niwa
neither dispatched nor staged, lineage and authority of watch-started
sessions, the next-stage trigger on an accepted artifact, and reminders to
people.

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
cron), every 5 minutes unless the developer chose another interval at
install, and can resume a review session it staged, but only when the pull
request gets a new head. The session observer, `niwa observe run`, passes
every 120 seconds over the sessions `niwa dispatch` started and wakes one
that's stuck on a dialog, but leaves an idle session alone. Neither pass
can tell that a question a session holds has come due. Work that's meant
to close on a later production check is what makes this pressing: that
check needs a held question that wakes its session on time without anyone
holding a session open.

## Goals

- A developer, or the reviewer reading a staged review, lets a session set
  a question to come due by a time or by a piece of evidence, and stops
  thinking about it.
- When the question comes due, the session holding it is woken once, by
  the pass that already covers that session, and finds the question in
  front of it.
- A question that isn't due stays asleep, and a question answered, settled
  or withdrawn before it comes due wakes nothing.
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
4. **A question closed early never wakes.** As a coordinator who answers
   a worker's held question before its due time, I want nothing to wake
   for it when the time passes, so that a closed question costs nothing.
5. **A wake that can't happen yet waits.** As a developer typing in a
   session when its question comes due, I want the wake held until I've
   stepped away, so that niwa never interrupts a person.
6. **A condition that can't be met is visible.** As a reviewer whose
   session set a question to come due when a pull request merges, I want
   to see in `niwa watch status` that the pull request was closed without
   merging, so that I know the question will never wake on its own.

## Requirements

Two terms are kept apart throughout. A *question with a due condition* is
an open question raised with a condition, whether or not the condition
has been met. A *question that has come due* is one whose condition a
pass has read as met. "Due question" on its own means the second.

### Declaring a due condition

**R1. A due condition on a held question.** A session raising a question
can attach at most one due condition to it. The condition is kept with the
question's own record in koto, and koto's listing of open questions shows
it. A question raised with no due condition behaves exactly as today.

**R2. A closed set of condition kinds.** A due condition is one of three
kinds, and nothing else:
- **time**: a UTC time, to the minute. It is met when a pass's clock reads
  that minute or later. A time already past when the question is raised is
  accepted and is met on the first pass.
- **merged**: a pull request named by owner, repository and number. It is
  met when GitHub reports that pull request merged.
- **tag**: a tag name in a repository named by owner and repository. It is
  met when GitHub reports a tag of that name in that repository, of any
  tag type.

A condition is read fresh on every pass until its question is woken or
closed; nothing remembers a condition as met between passes.

**R3. Strict parsing.** A condition is refused when the question is raised,
for exactly one of three reasons, which the error names along with the
condition: an unknown kind (anything but the three above); malformed fields
(a field missing, a field the kind doesn't have, a value that isn't the
field's form, such as a URL or a command where a number or name belongs);
or a repository outside the workspace's configured repositories. A second
condition on one question is refused as malformed, and so is a time more
than 90 days after the question is raised. A refused condition records no
question.

### Deciding that a question is due

**R4. Due means open and met.** A question comes due when its condition is
met and the question is still open, meaning koto records no answer,
settlement or withdrawal for it. A question closed before its condition is
met never comes due.

**R5. Finding the holder.** The session that holds a question is the agent
session whose koto anchor the raising koto session belongs to. niwa finds
the open questions of a session through a koto command, keyed by the agent
session id niwa already records for that session (in a review session's
staged record, or a dispatched session's watched marker), and never by
reading koto's store directly. A question's identity is the pair koto
already gives it: the raising koto session's name and the question's
decision id, written `<session>/<decision id>`.

**R6. Evaluated on the scheduled pass.** The scheduled `niwa watch --once`
pass evaluates due conditions, for questions held by the review sessions it
staged in that workspace, by the dispatched sessions whose watched
markers name that workspace, and by dispatched sessions an earlier pass
found holding a question with a due condition whose marker has since
been dropped. A time condition is read from the clock, and
a merged or tag condition with the GitHub token the pass already uses; no
new credential is configured.

**R7. Unreadable is not due.** A condition the pass can't read on a pass
(GitHub unreachable, a rate limit, a repository the token can't see) is
not due on that pass, is named in that pass's status with the reason, and
is read again on the next pass.

**R8. Can't be met.** A merged condition whose pull request GitHub reports
closed without merging is not due. The pass names it in its status once as
"can't be met" and the question stays open with whoever it is addressed
to. If the pull request is reopened and later merges, the condition is met
on the next pass after that.

### Waking the session that holds it

**R9. Review sessions wake from the scheduled pass.** When a question held
by a review session that `niwa watch --once` staged comes due, the same
scheduled pass wakes that session in place, under the same session id,
after the two checks a review continuation makes today, with no new
check of its own (the continuation's existing record, liveness and
saved-options refusals still apply and release the wake):
the review settings are re-applied and their digest matches the one the
session was staged with, and the session's sandbox setting is kept. When
either check fails, the session is not woken and the pass's status names
the question and the failed check. One more case refuses the wake: a
review session whose last head continuation stopped unconfirmed is held
for a person until it is dismissed, and is never woken for a due
question; the status names the question with reason `halted` on each
pass until the hold is cleared or the question closes. This is a refusal, not one of R14's deferrals. A pass that continues the session for a
new pull request head doesn't also wake it for a due question: the
continuation leaves a turn running, which defers the due wake under R14,
and the first pass after that turn ends delivers it. No pass resumes one
session twice.

**R10. Dispatched sessions wake only through the observer.** The scheduled
pass never wakes a session `niwa dispatch` started. When such a session's
question comes due, the pass leaves a due notice for that session, naming
only the session and the question's identity. The observer's next pass
reads the notice and wakes the session through its own wake path, the
single wake path for dispatched sessions. Today the observer wakes a
session stuck on a dialog, and work in flight adds bringing back a stopped
session and telling a session its parent is gone; acting on a due notice
is one more reason to act, taken through the same act, record and limits,
and ordered after those others so a session gets one act at a time.
Before it wakes, the observer checks the question is still open with the
session, reading koto through the workspace's question-owner command as
the orphan return does, and drops the notice without waking if it isn't.
A workspace with no such command gets notices and no dispatched wakes. A
notice stays until the observer sends that wake (delivered or sent but
unconfirmed), the question closes,
or the session is gone (R15); the scheduled pass removes a notice in
either of the last two cases.

**R11. Once per question.** Each question that comes due wakes its session
at most once, whichever path wakes it. Whoever wakes the session (the
scheduled pass for a review session, the observer for a dispatched one)
records the wake against the question's identity before delivering it, and
a question with a recorded wake is never woken again by either pass, apart
from the two cases Known Limitations names (a dispatched session's record
lost with its observer state before it is copied, then the session planted
again under the same id; and a question reopened more than 7 days after
koto first read it closed, which can be woken once per such reopening). A crash mid-wake loses the wake rather than
repeating it.

**R12. One wake for several questions.** Whoever wakes a session wakes it
once for every question due for it at that moment: the scheduled pass for
every due question a review session holds on that pass, the observer for
every due notice pending for a dispatched session on its pass, whichever
scheduled passes left them. The one wake names up to 10 of those
questions, oldest first (for the observer, by when the notice was
left), and the rest go in the next wake; each question
gets its own wake record.

**R13. The question in front of the session.** The prompt a woken session
receives is fixed wording plus, for each question that came due, its
decision id and the woken session's own anchor. It carries no text read
from a question record, a pull request, a tag, or anything else a session
or a third party wrote. That rules out the raising koto session's name,
which a session chooses: niwa uses it to key its own files but never puts
it in a prompt. A decision id is digits koto generates, and the anchor is
built from the session id niwa itself records, so neither is text anyone
else wrote. The woken session reads the questions themselves through koto
at its own anchor. That prompt is the exact end of the task the session
receives. Anything in front of it comes from the session-resuming
machinery niwa already has, not from the due feature: its own fixed
wording about calls the session had open (their names and capped,
escaped inputs, which the session itself made) and a note naming the
session's own worktree path (which can contain a name the session chose
for its worktree). None of the text this requirement rules out
appears anywhere in the task.

**R14. Deferred, not dropped.** A wake waits for a later pass, and is not
recorded as delivered, when any of these holds for the session at that
pass:
- a fact needed for any check below can't be read;
- a person typed in it within the last 30 minutes;
- it is standing on a permission prompt or a question dialog;
- a turn or a background task is still running in it;
- it holds a hold-for-person record;
- the runner's daemon isn't running;
- for a dispatched session only, the observer isn't allowed to act on this
  host (recorded as a wake it would have made, as for the observer's other
  acts), or the session's authority doesn't let the observer act on it
  unasked (the same rule as for the observer's other acts);
- for a dispatched session only, the session is stopped and left to the
  observer's rules for stopped sessions, or the observer already has
  another act for it queued, running or owed (getting it past a dialog,
  bringing it back from a stop, or telling it its parent is gone), which
  goes first;
- the observer's own limits are reached for the session or the host: 6
  delivered wakes for the session in 24 hours, 12 acts on the host in an
  hour, and for a dispatched session 3 attempts without the session
  moving in between (the attempt count the observer's dialog and orphan
  acts keep; bringing a session back from a stop keeps its own). A due
  wake counts against these together with every other wake the observer
  makes, which bounds how often a session can
  schedule its own wake. A wake counts once however many questions it
  names, and a wake refused before anything was sent doesn't count as
  delivered.

The list is closed: a lock not taken in time or a re-check that can't be
answered is a fact that can't be read. The scheduled pass checks it for a review session and
the observer checks it for a dispatched session, and the reason shows in
the pass's status or the observer's record.

**R15. Holder gone.** When the session holding a due question no longer
exists (its instance was removed, or the runner no longer lists it,
whether or not the observer still keeps a marker for it), nothing is
woken and no due notice is left for it. "No longer lists" means the
listing was read and the session isn't in it; a listing that can't be
read says nothing about the session, and the wake waits (R14). The question stays open with whoever koto has it
addressed to, and the pass's status names the question as "holder gone" on
the first pass that finds it and not again. A gone session's question
that hasn't come due within 90 days of being raised is named "holder
gone" then, so a gone session isn't read forever.

**R16. No new session records or processes.** Waking a session for a due
question starts no new session: the woken session keeps its session id. It
writes no session mapping and no dispatch marker.

### Carrying on after the wake

**R17. A waiting shirabe run carries on.** A `/scope` or `/work-on` run
that ended waiting on a question carries on when that question comes due,
the same way it carries on when the question is answered: re-invoking its
entry point continues the run past the wait instead of refusing while the
question is open. The entry point's output names the question as due, not
answered, and no answer is recorded on anyone's behalf.

### Visibility

**R18. Readable record.** `niwa watch status` shows, for the last pass,
the number of due questions it found, sessions it woke, wakes it deferred
with each reason, due notices it left for the observer, conditions it
couldn't read, conditions that can't be met, and holders gone, using the
status words `unreadable`, `cant-be-met` and `holder-gone`. The
observer's record shows each wake it delivered for a due question, with
the question's identity.

### Non-functional

**R19. No resident process.** The feature adds no resident process and no
timer inside a session. Between scheduled passes, the only niwa process
running is the session observer, as before.

**R20. Timeliness.** Absent a deferral under R14, a review session is woken
by the first scheduled pass that starts at or after its question comes due,
and a dispatched session by the first observer pass that starts after the
scheduled pass that left its due notice.

**R21. Bounded cost.** The due step's evaluation (its koto and GitHub
reads) and the start of every wake fall within 30 seconds of a pass. When
the 30 seconds run out, or a koto read fails, the due step ends for that
pass: conditions not yet evaluated, and due questions whose wake hasn't
started, wait for the next pass, and the pass's status records why the
step ended. A wake already started when the 30 seconds run out runs to
completion under the review continuation's own time limits, so a wake is
never cut off between its record and its delivery. The pass still completes its
review staging with the outcome it would have had without the due step.
Two scheduled passes never run the due step at the same time in one
workspace: the pass lock that already serializes passes covers it. A pass
evaluates at most 10 questions with a due condition per session, oldest
raised first, not counting questions it has already woken the session
for or already reported "holder gone"; the
rest wait for a later pass and the status counts them as over the cap. A
workspace can turn the due step off in its configuration, and the status
then records it as disabled.

**R22. Works without a capable koto.** On a host without koto, or with a
koto that can't record due conditions, the due step does nothing beyond
recording that it was skipped and why, and both passes behave as they do
today.

## Acceptance Criteria

In each criterion, "a session raises a question due at T" means the tester
has that session run `shirabe question raise` with a due condition. A
test may control the clock niwa reads in place of waiting on real time.
"Names the question" means the text contains its decision id and the
woken session's anchor (R13); a record or status "names the question"
when it contains the identity as R5 defines it. The first four criteria are the feature's evidence, one each.

- [ ] **AC1 (review session woken by the scheduled pass).** A review
  session that `niwa watch --once` staged raises a question with a time
  condition two minutes ahead. The tester runs nothing else. The first
  scheduled pass that starts after that time resumes the same session (same
  session id), with a prompt naming that question.
- [ ] **AC2 (dispatched session woken once, by the observer).** A session
  `niwa dispatch` started, whose process is still alive and idle, in a
  workspace with a question-owner command configured and the observer
  allowed to act, raises a question with a time condition two minutes
  ahead. After the first
  scheduled pass past that time and the observer pass that follows it, the
  observer's record shows one wake for that question's identity, the
  session is resumed with a prompt naming it, and the scheduled pass's
  status shows one due notice and no wake of its own. After three more
  passes of each, there is still exactly one wake recorded for that
  question.
- [ ] **AC3 (not due stays asleep).** A session raises a question with a
  time condition one day ahead. After a scheduled pass and an observer
  pass, the session is not woken, and no wake and no due notice exist for
  the question.
- [ ] **AC4 (closed early wakes nothing).** Three sessions each raise a
  question due two minutes ahead; before then the tester answers the first,
  settles the second and withdraws the third. After the first passes past
  that time, none of the three sessions is woken, and no wake, due notice
  or deferral exists for any of the three questions.
- [ ] **AC5 (listing and no-condition).** After a session raises a question
  with a due condition, koto's open-question listing for that session shows
  the condition. A question raised with no condition shows none, and three
  scheduled passes and three observer passes later its session has not
  been woken for it.
- [ ] **AC6 (merged condition, review session).** A review session raises
  a question due when a named pull request merges. Passes while the pull
  request is open leave the session asleep, and the first scheduled pass
  after it merges wakes the session.
- [ ] **AC7 (tag condition, review session).** A review session raises a
  question due when a named tag exists. Passes before the tag is pushed
  leave the session asleep, and the first scheduled pass after it is
  pushed wakes the session.
- [ ] **AC8 (time in the past).** A session raises a question with a time
  condition one hour in the past. The first scheduled pass treats it as
  due.
- [ ] **AC9 (refused conditions).** Raising a question fails, recording no
  question, for each of: a fourth kind (`release`), a time with text after
  the minute, a merged condition given as a URL, a condition containing a
  shell command, two conditions on one question, a time more than 90 days
  ahead of the raise, and a merged and a tag condition each naming a
  repository not in the workspace. Each error
  names the condition and its reason from R3.
- [ ] **AC10 (unreadable condition).** For each of GitHub unreachable,
  GitHub answering with a rate-limit error, and a repository the token
  can't see, a pass leaves a merged condition not due and its status names
  the condition and the reason. Once the read succeeds and the pull
  request has merged, the next pass treats it as due.
- [ ] **AC11 (can't be met).** A pull request named by a merged condition
  is closed without merging. The next pass's status names the condition
  "can't be met", later passes don't repeat it, and the session is not
  woken. When the pull request is then reopened and merged, the next pass
  wakes the session.
- [ ] **AC12 (deferral reasons).** For each reason in R14, a session whose
  question has come due is put in that state before the pass. The pass (or
  the observer, for a dispatched session) records a deferral naming that
  reason and wakes nothing; on a host where the observer isn't allowed to
  act, its record says it would have woken the session, as it does for
  every act it can't take there. Once the state clears (for a person, 30
  minutes after their last input), a later pass wakes the session once.
- [ ] **AC13 (holder gone).** For a review session whose instance was
  removed, and for a dispatched session the runner no longer lists, a held
  question comes due. No session is woken, koto still reports the question
  open, the pass's status names it "holder gone" on the first pass and not
  on the two passes after, and no due notice for it remains. With the
  runner's session listing made unreadable instead, the same session is
  not reported "holder gone": its wake is deferred, its notice stays, and
  once the listing reads again a live session is woken as normal. A
  dispatched session that goes away while its question's time condition
  is still in the future is reported "holder gone" on the first pass
  after that time, not before. A gone session's question with a merged
  condition that never comes true is reported "holder gone" on the first
  pass more than 90 days after it was raised.
- [ ] **AC14 (several questions, one wake).** A session raises two
  questions with the same time condition. The pass that finds them due
  wakes the session once, with a prompt naming both questions, and two
  wake records exist.
- [ ] **AC15 (no double wake on a crash or a race).** A scheduled pass is
  killed after it records a review session's wake and before it delivers
  it. The next pass doesn't wake the session for that question, and the
  record shows that wake as started and not confirmed. Separately, a
  scheduled pass started while another holds the workspace's pass lock
  runs no due step.
- [ ] **AC16 (no new session).** After a session is woken for a due
  question, the runner's session list holds no new session id, and the
  workspace has no new session mapping and no new dispatch marker.
- [ ] **AC17 (fixed prompt).** A question whose text, whose raising koto
  session's name, and whose pull request's title and body, contain an
  instruction-like string produces a wake whose whole task contains none
  of that text anywhere, and ends exactly with the fixed wording, the
  decision id and the woken session's anchor.
- [ ] **AC18 (shirabe run carries on).** A `/scope` run and a `/work-on`
  run each end waiting on a question with a time condition two minutes
  ahead. Before the time, re-invoking each refuses with the question still
  open. After the question comes due, re-invoking each continues past the
  wait, its output names the question as due, and koto's record of the
  question shows no answer.
- [ ] **AC19 (status).** After a pass that found three due questions, woke
  one review session, deferred one wake and left one due notice,
  `niwa watch status` reports those counts and the deferral's reason, and
  the observer's record has an entry naming the notice's question when it
  delivers that wake. Passes that met an unreadable condition, a condition
  that can't be met, and a holder gone each report that count as 1.
- [ ] **AC20 (no resident process).** With scheduling installed and a due
  question pending, a process listing taken 60 seconds after a scheduled
  pass exits shows no niwa process other than `niwa observe run`.
- [ ] **AC21 (slow or failing koto).** With koto made to hang on its
  question listing, a scheduled pass ends its due step within 35 seconds of
  starting it, records why in its status, and still stages a review for a
  newly requested pull request in that same pass. With koto made to exit
  with an error instead, the same holds. No wake starts in either case, so
  the 35 seconds bound the whole due step.
- [ ] **AC22 (koto absent or too old).** On a host without koto, and on a
  host with a koto release that can't record due conditions, a scheduled
  pass completes with the outcome it has today and its status records that
  the due step was skipped and why.
- [ ] **AC23 (closed after the notice).** A dispatched session's question
  comes due and the scheduled pass leaves a due notice; the tester answers
  the question before the observer's next pass. That pass wakes nothing
  and the notice is gone.
- [ ] **AC24 (review checks fail).** A review session's question comes due
  after the workspace's review settings changed so their digest no longer
  matches. The session is not woken and the pass's status names the
  question and the failed check.
- [ ] **AC25 (new head and due question together).** On one scheduled pass,
  a review session's pull request has a new head and its question has come
  due. That pass resumes the session once, for the new head, and records
  the due wake as deferred with the running-turn reason. The first pass
  after that turn ends resumes it once more, with a prompt naming the
  question.
- [ ] **AC26 (outside niwa's sessions).** A question held by a session a
  person started by hand, and one held by a session in another workspace,
  each come due. A pass in this workspace wakes neither and leaves no due
  notice for either.
- [ ] **AC27 (shared wake limits).** A dispatched session that has had 6
  delivered observer wakes within 24 hours, at least one of them for a
  dialog and at least one for a due question, has another question come
  due. That
  wake is deferred with the reason naming the daily limit, and is
  delivered on the first pass after 24 hours have passed since the
  earliest of the six. Raising and closing questions in between doesn't
  shorten the wait.
- [ ] **AC28 (halted review session).** A review session whose last head
  continuation stopped unconfirmed and is held for a person has a question
  come due. Each pass leaves it unwoken, writes no wake record, and names
  the question in status with reason `halted`; once the hold is cleared,
  the next pass wakes it once.

## Out of Scope

- **The observer's wake mechanics.** How the observer stops and wakes a
  dispatched session, its arming, its limit values and its prompt rules
  belong to the session observer's own work and stay as they are; this
  feature lets the scheduled pass count review wakes against those
  limits, under a lock both writers take. One change reaches the
  observer's existing acts: under that lock a dialog act can now be
  skipped for a pass with `act-pending` when another command holds the
  session, or refused with `host-limit` by the re-check. This feature
  adds a due path that uses them: reading the due notice, re-checking the
  question, waking through the observer's existing act, writing its
  record line, and keeping a session that holds a due question watched.
  It is built here, against the file and field contract the design fixes,
  and the session-watch work reviews it. AC2, the dispatched halves of
  AC12 and AC13, AC19's observer record, AC23 and AC27 can't pass until
  it lands; the review-session ACs don't depend on it.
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
  session that holds a question with a due condition needs to stay in, or
  return to, the
  watched set until the question closes. That is a change to the
  observer that this feature makes, and only for a session the runner
  still lists, on an armed host, for at most 90 days (below). Until it lands, AC2 holds only for a session whose process
  is still alive and idle, as AC2 states.
- **A finished holder is watched only on an armed host, and for at most
  90 days.** Keeping a finished session watched exists only so the
  observer can wake it, so a host where the observer isn't armed to act
  (`niwa observe arm`) stops watching a finished session as it does
  today. The keep doesn't check the session's authority, though: a
  finished holder whose authority refuses the wake is still kept, up to
  the same 90 days, and the observer records once that it won't be woken. The only exception is a wake already started or just sent,
  which holds the session for at most a day so the wake can finish and
  its record can be copied, unless a fault keeps it longer for as long
  as the fault lasts: a finished wake whose result can't be recorded,
  or a held lock. A state file that can't be read or written otherwise
  drops the session as today. On an armed host the keep lasts at most 90
  days, plus that same day at most for a wake already sent or started,
  from the first time the observer sees the session finished,
  whatever the question's condition, and a later wake doesn't restart
  that count. So a merged or tag condition that never resolves, or a
  chain of questions someone plants for the session, can't keep the
  observer running for good. A question still open when the observer stops watching keeps its
  notice, and its session is woken only if a later dispatch or resume
  puts it back in the watched set.
- **A day of unreadable job listings stops watching a finished holder.**
  An unreadable listing says nothing about the session, so the observer
  keeps watching a finished holder through it. But no fresh coverage is
  written while the listing can't be read, and after 24 hours of that
  the observer stops watching; its notices stay, and it is woken again
  only if a later dispatch or resume puts it back in the watched set.
- **A dispatched holder whose instance was deleted by hand stays
  covered.** niwa's own removal takes a session's job entry with its
  instance, so the holder reads as gone. A person who deletes only the
  instance directory, leaving the job entry listed, leaves a dispatched
  holder the scheduled pass doesn't name `holder-gone`. The observer may
  class it gone and attempt no wake, or, if it doesn't, any wake it
  attempts is refused with nothing sent; its host act is given back at
  the next pass, though until then it takes one of the host's hourly
  act slots. That holds for any standing refusal with nothing stopped
  that isn't held for an hour: it repeats every pass, so twelve such
  sessions keep the host at its act limit and refuse other wakes,
  review wakes included, for those sessions' lives (90 days for a
  finished holder) until the feature's off switch is set (a wake
  already owed runs on for up to 24 hours after that). Either
  way the session isn't woken, and its question stays open with its
  recipient until its job entry goes or the question closes.
- **A reaped holder isn't woken.** niwa's removal rule keeps a unit for a
  person's recent activity, an interactive choice or a wait record, not
  for a due question. A finished worker with none of those is reaped
  within days, often before a merged or tag condition comes due. Its
  question is then named "holder gone" (R15) and stays open with whoever
  koto has it addressed to; nothing wakes the reaped session.
- **A session brought back under a new id isn't woken.** When the
  observer brings back a gone session by resuming it, the session can
  continue under a new id while its questions stay at the old one's
  anchor. The scheduled pass reads the old id as gone and names those
  questions "holder gone" (R15); the resumed session isn't woken for
  them.
- **Shared limits.** A due wake draws on the same per-session and
  per-host limits as the observer's other wakes, so a session that has
  spent its daily wakes on dialogs waits for a due wake, and the reverse.
- **A crash can lose a wake.** Because a wake is recorded before it's
  delivered (R11), a pass killed between the two never delivers that wake.
  The record shows the wake as started and not confirmed, and the pass's
  status counts it on every pass until its question closes, so a person can
  see it, but nothing retries it.
- **Two ways a wake can repeat.** This one and the reopened question
  below are the only repeats. The observer records a
  dispatched session's wake in its own state for that session, and the
  scheduled pass copies it to the workspace's record on its next pass. If
  the observer drops that state first, for a reason other than the
  due-question keep rule (the session classed gone, for instance), and a
  session is later planted again under the same id with the question
  still open, that question can be woken a second time.
- **A question reopened a week after it closed can be woken again.** koto
  works out whether a question is open on every read, and a readdress or
  the removal of the answering session can reopen it. The record that a
  question was woken is kept for 7 days after koto first reads it
  closed, so a reopening inside that window wakes nothing; one after it,
  with the condition still met, can wake the session once more.
- **A planted question acts like the session's own.** koto doesn't
  record who created a question, so an agent that can write koto
  sessions under another session's anchor can get that session woken
  (an `--interactive` one included) to read its text, or stopped and
  left stopped by closing the question between the stop and delivery,
  once per person resume. Denying agents writes to koto's session store,
  or the off switch, ends both.
- **A finished session waits for its first stamp.** Where a scheduled
  due step is running, a finished dispatched session stays watched until
  the next scheduled pass stamps whether it holds a due question, at most
  24 hours; a host with no schedule keeps nothing extra.
- **A session woken for 64 questions is woken no more.** The observer's
  per-session record of questions it has told a session about holds 64;
  once full, due wakes for that session stop, and its questions show as
  due only in its own reads.
- **Sessions the due path can't see.** A dispatched session that goes
  away before the scheduled pass first stamps it as covered is never
  reported as a holder gone, so AC13's count covers stamped sessions
  only. A session dispatched to Codex gets no observer marker and is
  never covered. The due store is per host: a question raised on one
  machine is not woken from another.
- **A due question is a reminder, not a release.** A woken run gets its
  question back to look at again; a question that needs an answer, such as
  an approval, still needs one, so a session can't free itself from a gate
  by giving the question a short due time.
- **Up to one interval late.** A question is woken on the first pass after
  it comes due, so a time condition can fire up to one scheduled interval
  late, plus the observer's interval for a dispatched session.
- **Scheduling must be installed.** On a host where `niwa watch schedule`
  isn't installed, nothing evaluates due conditions. A pass run by hand
  with `niwa watch --once` and no `--scheduled` doesn't evaluate them
  either: the due step runs only on the scheduled pass, under its pass
  lock.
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

**The deferral list is the observer's.** Decided: the reasons a wake waits
(R14) are the ones the observer already uses for leaving a session alone,
including its 30-minute window after a person's input, and the scheduled
pass applies the same list to review sessions. A second, different list
for review sessions would make the same session state wake through one path
and wait through the other.

**Due wakes count against the observer's limits.** Decided: a due wake is
one more of the observer's wakes, counted with the rest against its
per-session and per-host limits, not against a due cap of its own.
Alternatives: a separate cap of 3 due wakes a day, which would give one
session two daily budgets that can't see each other and let the observer
wake it up to 9 times a day. One count keeps the observer's existing bound
on how often a session is woken true for every reason it wakes one.

## Downstream Artifacts

- `docs/designs/DESIGN-due-question-wake.md` -- how the due step,
  the due notice and the wake record are built.
