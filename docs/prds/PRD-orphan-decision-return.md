---
schema: prd/v1
status: In Progress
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
motivating_context: |
  The watcher gets a dispatched session stuck on a dialog moving
  (tsukumogami/niwa#696, tsukumogami/niwa#778), and two drafts let it read a
  session's koto questions through a workspace command (tsukumogami/niwa#783,
  tsukumogami/koto#926). A worker idle on a question to a vanished coordinator
  is the one idle case that work left out on purpose.
absorbed:
  - docs/briefs/BRIEF-orphan-decision-return.md
---

# PRD: orphan-decision-return

## Status

In Progress

Absorbed [BRIEF-orphan-decision-return](docs/briefs/BRIEF-orphan-decision-return.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** A dispatched worker that sends a decision up to its
coordinator in koto and ends its turn is idle on purpose, and the watcher
rightly leaves it so while the coordinator exists. When the coordinator's
session is deleted or reaped and nothing took its workers on, the question
waits on a session that will never read it, and the worker sits idle until a
person happens to look. The watcher already gets sessions stuck on a dialog
moving; this is the one idle case it left out.

**The outcome a user should get.** The worker gets one message from niwa
saying its parent is gone and the decision is its own again, then decides it
within its own authority, or records it as open to a person and asks, a
dialog the watcher leaves standing so the person actually gets it. Every
other worker sees nothing: one whose parent is idle or stopped waits as long
as the parent takes, one taken on by a successor shows its question waiting
on the successor, and one that recorded no question is left alone.

**Who it serves.** The person who owns a run and deleted its coordinator; the
workers in that run, whether their own authority covers the question or not;
a coordinator that's only paused; a successor that took a run over; and
whoever reads the watcher's record to see why a worker was or wasn't told.

**Where it ends.** In: telling a parent gone for good from one that's
stopped, reading who owns the question from koto through the workspace
contract, one fixed message through the watcher's act and authority check,
and a decision line for every worker considered. Out: a general idle wake,
niwa deciding or moving the question, passing it up, the handover itself,
parents on another host, interactive sessions, and the contract and koto
changes themselves, which go to their owners. The brief left the wait after a
parent disappears to the requirements; it's settled under Decisions and
Trade-offs.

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
  a question up to that coordinator to receive niwa's message within two
  passes of the parent being gone for good, so that it carries on or asks me
  instead of sitting idle until I find it.
- As a worker with a question its own authority covers, I want to be told my
  parent is gone, so that I record the decision myself and finish my task.
- As a worker with a question my authority doesn't cover, including a
  supervised or strict worker whose deciding dispatcher was the parent, I want
  to be told my parent is gone, so that I record the question as open to a
  person and ask it, and have that dialog stand until the person answers.
- As a coordinator that is only idle or stopped, I want my workers left
  waiting on me, however long I take, so that nothing takes my decisions away
  while I can still come back.
- As a successor that took a coordinator's workers on, I want their questions
  to read as waiting on me and to see nothing sent to them, so that the
  handover holds.
- As the maintainer of a workspace, I want this to do nothing until I connect
  a `question-owner` command to koto, so that a workspace without koto never
  has its workers woken on a guess.
- As a person reading the watcher's record, I want a line for each worker this
  considered, with one reason word, so that I can tell a worker left waiting
  on purpose from one niwa couldn't decide about.

## Requirements

Terms used below. A *worker* is a session `niwa dispatch` started on this
host. Its *parent* is the session its dispatch lineage names as having
dispatched it. A *question* is an open koto question (an escalation in effect
that no answer, withdrawal or settle has closed), identified by koto's
`<raiser session id>/<decision id>` identity. A question *waits on* the
recipient koto says it waits on now. A question's *owner line* is that
recipient, the sessions continuing it as successors, and the live owners koto's
routing would climb to above it. *The contract* is the workspace-answers
contract drafted in tsukumogami/niwa#783, whose failure reason words
(`answer-failed`, `answer-timeout`, `answer-unreadable`, `answer-undecided`,
`answers-config-unreadable`) this PRD uses as they're defined there. *A pass*
is one run of the watcher's decision loop, every 120 seconds by default. *The act* is the stop-and-wake the
watcher already uses to unstick a session, with its armed-host gate, its
attempt, daily and host limits, and its person-activity window (30 minutes
since a person last typed in the session). An owner is *live* when koto
doesn't read it as ended. A worker's
*own authority* is whatever niwa's authority record resolves to the worker
itself; niwa doesn't interpret it, it only tells the worker to apply it.

### Functional

**R1. Who is considered.** A worker is considered on a pass when the watcher
classes it `turn ended waiting on someone, idle`. Every considered worker gets
one decision line per pass with one reason word from R15. A considered worker
goes no further, with no command run and no message, when niwa's mode answer
for it isn't `auto` (`mode-not-auto`), or its lineage names no parent or names
one with a source other than `observed` (`parent-unknown`). Workers in any
other class aren't considered and get no line from this feature.

**R2. A parent gone for good.** niwa checks whether the runner still holds the
parent's session (its job entry). A present entry is live, whether the parent
is working, idle or stopped (`parent-live`). A read that can't decide (the
home directory can't be resolved, the jobs directory can't be read) is
`parent-cant-tell`: it neither starts nor resets the wait, and counts no
attempt. The first pass that finds the entry absent records when it did,
in a record that survives an observer restart, and reads
`parent-gone-waiting`. The parent is gone for good once a pass at least 10
minutes after that first finding still finds the entry absent; every pass in
between reads `parent-gone-waiting`. A pass that finds the entry present again
deletes the record, so the next absence starts a new 10 minutes. The act's
re-read (R6) is an extra check on top of these passes, not one of them.

**R3. A fourth contract question.** niwa asks the workspace one more question,
`question-owner`, about a worker whose parent is gone for good under R2, and
about no other session. The request carries every field a contract request
carries, plus an `owner` object holding `parent_session_id` and
`parent_gone_since` (the time R2 recorded), the way the contract groups a
dialog's facts under `dialog`. The `owner` object may also carry an `open`
list of question identities, for another observer path that shares this ask
(the due-question wake, tsukumogami/niwa#822); every answer then carries
`open` back, filtered to the listed identities koto still shows open. An
`owner` object whose `parent_session_id` is empty and whose
`parent_gone_since` is absent reads as "not an orphan return": the command
still answers one of the words below with `open`, and no orphan decision is
taken from that answer. This feature never puts `open` on a request it makes
alone, and ignores `open` on an answer. The answers are:

| Answer | Meaning | Reason word |
|--------|---------|-------------|
| `orphaned` | at least one question the worker raised waits on an owner line that has ended (R4); the answer lists those questions' identities | `orphaned` |
| `owned` | every question the worker raised that waits on a session has an owner line that hasn't ended; the answer names, for each, the live owner koto would reach (the addressee itself when koto doesn't read it as ended) | `owner-live` |
| `none` | the worker has no open question waiting on a session (a question waiting on a person doesn't count) | `no-open-question` |
| `undecided` | the command can't decide | `answer-undecided` |

A worker with one orphaned question and one owned question answers `orphaned`,
listing only the orphaned identity. When no `question-owner` command is
configured, niwa asks nothing and reads `question-owner-unconfigured`, so a
workspace with nothing connected to koto never sends a message. Every contract failure leaves the worker alone
with the contract's reason word, counts no attempt, and is asked again next
pass. An ask the pass's budget can't fit is one of those failures: the
contract reads it `answer-timeout` with the detail `pass budget spent`.

**R4. Ended means koto says so.** An owner line has ended only when koto reads
every session or anchor in it as ended (an anchor closed, a workflow
cancelled, or a session no longer in koto's store) and no live successor or
live owner above is left. niwa's own finding that the parent's job entry is
gone is needed (R2) but never enough.

**R5. The message.** The message is fixed text written by niwa that makes
these five statements, in this order:

1. The session you sent your question to is gone, and no session above it is
   left to own the question.
2. The decision is yours again.
3. Read the question back from the record where you raised it.
4. Decide it within your own authority and carry on, or record it as open to
   a person and ask it.
5. Nothing was answered, approved or withdrawn on your behalf.

No text a command returned, and no question text, reaches the worker. The
exact wording lives in one constant in niwa, which the test compares against.

**R6. One wake path.** The message goes out from the watcher's pass through
the act, with caller kind `observe`, passing the act's gates in the order the
watcher already checks them for a dialog: the attempt, daily and host limits,
then the person-activity window, then the armed-host gate last. A limit or
person-window hit reads the gate's own word (`attempts-used`, `daily-limit`,
`host-limit`, `person-active`) whether the host is armed or not. An unarmed
host that passes every other check records `would-act` and sends nothing,
without asking the authority check. Acting turned off while the act runs
refuses it before the stop or the send with `disarmed`, as for every act.
Just before the act stops the worker, and again just
before it sends, it re-reads the worker's class, the parent's job entry and the
`question-owner` answer. A worker that left the idle class, a parent entry
that's present again, or an answer that's no longer `orphaned` for at least
one unsent identity refuses the act with the reason word of what it found
(`not-idle`, `parent-live`, or the new answer's word), and counts no attempt.
A re-read that can't tell refuses too: a job entry that reads `unknown`
refuses with `parent-cant-tell`, and a `question-owner` re-ask that fails,
times out, can't be read, answers `undecided` or runs out of its
budget refuses with the contract's word for it.
A refusal before the stop leaves the worker running and untouched. A refusal
between the stop and the send leaves the worker stopped, owed the message.
On those later passes the worker classes as stopped, and stopped stands in
for idle. A worker owed the message that no longer classes as stopped was
woken by someone else: the watcher's existing rule for an owed wake drops it
with `wake-stale` before anything is re-read, as it does for a dialog's owed
wake, and `not-idle` is never read there.
Each later pass re-reads the parent's entry and the `question-owner` answer
and then does one of three things:
- it sends the message when they still hold;
- it drops what's owed when they've settled otherwise (`parent-live`,
  `owner-live`, `no-open-question`, or `no-authority`), leaving the worker
  stopped for its parent or the question's owner to wake as they would with
  an answer;
- it keeps what's owed for the next pass when it can't tell
  (`parent-cant-tell`, a failed re-ask, or `authority-unreadable`), since
  nothing owed is ever dropped on a read that can't tell, until the
  watcher's existing 24-hour limit on an owed wake drops it with
  `wake-stale`.
A stop or send that fails is handled and counted as the act already handles
and counts it.

**R7. Through the authority check.** The act asks niwa's authority check about
the worker for the decision point `observe-orphan-return` only once the act
runs, which is only on an armed host: once when the act starts, before it
reads anything else, and again before the stop and before the send, as the
unstick act does. A check that can't answer refuses with `authority-unreadable`; a worker
that isn't its instance's dispatched session with a usable record refuses with
`no-authority`. Unlike the unstick act, the act isn't refused when the point's
decider is the dispatcher or a person: the message decides nothing, and it
tells the worker to take the question to a person when its own authority
doesn't cover it. The decider the check named is on the decision line.

**R8. Once per question.** niwa keeps, per worker, the identities it has told
the worker about, in a record that survives an observer restart. The record,
`told`, is keyed by identity and then by the kind of act that told it
(`identity -> {kind -> at}`), so one identity can hold an `orphan-return`
entry and a `due-wake` entry (tsukumogami/niwa#822) side by side and neither
suppresses the other. This feature reads and writes only `orphan-return`
entries: an identity counts as told here when it has one. Each kind is
written at its own point. An `orphan-return` entry is written only after a
delivered wake; a `due-wake` entry is written on any sent result, delivered or
not, by the due-question wake. An identity
is pending while the act holds it and hasn't confirmed a send: from the
decision until the act finishes, and after that only while the worker is
stopped and owed the message under R6. A confirmed send marks it told. An act
that finishes without stopping the worker leaves nothing pending: a refusal
before the stop and a failed stop leave the identity untold, eligible again on
a later pass. A refusal between the stop and the send, or a failed send, leaves
it pending as the message owed.
An `orphaned` answer whose identities are all told sends nothing and reads
`already-told`. The record holds at most 64 identities, whatever kinds each
holds, never drops one to make room, and takes an answer whole or not at all.
If the answer's untold identities that aren't already in the record don't all
fit, the pass sends nothing, records none of them, and reads `told-full`.
Only identities in `told` count toward the 64; an identity that already holds
a `due-wake` entry takes no new room. A later `orphaned` answer with an identity not yet told sends
one more message. A crash between a send and its mark can repeat the message
once; that's the only case a question is told twice. The record goes when the
worker's session is reaped.

**R9. The parent is still there.** A worker whose parent's job entry is present
is told nothing however long it has waited, runs no command, and reads
`parent-live`.

**R10. A successor took the worker on.** An `owned` answer sends nothing; the
line reads `owner-live` and names each owner the answer gave, so a reader sees
the question waiting on the successor.

**R11. No question recorded.** A `none` answer sends nothing; the line reads
`no-open-question`.

**R12. The worker's ask stands.** A worker that, after the message, records
the question as open to a person and asks it stands on a question dialog the
watcher leaves standing through the contract's existing `leave-standing`
question and the koto read behind it. This feature adds no rule of its own for
that dialog.

**R13. niwa decides nothing.** niwa writes nothing to koto: it doesn't answer,
settle, withdraw or re-address the question, and doesn't change the worker's
mode.

**R14. Not a person's turn.** The worker's ledger records the message as the
watcher's, and the question guard treats the turn it starts as a turn nobody
typed, as it does for every message the watcher sends.

**R15. The record.** Each considered worker's decision line carries its reason
word, the parent's session id when the lineage names one, the
`question-owner` answer when one was given, the owners an `owned` answer named,
the identities an `orphaned` answer listed (under the key `identities`), and
the decider R7's check named when the act ran. The reason words are: `mode-not-auto`, `parent-unknown`,
`parent-live`, `parent-cant-tell`, `parent-gone-waiting`,
`question-owner-unconfigured`, `no-open-question`,
`owner-live`, `orphaned`, `already-told`, `told-full`, `not-idle`,
`state-unreadable` (the worker's watcher state can't be read), the contract's failure
words (an ask the pass budget can't fit included, as `answer-timeout`), and
the act's own outcome and refusal words. The new words are rows in
the decision-reason table the session-watcher guide renders from niwa's own
table, each with its decision: `parent-cant-tell` and `state-unreadable` are
`cant-tell`, because a fact couldn't be read; `orphaned` is `act` or
`would-act`; every other new word is `leave`. The contract's words keep the
rows the contract gives them: `answer-failed`, `answer-timeout` and
`answer-undecided` are `leave`, and `answer-unreadable` and
`answers-config-unreadable` are `cant-tell`.

**R16. Contract and koto changes this needs.** The contract and koto's draft
reads don't yet carry what R3 and R4 need. This PRD names the changes; their
owners make them, and the criteria marked "needs R16" pass only once they
have:

1. The contract gains the `question-owner` question, its `owner` request
   object (with the optional `open` list), its four answers and the `open`
   echo, under the same version and failure rules as the other three.
2. koto gains a read that lists, for one runner id and its re-key chain, the
   open questions waiting on a session or anchor, each with its identity and
   current addressee, opening only that chain's sessions.
3. koto gains a read-only owner read for one question: whether its addressee
   has ended, the live owner koto's routing would reach (a successor or a
   session above), or none, with the sessions it climbed past. It writes
   nothing.

### Non-functional

**R17. No cost for a live parent.** A worker whose parent's job entry is
present, or whose parent is still inside the 10-minute wait, runs no
`question-owner` command and no koto read for this feature. `question-owner` runs only inside
the contract's limits: at most 20 seconds per command (5 by default), 30
seconds for all the pass's commands together, and 64 KiB of output; a command
the pass budget leaves unasked is left alone, reads `answer-timeout` with the
detail `pass budget spent`, and is asked first on the next pass.

**R18. Fail safe.** Anything this feature can't decide leaves the worker
alone, counts no attempt and is decided again next pass. A wrong "gone" costs
a parent its decision; a wrong "can't tell" costs only a delay, so every doubt
falls to the second.

## Acceptance Criteria

The niwa criteria run in niwa's functional tests with a stub runner, a stub
koto behind a workspace's configured `question-owner` command that records
every request it gets, and an injected clock with passes driven by the test.
The "Reviewer" criteria run on a real host with the runner's remote
connection on, in a workspace whose `question-owner` and `leave-standing`
commands are configured to koto's reads (needs R16), on
an armed host, and are checked against the watcher's decision lines and the
worker's ledger.

- [ ] Reviewer: a coordinator dispatches a worker; the worker records a
  question in koto for the coordinator and ends its turn; the coordinator's
  session is deleted and reaped. Within 14 minutes of the first line reading
  `parent-gone-waiting` (10 minutes plus two 120-second passes), the worker's
  ledger records niwa's message as the watcher's and its decision line reads
  `orphaned`.
- [ ] Reviewer: in the case above, the worker then records the question as
  open to a person and asks it; six minutes later the runner still lists the
  dialog, nothing has answered it, and the watcher's lines for it read
  `leave-standing`.
- [ ] Reviewer: the first case with the coordinator left running for 30
  minutes, and separately left idle and stopped but not deleted for 30
  minutes: the worker's ledger records nothing from the watcher, and its lines
  read `parent-live`.
- [ ] Reviewer: the coordinator is handed over to a successor that takes the
  worker on, then the original session is deleted and reaped: after 30
  minutes the worker's ledger records nothing from the watcher, and its line
  reads `owner-live` naming the successor (needs R16).
- [ ] Reviewer: the first case with a worker that ended its turn waiting but
  recorded no question: after 30 minutes nothing is sent and its line reads
  `no-open-question`.
- [ ] With the parent's job entry removed at minute 0, passes at minute 0 and
  9:59 read `parent-gone-waiting` and run no command; a pass at 10:00 asks
  `question-owner`.
- [ ] A parent entry present again at minute 5 reads `parent-live` and deletes
  the record; removed again at minute 6, nothing is asked before minute 16.
- [ ] An observer restarted at minute 5 keeps the first finding: a pass at
  10:00 asks `question-owner`.
- [ ] With the home directory unresolved, or the jobs directory unreadable,
  nothing is asked or sent, the line reads `parent-cant-tell`, no attempt is
  counted, and a recorded first finding is neither started nor deleted.
- [ ] A worker whose lineage names no parent, and one whose lineage names its
  parent with a source other than `observed`, each read `parent-unknown` and
  run no command.
- [ ] A worker with an `interactive` mode answer reads `mode-not-auto` and
  runs no `question-owner` command.
- [ ] Workers on a permission prompt, on a question dialog, or working get no
  line from this feature and run no `question-owner` command.
- [ ] A worker whose parent entry is present, or whose parent is inside the
  10-minute wait, runs no `question-owner` command and no stub koto read.
- [ ] The `question-owner` request carries the contract's fields plus an
  `owner` object holding `parent_session_id` and `parent_gone_since` with the
  values R2 recorded, and no `open` list.
- [ ] An answer carrying an `open` list alongside `orphaned`, `owned` or
  `none` parses as that answer, and the orphan decision is the same as
  without it. An ask whose `owner` has an empty `parent_session_id` and no
  `parent_gone_since` leads to no orphan decision and no message, whatever
  answer word comes back.
- [ ] With no `question-owner` command configured, a worker whose parent is
  gone for good is sent nothing and reads `question-owner-unconfigured`; a
  configured command answering `none` sends nothing and reads
  `no-open-question`, as does one whose only open question waits on a person.
- [ ] A `question-owner` command that exits non-zero, times out, prints
  something unreadable, or answers `undecided` sends nothing, reads the
  contract's matching word, counts no attempt, and is asked again next pass.
- [ ] An `owned` answer naming a successor sends nothing, and the line reads
  `owner-live` and names that successor.
- [ ] An answer with one orphaned identity and one owned question reads
  `orphaned`, sends one message, and only the orphaned identity is recorded
  as told.
- [ ] Needs R16: the koto owner read reports the question's owner line as
  ended for each of a closed anchor, a cancelled workflow and a session absent
  from the store, and reports the live owner when a live successor or a live
  session above exists; for a parent anchor still open after the parent's job
  entry is gone, the read names that anchor as the owner.
- [ ] A stub koto that reads the parent's anchor as still open, after the
  parent's job entry has been gone for 10 minutes, makes the command answer
  `owned` naming that anchor, and nothing is sent.
- [ ] A `question-owner` command left unasked because the pass's 30-second
  budget is spent sends nothing, counts no attempt, reads `answer-timeout`
  with the detail `pass budget spent`, and is asked first on the next pass;
  a command running past its timeout reads `answer-timeout` without that
  detail.
- [ ] A decision line reading `owner-live` carries the parent's session id,
  the answer and each owner named; one reading `orphaned` carries the parent's
  session id, the answer, the identities listed and the decider the authority
  check named.
- [ ] An `orphaned` answer on an unarmed host records `would-act`, sends
  nothing and asks the stub authority check nothing; on an armed host it
  sends one message with caller kind `observe`.
- [ ] With the attempt, daily or host limit reached, or a person typing within
  the person-activity window, the line reads that gate's own word
  (`attempts-used`, `daily-limit`, `host-limit`, `person-active`) on an armed
  host and on an unarmed one alike, and nothing is stopped or sent; the gates
  are checked in the order limits, activity, armed-host.
- [ ] Acting turned off after the decision and before the stop, or before the
  send, refuses the act with `disarmed`.
- [ ] The message the worker receives equals niwa's message constant and holds
  R5's five statements in order; a stub command whose answer carries an
  instruction or question text leaves no trace of it in the message.
- [ ] A second `orphaned` answer for an identity already told, on a later
  pass or after an observer restart, sends nothing and reads `already-told`;
  an answer with one new identity sends one more message.
- [ ] An act refused before the stop leaves the worker running and the
  identity untold, and the next `orphaned` pass sends the message. An act
  refused between the stop and the send leaves the worker stopped with the
  message owed, and the next pass whose re-read still holds sends it without a
  second stop. A stub stop failure leaves the worker running and the identity
  untold; a stub send failure after the stop leaves it pending as the message
  owed. Each is counted as the act counts it, and a later pass sends it.
- [ ] With the message owed to a stopped worker, a later pass whose re-read
  finds the parent's entry present, the answer `owned` or the answer `none`
  drops what's owed, sends nothing and reads `parent-live`, `owner-live` or
  `no-open-question`, and a stub authority check answering no authority drops
  it and reads `no-authority`. A later pass whose job entry reads `unknown`,
  whose stub re-ask fails or times out, or whose stub authority check can't
  answer keeps it owed and reads `parent-cant-tell`, the contract's word or
  `authority-unreadable`; one after it has been owed 24 hours drops it and
  reads `wake-stale`. A later pass that finds the worker owed the message no
  longer classed as stopped (it was woken by someone else) drops what's owed,
  sends nothing, runs no `question-owner` command and reads `wake-stale`,
  never `not-idle`.
- [ ] A re-read that can't tell refuses the act as R6 says: a job entry
  reading `unknown` refuses with `parent-cant-tell`, and a stub re-ask that
  fails, times out or answers `undecided` refuses with `answer-failed`,
  `answer-timeout` or `answer-undecided`.
- [ ] With 64 identities already told, an `orphaned` answer carrying a new
  identity sends nothing and reads `told-full`, and every told entry is
  still on disk. With 63 told, an answer carrying three untold identities
  sends nothing, reads `told-full`, and leaves `told` at the same 63 entries.
- [ ] An identity whose `told` entry holds only a `due-wake` kind is not
  already told here: an `orphaned` answer naming it sends the message and
  adds an `orphan-return` entry beside the `due-wake` one, the identity still
  counting once toward the 64. A refused or failed orphan act writes no
  `orphan-return` entry.
- [ ] The decision line of an `orphaned` answer lists the identities under the
  key `identities`.
- [ ] Once the watcher drops a reaped worker's marker, its told record is
  gone from disk.
- [ ] Each of these, run once between the decision and the stop and once
  between the stop and the send (so as two separate cases, the second leaving
  the message owed as the criterion above says), refuses the act, counts no
  attempt and sends nothing: the worker leaving the idle class
  (`not-idle`), the parent's entry reappearing (`parent-live`), the answer
  turning `owned` (`owner-live`), the answer turning `none`
  (`no-open-question`).
- [ ] On an armed host the authority check is asked for
  `observe-orphan-return` when the act starts, before the stop and before the
  send. A check that can't answer
  refuses with `authority-unreadable`; a worker that isn't its instance's
  dispatched session refuses with `no-authority`; a supervised worker and a
  strict worker are each sent the message, and the line names the decider.
- [ ] The worker's ledger records the message as the watcher's, and a question
  the worker asks in the turn the message starts is refused by the question
  guard as in any turn nobody typed.
- [ ] No koto write runs in any of the above: the stub koto records no answer,
  settle, withdrawal, re-address or mode set.
- [ ] Reaping a worker removes its told record.
- [ ] The session-watcher guide's decision-reason table lists each new reason
  word with the decision R15 gives it, and the test that renders it from
  niwa's own table passes.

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

## Known Limitations

- A workspace that doesn't close a reaped session's koto anchor never reads
  the parent as ended, so its workers are never told. That fails safe, but the
  feature does nothing there.
- A parent that ran on another host reads as gone locally. R1's `observed`
  source and R4's koto check both have to agree before anything is sent, which
  covers it unless koto also reads that parent as ended.
- The message is a stop and a wake of an idle worker, so it counts against the
  attempt and daily limits like any other act.
- A crash between a send and its mark can tell a worker the same thing twice.
- A worker with 64 told questions isn't told about a 65th (`told-full`).
- A worker stopped for a message that turns out not to be owed stays stopped
  until its parent or the question's owner wakes it.
- A worker that is told and still ends its turn waiting on the same question
  isn't told again. It's idle as any other, and waking it again would be the
  general idle wake that's on hold.

## Decisions and Trade-offs

**Gone for good means the job entry is gone on passes 10 minutes apart, and
koto agrees.** The brief left the wait after a parent disappears to this
document. niwa already treats a session as gone when its job entry is gone and
as live otherwise, which tells a removed parent from a stopped one. That read
is weak on its own (an unresolved home reads as gone), so it has to hold
across passes 10 minutes apart, the same wait the watcher gives a dialog, and
koto has to read the parent's anchor as ended, which happens only when the
reap closes it. Shorter takes a decision from a parent that's briefly
missing; longer only delays a worker that can't move anyway.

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

**The message goes to a supervised or strict worker too.** The unstick act
refuses unless the session decides the point itself, because an unstick
declines a dialog on the session's behalf. This message declines nothing and
decides nothing; for a supervised or strict worker the dispatcher who would
decide is the one that's gone, and the message points the worker to a person.
Refusing would leave exactly those workers waiting for good.

**Pending, then told.** Recording identities only after a send would let a
crash mid-act lose the record and re-send freely; recording them as told
before the stop would let a refused act swallow the message for good. Pending
before the stop and told on a confirmed send keeps both failures small: at
worst one repeat after a crash.

**A live owner above means nothing is sent.** When koto's routing finds a live
session above the gone parent, the question has an owner. Passing it up is
koto's routing and the worker's call, not niwa's.

**The gates run in the dialog path's order.** The watcher already checks the
limits, then the person window, and makes the armed-host gate its last row,
and the unstick act asks the authority check only once it runs. The orphan
return keeps both: a `would-act` line means everything the pass checks
passed, a limit reads its own word on any host, and an unarmed host makes no
authority lookup. Putting the armed gate first would let a `would-act` line
claim an act the limits refuse; asking authority in the pass would add a
lookup per worker per pass on hosts that never act.

**A budget-skipped ask is `answer-timeout`.** The contract already reads any
ask its pass budget can't fit as `answer-timeout` with the detail
`pass budget spent`. `question-owner` rides the same runner, so a word of its
own would name one event twice.

**An owed wake keeps the watcher's stopped-session rule.** A worker owed the
message classes as stopped, so stopped stands in for idle there. One that's
no longer stopped was woken by someone else, which the watcher already reads
as `wake-stale` for every owed wake; a second word for the orphan kind would
name the same fact twice.

**Parent facts nest under `owner`.** The contract groups a question's own
facts in an object (`dialog`, `hold`), and the `open` list another path adds
belongs with them, so the parent's id and gone time sit under `owner` rather
than at the request's top level.

**`told` is keyed by identity, then kind.** The due-question wake records
what it told in the same record. Keying by kind lets one identity hold both
entries without either act suppressing the other, and counting identities
keeps the 64 cap meaning what it meant.
