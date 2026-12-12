---
schema: prd/v1
status: Draft
problem: |
  A dispatched worker that records a question in koto for the session that
  dispatched it, then ends its turn to wait, waits for good when that parent
  session is removed and nothing above it is left to own the question. niwa's
  session watcher leaves idle sessions alone, so nothing ever tells the worker.
goals: |
  A worker in that position gets one fixed message from the watcher's pass
  saying its parent is gone and the decision is its own again, and then
  decides within its own authority or asks a person on purpose. A worker whose
  parent is still there, or was taken on by a successor, or that recorded no
  question, is told nothing, and niwa never decides the question itself.
upstream: docs/briefs/BRIEF-orphan-decision-return.md
motivating_context: |
  The watcher gets a dispatched session stuck on a dialog moving
  (tsukumogami/niwa#696, tsukumogami/niwa#778), and two drafts let it read a
  session's koto questions through a workspace command (tsukumogami/niwa#783,
  tsukumogami/koto#926). A worker idle on a question to a vanished coordinator
  is the one idle case that work left out on purpose.
---

# PRD: orphan-decision-return

## Status

Draft

## Problem Statement

A coordinator dispatches workers with `niwa dispatch`. When a worker reaches a
decision that isn't its own, the escalation ladder tells it to record the
question in koto for the session that dispatched it and wait. The worker does,
and ends its turn. It's now idle: no dialog, nothing running, nothing armed to
wake it. The answer is meant to reach it when the coordinator replies.

Coordinators don't always stay. A person deletes a coordinator's session, or a
run is abandoned and its sessions are reaped. When the parent's session is gone
and no successor took its workers on, the question in koto still waits on a
session that will never read it, and nothing above that session is left to
take it over. The worker can't learn this. It sits idle on a question nobody
can answer until a person happens to look.

niwa's session watcher watches every dispatched session on a host, and gets a
session stuck on a dialog moving. It leaves idle sessions alone on purpose,
because a worker waiting on its coordinator's word isn't stuck. That rule is
right while the coordinator exists, and wrong in one case: the coordinator is
gone, so the wait can't end.

## Goals

- A worker whose parent session is gone for good, and that has an open koto
  question waiting on that parent with no live owner left above, gets one
  fixed message from niwa saying the decision it sent up is its own again.
- The worker can then carry on: decide within its own authority, or record the
  question in koto as open to a person and ask it, a dialog the watcher leaves
  standing.
- Every other idle worker is untouched: one whose parent is still there,
  stopped or idle; one whose coordinator was handed to a successor that took
  it on; one that recorded no question.
- niwa never answers, decides, withdraws or re-addresses the question.

## User Stories

- As the owner of a run whose coordinator I deleted, I want a worker that sent
  a question up to that coordinator to learn the decision is its own again, so
  that it carries on or asks me, instead of sitting idle until I find it.
- As a worker with a question its own authority covers, I want to be told my
  parent is gone, so that I record the decision myself and finish my task.
- As a worker with a question my authority doesn't cover, I want to be told my
  parent is gone, so that I record the question as open to a person and ask
  it, and have that dialog stand until the person answers.
- As a coordinator that is only idle or stopped, I want my workers left
  waiting on me, however long I take, so that nothing takes my decisions away
  while I can still come back.
- As a successor that took a coordinator's workers on, I want their questions
  to read as waiting on me and to see nothing sent to them, so that the
  handover holds.
- As a person reading the watcher's record, I want a line for each worker this
  considered, saying why it sent or didn't, so that I can tell a worker left
  waiting on purpose from one niwa couldn't decide about.

## Requirements

Terms used below. A *worker* is a session `niwa dispatch` started on this
host. Its *parent* is the session its dispatch lineage names as having
dispatched it. A *question* is an open koto question (an escalation in effect
that no answer, withdrawal or settle has closed), identified by koto's
`<raiser session id>/<decision id>` identity. A question *waits on* the
recipient koto says it waits on now. A question's *owner line* is that
recipient, the sessions continuing it as successors, and the live owners koto's
routing would climb to above it. *The contract* is the workspace-answers
contract drafted in tsukumogami/niwa#783; *a pass* is one run of the
watcher's decision loop.

### Functional

**R1. Who is considered.** The watcher considers a worker for this feature on
a pass only when all of these hold: the watcher classes it as having ended its
turn idle (`turn ended waiting on someone, idle`); niwa's mode answer for it is
`auto`; and its lineage names its parent with an `observed` source. A worker
failing any of these is left alone, with no command run and no message, and
the decision line says which held it.

**R2. A parent gone for good.** A parent is gone for good when the runner no
longer holds its session (its job entry is gone) on two passes at least 10
minutes apart, and on the re-read the act makes just before it sends. A parent
whose job entry is still there is never gone, whether it's working, idle or
stopped. A read that can't decide (the home directory can't be resolved, the
jobs directory can't be read) is "can't tell": nothing is sent, no attempt is
counted, and the next pass decides again.

**R3. A fourth contract question.** niwa asks the workspace one more question,
`question-owner`, about a worker that R1 and R2 have passed, and about no
other session. The request carries what every contract request carries, plus
the parent's session id and when niwa first saw it gone. The answers are:

| Answer | Meaning | Effect |
|--------|---------|--------|
| `orphaned` | at least one question the worker raised waits on a session or anchor whose whole owner line has ended | the message may be sent (R5) |
| `owned` | every question the worker raised that waits on a session has a live owner, named in the answer | nothing is sent; the line names the owner |
| `none` | the worker has no open question waiting on a session | nothing is sent |
| `undecided` | the command can't decide | read as a failure under the contract's rules |

An `orphaned` answer lists the identities of the questions it covers. niwa's
own answer, when no command is configured, is `none`: with nothing connected
to koto, no message is ever sent. Every failure the contract names (a command
that fails, times out, prints something unreadable or can't decide) leaves the
worker alone with the contract's reason word, and is asked again next pass.

**R4. Ended means koto says so.** An owner line has ended only when koto reads
every session or anchor in it as ended (an anchor closed, a workflow
cancelled, or a session no longer in the store), and no live successor or live
owner above is left. niwa's own finding that the parent's job entry is gone is
necessary (R2) but never enough on its own.

**R5. The message.** The message the worker receives is fixed text written by
niwa, holding these statements: the session the worker sent its question to is
gone, and no session above it is left to own the question; the decision is the
worker's own again; it should read the question back from the record where it
raised it; then either decide it within its own authority and carry on, or
record it as open to a person and ask it; nothing was answered, approved or
withdrawn on its behalf. No text a command returned, and no question text,
reaches the worker.

**R6. One wake path.** The message goes out from the watcher's pass, through
the act path the watcher already uses, with caller kind `observe`. It passes
every gate an act passes today, in the same order: the armed-host gate (an
unarmed host records `would-act` and sends nothing), the attempt, daily and
host limits, and the person-activity window. Just before it stops the worker
and again just before it sends, the act re-reads the worker's class, the
parent's job entry and the `question-owner` answer; any change refuses the act
with a reason word and counts no attempt.

**R7. Through the authority check.** Every act asks niwa's authority check
about the worker for the decision point `observe-orphan-return`, up front,
before the stop and before the send, as #778's acts do. A check that can't
answer refuses with `authority-unreadable`; a worker that isn't its instance's
dispatched session with a usable record refuses with `no-authority`. Unlike
`observe-unstick`, the act isn't refused when the point's decider is the
dispatcher or a person: the message decides nothing, and it tells the worker to
take the question to a person when its own authority doesn't cover it. The
decider the check named is on the decision line.

**R8. Once per question.** niwa sends the message at most once for each
question identity. It records the identities an `orphaned` answer covered
before the act stops the worker, and the record survives an observer restart.
An `orphaned` answer whose identities have all been sent before sends nothing
and reads `already-told`. A later question with a new identity, raised to a
parent that's gone, may be sent its own message.

**R9. The parent is still there.** A worker whose parent's job entry is still
there is told nothing, however long it has waited, and costs no command run.
The decision line reads `parent-live`.

**R10. A successor took the worker on.** When the `question-owner` answer is
`owned`, nothing is sent, and the decision line names the owner the answer
gave, so a reader sees the question waiting on the successor.

**R11. No question recorded.** A worker whose answer is `none` is left alone,
as every other idle session is. The decision line reads `no-open-question`.

**R12. The worker's ask stands.** After the message, a worker that records the
question as open to a person and asks it stands on a question dialog the
watcher leaves standing, through the contract's existing `leave-standing`
question and the koto read behind it. This feature adds no rule of its own for
that dialog.

**R13. niwa decides nothing.** niwa records nothing in koto: it doesn't
answer, settle, withdraw or re-address the question, and doesn't change the
worker's mode.

**R14. Not a person's turn.** The message is recorded in the worker's ledger
as the watcher's, and the question guard treats the turn it starts as a turn
nobody typed, as it treats every message the watcher sends.

**R15. The record.** Every pass writes a decision line for each worker it
considered under R1, with its reason word, the parent's session id, and, when
a command was asked, the answer. The new reason words (`parent-live`,
`parent-unknown`, `no-open-question`, `owner-live`, `orphaned`,
`already-told`) are rows in the decision-reason table the session-watcher
guide renders from niwa's own table.

**R16. Contract and koto changes this needs.** The contract and koto's draft
reads don't yet carry what R3 and R4 need. This PRD names the changes; their
owners make them, and the criteria that depend on them pass only once they
have:

1. The contract gains the `question-owner` question, its request fields and
   its four answers, under the same version and failure rules as the other
   three.
2. koto gains a read that lists, for one runner id and its re-key chain, the
   open questions waiting on a session or anchor, each with its identity and
   current addressee, opening only that chain's sessions.
3. koto gains a read-only owner read for one question: whether its addressee
   has ended, the live owner koto's routing would reach (a successor or a
   session above), or none, with the sessions it climbed past. It writes
   nothing.

### Non-functional

**R17. No cost for a live parent.** A worker whose parent's job entry is still
there costs one local file read per pass and no command run. `question-owner`
runs only inside the contract's per-pass budget and time limits.

**R18. Fail safe.** Anything this feature can't decide leaves the worker
alone, counts no attempt and is decided again next pass. A wrong "gone" costs
a parent its decision; a wrong "can't tell" costs only a delay, so every doubt
falls to the second.

## Acceptance Criteria

The niwa criteria run in niwa's functional tests with a stub runner, a stub
koto behind a workspace's configured `question-owner` command, and the pass
driven by the test rather than a clock. The end-to-end criteria marked
"reviewer" run on a real host with the runner's remote connection on, in a
workspace whose niwa questions are connected to koto.

- [ ] Reviewer: a coordinator dispatches a worker; the worker records a
  question in koto for the coordinator and ends its turn; the coordinator's
  session is removed and reaped. On a later pass the worker receives a niwa
  message saying its parent is gone and the decision is back with it, and then
  either continues or opens a question dialog that the watcher leaves standing
  and the runner notifies the reviewer of.
- [ ] Reviewer: the same, with the coordinator left running (and, separately,
  left idle and stopped but not removed), waiting the same length of time:
  nothing is sent to the worker.
- [ ] Reviewer: the coordinator is handed over to a successor that takes the
  worker on, then the original session is removed: nothing is sent to the
  worker, and the decision line names the successor as the question's owner.
- [ ] Reviewer: the first case with a worker that ended its turn waiting but
  recorded no question: it's left alone, with the decision line reading
  `no-open-question`.
- [ ] A worker whose parent's job entry disappears is sent nothing on the
  first pass that sees it gone, nor on a pass less than 10 minutes later; a
  pass 10 minutes or more after the first sends the message.
- [ ] A parent's job entry that reappears between the two passes resets the
  wait, and nothing is sent.
- [ ] With the home directory unresolved, or the jobs directory unreadable,
  nothing is sent, the line reads can't tell, and no attempt is counted.
- [ ] A worker whose lineage names its parent with a source other than
  `observed` is left alone with `parent-unknown`, and no command runs.
- [ ] A worker whose parent's job entry is present runs no `question-owner`
  command on any pass, and its line reads `parent-live`.
- [ ] A worker on a permission prompt, a question dialog, working, or with an
  `interactive` mode answer runs no `question-owner` command.
- [ ] With no `question-owner` command configured, a worker whose parent is
  gone is sent nothing and its line reads `no-open-question`.
- [ ] A `question-owner` command that exits non-zero, times out, prints
  something unreadable, or answers `undecided` sends nothing, and the line
  carries the contract's reason word; the next pass asks again.
- [ ] An `owned` answer naming a successor sends nothing, and the line names
  that successor.
- [ ] A stub koto that reads the parent's anchor as still open answers `owned`
  even after the parent's job entry is gone, and nothing is sent.
- [ ] An `orphaned` answer on an unarmed host records `would-act` and sends
  nothing; on an armed host it sends the message once.
- [ ] The message the worker receives holds the five statements of R5; a stub
  command whose answer carries a hostile instruction or question text leaves
  no trace of it in the message.
- [ ] A second `orphaned` answer for the same identity, on a later pass or
  after the observer restarts, sends nothing and reads `already-told`; an
  `orphaned` answer with one new identity sends one more message.
- [ ] A worker whose authority check can't answer is refused with
  `authority-unreadable`; one that isn't its instance's dispatched session is
  refused with `no-authority`; a supervised worker and a strict worker are
  each sent the message, and the line names the decider the check gave.
- [ ] A person typing in the worker within the person-activity window, or the
  worker leaving the idle class, or the parent's job entry reappearing,
  between the decision and the send, refuses the act and counts no attempt.
- [ ] The act stops at the daily and host limits as other acts do.
- [ ] The worker's ledger records the message as the watcher's, and a question
  the worker asks in the turn it starts is refused by the question guard as in
  any turn nobody typed.
- [ ] After the message, a stub koto that lists a question open to a person,
  asked by the dialog the worker stands on, leaves that dialog standing.
- [ ] No koto write runs during any of the above: the stub koto records no
  answer, settle, withdrawal, re-address or mode set.
- [ ] The guide's decision-reason table lists each new reason word, rendered
  from niwa's own table.

## Out of Scope

- Waking idle sessions in general. A session idle with open work and nothing
  armed to wake it is a separate question that's on hold. This covers only a
  worker whose question's owner line has ended.
- niwa deciding, answering, settling, withdrawing or re-addressing the
  question.
- Passing a question up to a live owner above a gone parent. When one exists,
  the answer is `owned` and koto's routing owns the pass-up.
- Handing a worker over to a successor; this only reads the result.
- Workers whose parent ran on another host, or whose lineage doesn't name the
  parent from observation.
- Workers that ended their turn waiting without recording a question.
- Interactive sessions, and sessions niwa didn't dispatch.
- Making the contract and koto changes in R16. They go to their owners.
- Building any of it in this scoping phase.

## Known Limitations

- A workspace that doesn't close a reaped session's koto anchor never reads
  the parent as ended, so its workers are never told. That fails safe, but the
  feature does nothing there.
- A parent that ran on another host reads as gone locally. R1's `observed`
  source and R4's koto check both have to agree before anything is sent, which
  covers it unless koto also reads that parent as ended.
- The message is a stop and a wake of an idle worker, so it counts against the
  attempt and daily limits like any other act.

## Decisions and Trade-offs

**Gone for good means the job entry is gone twice, 10 minutes apart, and koto
agrees.** The brief left the wait after a parent disappears to this document.
niwa already treats a session as gone when its job entry is gone and as live
otherwise, which tells a removed parent from a stopped one. That read is weak
on its own (an unresolved home reads as gone), so it has to hold across two
passes, using the same 10-minute wait the watcher gives a dialog, and koto has
to read the parent's anchor as ended, which happens only when the reap closes
it. Shorter takes a decision from a parent that's briefly missing; longer
only delays a worker that can't move anyway.

**Who owns the question comes from koto, not from niwa's lineage.** niwa's
lineage names the original parent and records no handover, so it can't see a
successor. koto's routing already walks ended dispatchers to a live successor
or a live owner above. Reading that through the contract keeps niwa's rule
that it reaches koto only through a configured command, and puts the handover
case where its facts live.

**A new contract question rather than overloading an existing one.** The
three existing questions are about a dialog the session stands on. This one is
about an idle session with no dialog, asked only after niwa's own checks pass.
A separate name keeps a workspace that configured the other three unchanged.

**A worker with no recorded question is never covered.** Without a koto
record there's nothing to say who the worker is waiting on or whether its wait
has ended, and covering it would be a general idle wake, which is on hold.

**The message goes to a supervised or strict worker too.** #778 refuses an
unstick unless the session decides the point itself, because an unstick
declines a dialog on the session's behalf. This message declines nothing and
decides nothing; for a supervised or strict worker the dispatcher who would
decide is the one that's gone, and the message points the worker to a person.
Refusing would leave exactly those workers waiting for good.

**A live owner above means nothing is sent.** When koto's routing finds a live
session above the gone parent, the question has an owner. Passing it up is
koto's routing and the worker's call, not niwa's.
