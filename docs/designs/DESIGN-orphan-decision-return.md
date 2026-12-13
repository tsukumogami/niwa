---
schema: design/v1
status: Planned
problem: |
  niwa's session watcher decides only for sessions standing on a dialog, so a
  dispatched worker idle on a koto question to a parent whose session was
  deleted is never reached. Telling it needs a second decision path for the
  idle class, a parent-gone signal that doesn't confuse an unreadable jobs
  directory with a deleted session, an owner read from koto through the
  workspace-answers contract, and a once-per-question record, all delivered
  through the act and authority check the watcher already uses.
decision: |
  A pure `DecideOrphan` beside `Decide` handles the idle class, sharing its
  limits and keeping its state in new optional fields on the per-worker
  unstick store. The parent is the lineage entry's observed parent, and it
  counts as gone for good only when a three-state job-entry read finds it
  absent on readings 10 minutes apart and again at the act. Ownership is
  read from koto through a fourth question, `question-owner`, on the
  workspace-answers runner. A message goes out only for an `orphaned` answer
  with identities not yet told, through the existing observe act with a
  request kind that carries a fixed five-statement prompt and a new
  `observe-orphan-return` authority point.
rationale: |
  It reuses the one wake path and every safety the act already has, costs
  one file read for the common case of a live parent, and never reads an
  unreadable directory or a doubtful entry as a deleted session. koto is the
  only place a handover or a live owner above is recorded, so niwa's own
  finding is necessary but never sufficient, and koto's read stays behind
  the contract. Rejected: rows in `Decide`'s dialog table, a separate store,
  a caller kind of its own, a second delivery route, and niwa walking
  lineage or calling koto itself.
upstream: docs/prds/PRD-orphan-decision-return.md
decision_provenance: inline-resolved
---

# DESIGN: orphan-decision-return

## Status

Planned

## Context and Problem Statement

The observer (`niwa observe run`) classes every dispatched session on a pass
and acts on two classes only: a permission prompt and a question dialog. For
every other class, `Watcher.decide` keeps its bookkeeping and returns. A
worker that recorded a koto question for its coordinator and ended its turn
lands in `turn ended waiting on someone, idle`, whose would-have action is
`leave-alone`. That's right while the coordinator exists. When the
coordinator's session has been deleted and nothing above it owns the
question, the worker waits on a session that will never answer, and the
watcher never looks at it again.

The PRD asks the watcher to tell such a worker, once per question, that the
decision is its own again, and to tell nobody else. Building that touches
five places in niwa.

**The decision loop.** `Decide` and its table are written for dialogs: the
10-minute `DialogWait` runs from when a dialog was first seen, and its
attempt, daily and host limits are keyed to unsticks. The idle class needs
its own decision: a parent-gone wait instead of a dialog wait, and an owner
question instead of a dialog question, while the act's limits, armed-host
gate and person-activity window (30 minutes) still apply as they do to
every act (PRD R6).

**The parent and whether it's gone.** The `observe` package can't import
`internal/workspace` or `internal/cli`, so the parent has to come in through
a function `internal/cli` supplies, the way session facts do today. Three
records name a parent: the lineage entry's `ParentSession` link with its
source (`observed`, `handed`, `unverified`, `stripped`, `none`), the
authority record, and the display-only session mapping. The PRD accepts only
an `observed` lineage parent (R1). Whether that parent is gone comes from its
Claude Code job entry, which `removal.SessionListed` reads in one call that
returns "absent" both when the entry is gone and when the jobs directory
can't be read or the home directory can't be resolved. The PRD needs those
told apart (`parent-cant-tell`, R2), a first-seen-gone time that survives an
observer restart, a reset when the entry reappears, and a 10-minute wait.

**The owner.** niwa reaches koto only through workspace-configured commands
under the workspace-answers contract (tsukumogami/niwa#783). The PRD adds a
fourth question, `question-owner`, asked only for a worker whose parent is
gone for good, with answers `orphaned` (listing question identities),
`owned` (naming owners), `none` and `undecided`, and with nothing asked when
no command is configured (R3). An owner line has ended only when koto reads
every session or anchor in it as ended and no live successor or owner above
is left (R4). Neither the contract nor koto's draft reads carry this yet;
the PRD names the three changes for their owners (R16).

**The act.** Delivery to a live idle worker goes through retask's core: it
stops the worker, waits for the stop to settle, and wakes it with a fixed
prompt chosen by caller kind. Today the observe caller's prompt talks about a
declined dialog. This feature needs its own fixed message of five statements
(R5), the same caller kind `observe` (R6), re-reads of the worker's class,
the parent's entry and the owner answer just before the stop and again just
before the send (R6), and the authority check for a new point,
`observe-orphan-return`, which unlike `observe-unstick` doesn't refuse when
the decider is the dispatcher or a person (R7).

**The record.** The once-per-question rule needs identities kept as pending
(defined under Decision 1) while the act carries them and as told after a confirmed send, surviving a restart, and
removed when the worker is reaped (R8). The session ledger has no payload and
decision lines are kept 30 days, so neither fits. Every considered worker
gets one decision line per pass with one reason word, and the new words join
the reason table the session-watcher guide is rendered from (R15).

## Decision Drivers

- **One wake path.** The message goes out through the watcher's pass and the
  act it already uses (caller kind `observe`, the armed-host gate, the
  attempt, daily and host limits, the person-activity window), never through
  a second delivery route (PRD R6).
- **niwa decides nothing and reads koto only through the contract.** No koto
  write, no question text in the message, no koto binary called directly
  (R5, R13, R16).
- **Fail toward waiting.** Any doubt about the parent, the owner or the
  authority leaves the worker alone, counts no attempt, and is decided again
  next pass; a wrong "gone" costs a parent its decision, a wrong "can't tell"
  only a delay (R18).
- **No cost for the common case.** A worker whose parent is present or
  inside its 10-minute wait runs no command and no koto read (R17); the
  owner question runs inside the contract's 30-second pass budget, 20-second
  per-command limit and 64 KiB output cap.
- **The package boundary.** `internal/observe` can't import `internal/cli`
  or `internal/workspace`; facts about lineage, authority and job entries
  come in through functions `internal/cli` supplies.
- **Durable, restart-safe state in the place that already holds it.** The
  per-session unstick store under `~/.niwa/observer/unstick/` survives
  restarts and is written only by the observer process.
- **Reason words stay single-sourced.** New words go into the observer's
  reason table, and the guide's table is rendered from it and checked by a
  test.
- **Test with stubs and an injected clock.** Every behaviour has to be
  reachable from niwa's functional tests with a stub runner and a stub koto
  behind the configured command.

## Considered Options

### Decision 1: Where the idle-class decision and its state live

Resolved inline.

The observer's `Decide` reads a dialog's first-seen time against a 10-minute
dialog wait and keys its limits to unsticks. The idle worker needs a different
wait (from when the parent was first found gone) and a different question
(who owns the worker's koto questions), while sharing the act's limits and
person window. It also needs durable per-worker state: when the parent was
first found gone, and which question identities have been told.

Key assumptions:

- The pass removes a session's unstick state only when it removes the
  session's marker (a finished or gone session), not on a change of class.
- Optional fields added to the unstick state need no schema bump; the reader
  checks the schema name and attempt count only.

#### Chosen: A sibling decision function and new fields on the unstick state

`DecideOrphan` sits beside `Decide` in `internal/observe`, and `Watcher.decide`
calls it for `turn ended waiting on someone, idle` at the point where it
returns today for non-dialog classes, after the in-flight and pending-wake
recovery has run. It's pure: it takes the same limit inputs the watcher
passes `Decide` (the worker's attempt count and wake times, the host's act
history, the last person activity) and applies the same limit checks, so
the attempt limit (3), the daily wakes (6 per 24 hours), the host acts (12
per hour) and the 30-minute person window are one piece of code for both.
It returns a decision word, one reason word and the state update. Its state
goes into three optional fields on `UnstickState`: `parent_session`,
`parent_gone_since`, and `told`, keyed by question identity and then by the
kind of act that told it, with the time: `identity -> {kind -> at}`. The
kinds are `orphan-return` (this design) and `due-wake` (the due-question
wake, tsukumogami/niwa#822), so one identity can hold both entries side by
side and neither act suppresses the other. This path counts an identity as
told only when it holds an `orphan-return` entry. Each kind is written at its
own point: `orphan-return` only after a delivered wake, `due-wake` on any
sent result, delivered or not (#822 says why the two differ). `told` holds at
most 64 identities, whatever kinds each holds. The cap is all or nothing per
answer, and nothing is dropped to make room. If the answer's untold
identities that aren't yet keys in `told` don't all fit in the space left,
the pass sends nothing, records none of them, and reads `told-full`; an
identity that already holds a `due-wake` entry takes no new room. So no
question is told twice because an old entry was evicted, and none is left
half-recorded. Only `told` counts toward the 64.

**Pending** has one meaning in this design and in the PRD: identities the
act has taken but not yet confirmed as sent. They're held in two places and
nowhere else:

- From the decision until the act finishes, they're in the act's own request
  (`UnstickRequest.Identities`), behind the `InFlight` mark. This is the
  existing crash record, so a restart that finds `InFlight` recovers them as
  `recoverLostAct` does today.
- After a stop that settled without a wake, they're in a `PendingWake`,
  which gains `Kind` and `Identities`. That's the wake owed to a stopped
  worker.

An act that finishes without stopping the worker leaves nothing pending. That
covers a refusal before the stop and a failed stop: the identities are simply
untold and eligible on a later pass. There's no third pending state. The store already survives an
observer restart and is removed when the watcher drops the worker's marker,
which is when the worker is reaped; that's the PRD's "record goes at reap"
for free. A store that can't be read skips the worker for the pass with the
existing error report, and its line reads `state-unreadable`.

#### Alternatives Considered

- **Idle rows in `Decide`'s table.** Rejected: it gives `FirstSeen` and
  `DialogWait` a second meaning and mixes dialog and idle reasons in one
  table and one table test.
- **A separate store under `~/.niwa/observer/orphan/`.** Rejected: it repeats
  the restart, lock and cleanup handling the unstick store already has.

### Decision 2: How niwa tells a parent gone for good from one stopped for a while

Resolved inline.

Claude Code keeps a session's job entry while the session is working, idle or
stopped, and removes it when the session is deleted. That's the line the PRD
draws. The existing read, `removal.SessionListed`, returns "absent" for a
deleted session and also when the home directory can't be resolved or the
jobs directory can't be read, and the PRD needs those apart
(`parent-cant-tell`).

Key assumptions:

- A job entry is removed only on deletion, never on stop or idle.
- The worker's lineage entry is reachable from the dispatch id on its
  watcher marker, under the marker's workspace root.

#### Chosen: A three-state job-entry read, an observed lineage parent, and two readings 10 minutes apart

`jobstate.ReadPresence(jobsDir, sessionID)` returns a `jobstate.Presence`:
`present`, `absent` or `unknown`. It's `present` when `Find` decodes an
entry whose recorded session id is the parent's, as `SessionListed` checks
today. It's `absent` only after a successful directory read finds no
directory named by the full id or by a prefix of it. Everything else is
`unknown`: an empty `jobsDir`, a directory that can't be read, and a
matching directory whose `state.json` doesn't decode or names another
session. A doubtful entry therefore never reads as gone. `jobsDir` is
`<home>/.claude/jobs`, from the watcher's configured home, the same
directory reap reads. `internal/cli` supplies
`ParentFacts` to the watcher: it loads the worker's lineage entry, returns
the parent's session id only when the `ParentSession` link's source is
`observed` (otherwise the reason is `parent-unknown`), and the job entry's
`Presence`. The first `absent` sets `parent_gone_since`; an `absent` at
least 10 minutes later means gone for good; `present` clears it; `unknown`
changes nothing. The act calls `ReadPresence` again before the stop and before
the send.

#### Alternatives Considered

- **`SessionListed` plus a directory check in the caller.** Rejected: two
  reads can disagree, and every caller would repeat the check.
- **koto's anchor-closed reading alone.** Rejected: it puts the cheap
  first filter behind a command run, against the PRD's rule that a present
  parent costs no command. koto's reading is kept as the second, independent
  check (decision 4).
- **A host field in lineage to rule out parents on another host.** Rejected:
  a schema change for a case the PRD puts out of scope, which koto's ended
  check already covers.

### Decision 3: How the message is delivered and checked

Resolved inline.

The act is retask's core with caller kind `observe`: the armed gate, the
facts refusal (mode `auto`, no hold, no person in the last 30 minutes), the
saved-options checks, a stop, a settle, a flagless resume carrying a fixed
prompt, and an `observe` ledger entry. The prompt today is
`observeUnstickPrompt`, about a declined dialog, and the authority point is
`observe-unstick`, which refuses unless the worker decides the point itself.

Key assumptions:

- Stopping a live idle worker cuts nothing: it's between turns.
- A worker Claude Code has already stopped classes as stopped, not idle,
  and isn't considered.

#### Chosen: A request kind on the existing act

`UnstickRequest` gains `Kind` (`unstick`, the zero value, or
`orphan-return`) and `Identities`. `observerUnstick` branches on `Kind` in
three places and nowhere else. The prompt for `orphan-return` is a new
constant, `observeOrphanPrompt`, holding the PRD's five statements in order.
The authority point is `observe-orphan-return`, accepted when the record is
bound and the decider is `session`, `dispatcher` or `person`, refused with
`no-authority` when the worker isn't its instance's dispatched session with a
usable record, and with `authority-unreadable` when the check can't answer.
The PreStop and PreDeliver hooks, which already re-check authority, also
call a supplied `RecheckOrphan` that re-reads the worker's class, the
parent's presence and the `question-owner` answer, and refuse with
`not-idle`, `parent-live`, `owner-live` or `no-open-question`. Identities
are written to `told`, as `orphan-return` entries, only after a delivered
wake. Before that they live in
the act's own crash and retry records. The act's `InFlight` mark is written
before the stop, and a crash before the stop leaves the identities untold,
so the next pass may tell them. A refusal at any point writes nothing to
`told`.

**Gate order.** The gates run in the order the dialog path already uses,
and `DecideOrphan` shares `Decide`'s code for them. After the owner answer
and the told filter it checks the attempt, daily and host limits, then the
person window, and its last row picks `act` or `would-act` from the pass's
`canAct`, exactly as `Decide`'s last row does. So the armed-host gate is
evaluated in the pass, last, and again inside the act, where the PreStop and
PreDeliver check refuses with `disarmed` when acting was turned off
meanwhile. A limit or person-window hit reads its own word
(`attempts-used`, `daily-limit`, `host-limit`, `person-active`, all
`leave`) whether the host is armed or not. The authority check runs only in
the act: when `observerUnstick` starts, before retask reads anything, and
then in PreStop and PreDeliver. An unarmed host never reaches the act, so it
asks no authority check, and its `would-act` line names no decider. This
settles the order PRD R6 and R7 state.

`RecheckOrphan` has two outcomes that aren't a clean answer, and each is
named:

- The parent's job entry reads `unknown`. The re-check refuses with
  `parent-cant-tell`.
- The `question-owner` re-ask fails: the command errors, times out, answers
  something unreadable or `undecided`, or the pass's 30-second budget is
  spent. The re-check refuses with the contract's word for it
  (`answer-failed`, `answer-timeout`, `answer-unreadable`,
  `answer-undecided`), and a spent budget reads `answer-timeout` with the
  contract's detail `pass budget spent`.

The same rule names the decision-time case the PRD's R17 describes: an owner
ask the pass's 30-second budget leaves unasked reads `answer-timeout` with
the detail `pass budget spent`, sends nothing, counts no attempt, and the
runner asks it first on the next pass. The contract
(tsukumogami/niwa#783) already reads every run its pass budget can't fit
this way, so `question-owner` gets no word of its own for it.

A refusal in PreStop, of any kind, leaves the worker running and untouched,
and the next pass considers it again from the start.

A refusal in PreDeliver comes after the stop, so the worker is already
stopped. The act doesn't drop the wake there. It keeps a `PendingWake` with
`Kind: orphan-return` and the identities, the same record a stop that settled
without a wake leaves. On each later pass, the watcher's existing
`finishPending` first applies its staleness rule, unchanged and for every
kind: an empty turn id, a wake owed 24 hours, or a class other than stopped
(or one that's finished or gone) drops the record with `wake-stale`
(`cant-tell`) before anything is re-read or asked. A worker owed the message
that no longer classes as stopped was woken by someone else, so the message
isn't owed any more; `not-idle` is never written here. For a worker still
stopped, the stopped class stands in for idle, and `finishPending` runs
`RecheckOrphan` for the parent's entry and the owner answer only. In the
finishing act, PreStop's existing `pendingWakeStale` (stopped with its job
entry, on the turn the stop recorded) is the class check, and
`RecheckOrphan` there and in PreDeliver re-reads the parent and the owner,
not the class. `not-idle` comes only from a first act's PreStop and
PreDeliver, where the worker should still be idle. Then:

- **The re-check passes.** `finishPending` delivers the wake with
  `observeOrphanPrompt`, under the limits, the armed gate and the authority
  check in the order above, and then writes the `orphan-return` entries to
  `told`.
- **The re-check fails with a settled answer:** `parent-live`, `owner-live`,
  `no-open-question`, or `no-authority`. `finishPending` drops the record,
  the decision line carries that word, and the identities stay untold. The
  worker is left stopped, like any stopped worker. Its parent or the
  question's owner wakes it with `niwa retask`, as they would wake it with an
  answer.
- **The re-check can't tell:** `parent-cant-tell`, a failed re-ask, or
  `authority-unreadable`. `finishPending` keeps the record and tries again on
  the next pass. Nothing owed is ever dropped on a read that can't tell. The
  existing `PendingWakeMaxAge` of 24 hours still drops it with `wake-stale`.
Every one of these writes is made by the observer process, in its pass or
in the act it runs, through the store's existing write function.

#### Alternatives Considered

- **A new caller kind, `observe-orphan`.** Rejected: the PRD fixes `observe`,
  and the ledger, the question guard and the decision lines key on it.
- **A delivery function outside retask.** Rejected: a second wake path.
- **Reusing `observe-unstick`.** Rejected: its session-only rule refuses the
  supervised and strict workers whose deciding dispatcher is the one that's
  gone.

### Decision 4: Where "no session above is left to own it" is read from

Resolved inline.

niwa reaches koto only through workspace commands under the workspace-answers
contract (tsukumogami/niwa#783). koto's routing already walks an ended
dispatcher to a live successor, then upward, and only koto can see a
handover; niwa's lineage records the original parent and never re-parents.

Key assumptions:

- The contract lands first and accepts a fourth question under its version.
- koto adds the two reads the PRD names: the open questions waiting on a
  session or anchor for one runner chain, and a read-only owner read.
- A koto anchor closes when the workspace's reap hook runs
  `koto session anchor close`; without it the parent never reads ended and
  nothing is sent.

#### Chosen: A fourth question on the contract's runner, with a typed answer

`question-owner` uses the same `[session.answers.question_owner]`
configuration (`command`, `timeout` up to 20 seconds and 5 by default,
`path`, `env`), the same 30-second pass budget and 64 KiB cap, and the same
failure words as the other three. The request is `niwa.session.question/v1`
with the common fields plus an `owner` object (`parent_session_id`,
`parent_gone_since`, and an optional `open` list of identities). The parent
facts sit under `owner`, not at the request's top level, because the
contract already groups a question's own facts in an object (`dialog`,
`hold`); the same choice goes to the contract change in
tsukumogami/niwa#783. The answer is `niwa.session.answer/v1` with `answer`
set to `orphaned`, `owned`, `none` or `undecided`, `identities` for
`orphaned` (each matching `<raiser session id>/<decision id>`) and `owners`
for `owned` (each a session or anchor id). When the request carried `open`,
every answer word also carries `open`: the listed identities koto still
shows open, whatever each question's recipient. Anything else reads
`answer-unreadable`.

`open` exists for the due-question wake (tsukumogami/niwa#822), which shares
this ask and reads only `open`. This path never puts `open` on a request it
makes alone and ignores `open` on an answer; when both paths ask about the
same worker on one pass, the one request carries both the parent facts and
the `open` list, and each path reads its own part of the answer. An `owner`
whose `parent_session_id` is empty and whose `parent_gone_since` is absent
(empty `ParentFacts` and a zero `goneSince`) reads as "not an orphan
return": the command still answers one of the four words, and no orphan
decision is taken from it. With no command configured nothing is asked and the line
reads `question-owner-unconfigured`. The workspace command reads koto; niwa's
guide carries a reference script once koto has the reads.

An answer listing more than 32 identities or owners also reads
`answer-unreadable`. niwa can't check that a listed identity was raised by
this worker: a koto session id isn't the worker's Claude Code session id.
The check wouldn't buy much anyway, since a command that wanted to keep a
worker waiting could just answer `none`. Identities are recorded against
the one worker they were reported for, so a foreign identity can only
suppress a message about that same identity to that same worker.

On a pass, the runner asks the dialog questions first and `question-owner`
after them, so an owner ask only spends what's left of the 30-second
budget. An owner ask the budget leaves out is asked on the next pass.

#### Alternatives Considered

- **niwa walking lineage upward for a live ancestor.** Rejected: a successor
  is invisible to lineage, so a handed-over worker would be told wrongly.
- **niwa calling koto directly.** Rejected: it breaks the contract boundary.
- **A separate configuration key for this command.** Rejected: a second
  runner with second budgets for the same kind of call.

## Decision Outcome

The four choices form one pipeline on each pass. The watcher classes a worker
idle and, where it returns today, calls `DecideOrphan`. Cheap local reads come
first: the mode answer, the lineage parent (only an `observed` one), and the
parent's job entry through the three-state read. A present parent ends the
work for that worker at a file read. An unreadable or doubtful entry ends it
at `parent-cant-tell`. An absent one starts or continues the 10-minute wait
recorded on the worker's unstick state. Only a parent absent on readings 10
minutes apart reaches the contract's runner, which asks `question-owner`.
Only an `orphaned` answer with an identity not yet told reaches the act. The
act is the existing observe act with a request kind that swaps in the fixed
message, the `observe-orphan-return` authority point and the re-read hooks.
The armed gate, the limits, the person window, the ledger entry and the
question guard all apply unchanged. niwa never decides the question: the
message is a constant, koto is read only by the workspace's command, and
nothing is written to koto.

Together the four choices answer the questions this design was asked to
settle. A parent gone for good is told from one stopped for a while by its
Claude Code job entry. A stopped or idle session keeps the entry and a
deleted one loses it. The read is three-state, so an unreadable directory
or a doubtful entry never counts as gone. The entry has to stay gone across
readings 10 minutes apart and again at the act. "No session above is left
to own it" is read from koto, through the contract's fourth question,
because koto's routing is the only place a handover or a live owner above
is recorded. niwa's own finding is necessary but never enough. The message
is five fixed statements:

1. The session the question went to is gone, with no session above to own
   it.
2. The decision is the worker's again.
3. Read the question back where it was raised.
4. Decide it within your own authority, or record it as open to a person
   and ask.
5. Nothing was answered, approved or withdrawn for you.

A worker waiting with no recorded question is never covered: the owner
answer is `none` and nothing is sent.

## Solution Architecture

### Overview

The feature adds an idle branch to the observer's decision step, a
three-state job-entry read, two functions the CLI layer supplies to the
watcher, a fourth question on the workspace-answers runner, and a request
kind on the observe act. No new process, store or delivery route is added.

### Components

- **`internal/jobstate`: `Presence` and `ReadPresence`.** Three-state read
  of a session's job entry.
- **`internal/cli`: `parentFacts`.** Loads the worker's lineage entry from
  the marker's workspace root by dispatch id, and returns the parent's
  session id, the link's source and the entry's presence.
- **`internal/cli`: `askOwner`.** Wraps the answers runner's
  `question-owner` ask and returns an `OwnerAnswer`.
- **Watcher configuration.** `ParentFacts` and `AskOwner` join the
  functions `internal/cli` already passes the watcher, such as the session
  facts. The `observe` package stays free of `cli` and `workspace` imports.
- **`internal/observe`: `DecideOrphan`.** A pure function. Its first call
  covers the mode, the parent and the wait. Its second call covers the
  owner answer, the told record and the limits.
- **`internal/observe`: state.** The `UnstickState` fields
  `parent_session`, `parent_gone_since` and `told`, and the `PendingWake`
  fields `Kind` and `Identities`.
- **`internal/observe`: reason table.** New rows in `decisionReasons`, listed
  in the word table below with their decisions. Contract failures carry the
  contract's own words (`answer-failed`, `answer-timeout`,
  `answer-unreadable`, `answer-undecided`, `answers-config-unreadable`),
  whose rows the contract's change adds to the same table. `no-open-question`
  means the same thing in both places it's used: the owner answer says the
  worker has no open question waiting on a session, at the decision or at a
  re-read. The guide's table is rendered from this one.
- **The answers runner (from tsukumogami/niwa#783).** The `question-owner`
  request and answer types, the identity and owner grammars and caps, the
  unconfigured path, and dialog questions ordered ahead of owner asks.
- **`internal/cli`: the observe act.** `UnstickRequest.Kind` and
  `Identities`, `observeOrphanPrompt`, the `observe-orphan-return` check,
  `RecheckOrphan` in PreStop, PreDeliver and `finishPending`, and the `told`
  write after a delivered wake.

### The word table

Every word this feature adds gets a row in `decisionReasons` with its
decision. The row matters beyond the guide: `refusalDecision` records a
hook's refusal word as `leave` only when its row says `leave`, and as
`cant-tell` otherwise, so a word without a row would land as `cant-tell`.
`cant-tell` is kept for a fact that couldn't be read, as on main; a word
that says the worker isn't to be told is `leave`.

| Word | Decision | Where it's written |
|------|----------|--------------------|
| `mode-not-auto` | `leave` | the decision |
| `parent-unknown` | `leave` | the decision |
| `parent-live` | `leave` | the decision, a hook, `finishPending` |
| `parent-cant-tell` | `cant-tell` | the decision, a hook, `finishPending` |
| `parent-gone-waiting` | `leave` | the decision |
| `question-owner-unconfigured` | `leave` | the decision |
| `no-open-question` | `leave` | the decision, a hook, `finishPending` |
| `owner-live` | `leave` | the decision, a hook, `finishPending` |
| `orphaned` | `act` or `would-act` | the decision and the drained act |
| `already-told` | `leave` | the decision |
| `told-full` | `leave` | the decision |
| `not-idle` | `leave` | a first act's PreStop or PreDeliver |
| `state-unreadable` | `cant-tell` | the decision |

The contract's words (`answer-failed`, `answer-timeout`,
`answer-unreadable`, `answer-undecided`, `answers-config-unreadable`) keep
the rows the contract (tsukumogami/niwa#783) gives them: `answer-failed`,
`answer-timeout` and `answer-undecided` are `leave`, and `answer-unreadable`
and `answers-config-unreadable` are `cant-tell`. So a re-ask that can't be
read refuses the act as `cant-tell` through `refusalDecision`, and the main words this path
reuses (`attempts-used`, `daily-limit`, `host-limit`, `person-active`,
`disarmed`, `no-authority`, `authority-unreadable`, `wake-stale`,
`outcome-lost`) keep main's rows. `no-authority`'s meaning is widened to
name the `observe-orphan-return` point as well as `observe-unstick`.

### Key Interfaces

```go
// internal/jobstate
type Presence int
const (PresenceUnknown Presence = iota; PresencePresent; PresenceAbsent)
func ReadPresence(jobsDir, sessionID string) Presence

// internal/observe
type ParentFacts struct {
    SessionID string            // empty unless Source is "observed"
    Source    string            // lineage link source
    Presence  jobstate.Presence
}
type OwnerAnswer struct {
    Answer     string   // orphaned | owned | none | undecided
    Identities []string // orphaned, at most 32
    Owners     []string // owned, at most 32
    Open       []string // echoed when the request carried open; unread here
    Failure    string   // contract failure word, when the ask failed
    Detail     string   // the contract's detail, e.g. "pass budget spent"
}
type OrphanDecision struct {
    Decision string       // leave-alone | ask-owner | act | would-act
    Reason   string
    State    UnstickState // the update to write
    Tell     []string     // identities to tell when Decision is act
}
// limits is the same value the watcher builds for Decide: the worker's
// attempts and wake times, the host's act history, the last person activity.
func DecideOrphan(now time.Time, f Facts, p ParentFacts, st UnstickState,
    limits Limits, owner *OwnerAnswer, armed bool) OrphanDecision

// internal/observe, watcher configuration
ParentFacts func(m Marker) (ParentFacts, error)
// open is nil from this path; the due-question wake passes its list.
AskOwner    func(m Marker, p ParentFacts, goneSince time.Time, open []string) OwnerAnswer

// internal/observe, act request and pending wake
UnstickRequest.Kind       string   // "" (unstick) | "orphan-return"
UnstickRequest.Identities []string
PendingWake.Kind          string
PendingWake.Identities    []string

// internal/observe, kept state
UnstickState.Told map[string]map[string]time.Time // identity -> kind -> at

// internal/observe, decision line
DecisionLine.Identities []string // json "identities"
```

The kind keys in `told` are the request kinds: `orphan-return` here and
`due-wake` from tsukumogami/niwa#822. The 64 cap is `len(Told)`. The
decision line's identity list is the key `identities`, the name the
due-question wake also writes.

The watcher calls `DecideOrphan` at most twice per worker per pass. The
first call has no owner answer and returns `ask-owner` when the parent is
gone for good and a command is configured. The second call has the answer
and returns `act`, `would-act` or `leave-alone`.

### Data Flow

1. The pass classes the worker `turn ended waiting on someone, idle`. After
   the in-flight and pending-wake recovery, where `Watcher.decide` returns
   today, it reads the unstick state (`state-unreadable` on failure) and
   calls `ParentFacts`.
2. `DecideOrphan` checks, in order:
   - the mode answer (`mode-not-auto`);
   - the parent (`parent-unknown`, `parent-cant-tell`, `parent-live`);
   - the wait on `parent_gone_since` (`parent-gone-waiting`).
3. If the parent is gone for good and no command is configured, the line
   reads `question-owner-unconfigured`. Otherwise `AskOwner` runs after this
   pass's dialog questions, inside what's left of the budget; an ask the
   budget can't fit reads `answer-timeout` with the detail
   `pass budget spent` and goes first next pass.
4. A contract failure ends at the contract's word, `undecided` included as
   `answer-undecided`. `none` ends at `no-open-question` and `owned` at
   `owner-live`. For `orphaned`, identities that already hold an
   `orphan-return` entry in `told` are filtered out, and if none are left
   the line reads `already-told`. If the ones left that aren't yet keys in
   `told` don't all fit in its 64 identities, the line reads `told-full` and
   none of them is recorded.
5. The attempt, daily and host limits, then the person window, apply, each
   with its own word on any host. Last, an unarmed host records `would-act`
   with `orphaned` and goes no further: no authority check, no act.
6. On an armed host the act runs with `Kind: orphan-return`:
   - the authority check and the facts refusal;
   - `InFlight`;
   - PreStop: armed (`disarmed`), authority and `RecheckOrphan`;
   - the stop and settle;
   - PreDeliver: armed, authority and `RecheckOrphan` (a refusal here keeps
     a `PendingWake` of kind `orphan-return` for `finishPending`);
   - the resume with `observeOrphanPrompt` and the ledger entry;
   - then the `orphan-return` entries in `told`.
7. The decision line carries the reason word, the parent's session id, the
   answer, the owners or the identities (key `identities`), and the decider
   when the act ran.

## Implementation Approach

### Phase 1: Parent facts

- `internal/jobstate`: `Presence` and `ReadPresence`, with tests for:
  - an empty jobs directory and an unreadable one;
  - an entry under the full id and one under a prefix;
  - an undecodable entry and one naming another session;
  - no entry at all.
- `internal/cli`: `parentFacts` over the lineage store, with tests for each
  link source and for a missing entry.

These come first because every later phase consumes them, and they depend
on nothing new.

### Phase 2: Owner types and a stub runner

- `internal/observe`: `OwnerAnswer`, the identity and owner grammars and
  caps, and a stub `AskOwner` that tests can drive with each answer and
  each contract failure.

This lets the act and the decision be built and tested before the contract
lands.

### Phase 3: The act

- `UnstickRequest.Kind` and `Identities`, `PendingWake.Kind` and
  `Identities`, `observeOrphanPrompt`, the `observe-orphan-return` check,
  `RecheckOrphan` in PreStop, PreDeliver and `finishPending`, and the
  `told` write.
- The act is reachable only from tests until phase 4 wires the decision.

### Phase 4: The idle decision

- `internal/observe`: the state fields, `DecideOrphan`, the reason rows and
  their guide rendering, and `Watcher.decide` calling it for the idle class
  with the stub `AskOwner`.
- Unit tests on an injected clock:
  - the 9:59 and 10:00 boundaries;
  - the reset when the entry reappears;
  - a restart that keeps `parent_gone_since`;
  - an unknown read that changes nothing;
  - each reason word.
- Functional tests with a stub runner cover the PRD's acceptance criteria
  that don't need the contract.

This phase comes after phase 3, so a decision that returns `act` always
has an act to call.

### Phase 5: The owner question on the contract

- This needs tsukumogami/niwa#783 merged.
- `question-owner` in the answers runner, with:
  - its request and answer types;
  - dialog questions ordered ahead of it;
  - `askOwner` replacing the stub in the watcher's configuration.
- Functional tests with a stub koto behind the configured command:
  - each answer and each failure;
  - the pass budget;
  - both re-read points.

### Phase 6: Guide and live check

- The session-watcher guide: the idle branch, the reason rows, the
  `question-owner` question, and a reference command once koto has its
  reads.
- The reviewer checks on a real host, which need koto's reads.

## Security Considerations

**Untrusted command output.** The `question-owner` answer comes from a
workspace command that reads koto, so its output is untrusted. The message
is a constant, so no answer text reaches the session. The answer is parsed
into a fixed type with these limits:

- `answer` comes from a closed set;
- `identities` and `open` entries match `<raiser session id>/<decision id>`;
- `owners` match the contract's id grammar;
- each list holds at most 32 entries;
- output is capped at 64 KiB and the command at 20 seconds.

Anything else reads `answer-unreadable` and sends nothing. Only ids that
pass the grammar reach the decision line, so an answer can't write
arbitrary text into the record. The `told` record holds at most 64
identities and refuses with `told-full` rather than evicting one, so a
command can't grow the store without bound, and it can't flood `told` to
get an old question told again either. The command
runs with the environment and output handling the contract gives every
answers command.

**A false answer.** A command that answers `orphaned` about a worker whose
parent is present can't cause a send. niwa's own job-entry read has to
find the parent gone first: at the pass, before the stop and before the
send. A command that lists identities the worker didn't raise can only
mark those identities told for that worker. A command that wants a worker
kept waiting can answer `none` anyway, so identity ownership isn't a
boundary niwa can or needs to enforce.

**Forged lineage.** The lineage entry that names the parent is a file under
the workspace root, and an agent in that workspace could write it. It could
point a worker's parent at a session id that's already absent and mark the
link `observed`. niwa's own checks can't detect that. The one independent
check is koto's owner read behind `question-owner`: it reads who the
worker's questions actually wait on, from koto's store, not from lineage.
So the koto read is load-bearing. Until the contract and koto's reads
exist, nothing is asked and nothing is sent. A workspace whose command
doesn't use koto's owner read gives up that check. The worst result is
still bounded: a worker told to decide, or to ask a person, about a
question it raised itself.

**What the message does and doesn't grant.** The message conveys no
authority from the gone parent. It tells the worker to decide within its
own authority, which its authority record already sets, or to ask a person.
The question the worker reads back is one it raised itself, so the text it
acts on is its own. The authority difference from the unstick act is that
a dispatcher or person decider doesn't refuse the act. That widens who can
be woken, not what a woken worker may do, and it's named for the authority
owner's review.

**Waking a session.** The act stops and resumes a live worker, the same
power the unstick act already has. It runs only under these conditions:

- on an armed host;
- within the attempt (3), daily (6 per 24 hours) and host (12 per hour)
  limits;
- outside the 30-minute person window;
- never on a worker with a hold.

It's told at most once per identity. The `observe-orphan-return` check
refuses a worker that isn't its instance's dispatched session, or whose
record can't be read.

**State on the host.** The job entries live under the user's home, and the
unstick store, now holding the told record, lives under `~/.niwa/`. The
ephemeral-session guide already lists both among the places to deny agent
writes. The three-state read treats an unreadable directory or a doubtful
entry as "can't tell", never as gone.

**Races.** A parent whose job entry comes back between the last re-read
and the send is still told about. That window is the time it takes to
start the resume. A deleted session that somehow returns after the send
finds its worker has decided or asked a person, and both are recorded in
koto, where the parent will read them. A crash after `InFlight` and before
the stop leaves the identities untold, and they're eligible next pass.

**Data exposure.** Decision lines carry session ids, the parent's session
id, question identities, owner ids and the authority decider. They never
carry question text or command output. The request carries the contract's
fields plus the parent's session id and a time.

**Supply chain.** There's no new dependency. The command is configured in
the workspace's own `.niwa/workspace.toml`, with the same trust as the
contract's other commands.

**Residual risk.** Two items are accepted:

- A false `orphaned` answer can tell a worker its decision is back too
  early, but only after niwa has seen the parent's session gone for 10
  minutes.
- A workspace command that skips koto's owner read loses the only check
  against a forged lineage parent.

Two are escalated to their owners rather than accepted here:

- the feature's dependence on koto's reads, which aren't written yet;
- the `observe-orphan-return` decider rule, for the authority owner.

## Consequences

### Positive

- A worker left idle on a question to a deleted coordinator gets moving
  again without a person finding it, and without niwa deciding anything.
- Every existing safety on the act applies with no copy: the armed gate,
  the limits, the person window, the ledger entry and the question guard.
- The common case costs one file read: a present parent never reaches a
  command.
- The three-state job read fixes a read that conflated "can't read" with
  "gone", which other callers can adopt.

### Negative

- The feature does nothing until the contract and koto's reads land and a
  workspace configures `question-owner`.
- A workspace whose reap doesn't close koto anchors never sees a parent as
  ended, so its workers are never told.
- The act stops and resumes an idle worker to deliver a message, counting
  against the same limits as an unstick.
- The act's two re-reads re-ask `question-owner`, spending more of the
  30-second pass budget on a pass that acts.
- A crash between a send and its `told` mark can repeat the message once.

### Mitigations

- The unconfigured and no-reap cases fail safe and say so on the decision
  line (`question-owner-unconfigured`, `owner-live`), so a reader can tell
  why nothing was sent.
- The re-asks happen only on a pass that acts, and the host limit caps acts
  at 12 an hour.
- The repeated message is the same fixed text; a worker that already acted
  on it reads the question back and finds it settled.
