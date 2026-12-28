---
schema: design/v1
status: Current
problem: |
  The observer (`internal/observe`) classes a dispatched session standing on a
  permission prompt or question dialog but is built to act on nothing: its
  package may not import `internal/cli` or `internal/workspace`, and it can't
  start processes. Acting needs the dispatch mode, the hold, person activity,
  kept per-dialog state and retask's stop-and-wake core, all of which live
  outside it, plus a way to keep niwa's own wake from reading as a typed turn
  to shirabe's question guard.
decision: |
  The observer decides per pass and acts only through a function cli
  supplies: a pure decision table over facts read through a `Config.Facts`
  interface, a per-session state store the pass alone writes, and a `decision`
  line kind. On a host armed by `niwa observe arm` (accuracy check plus an
  explicit guard acknowledgement, re-checked daily), a background actor runs
  retask's core as a third caller kind `observe`, with the CLI's option
  checks, re-reads before the stop and before delivery, a narrow admission
  for a held session's permission prompt, and per-session and host rate
  limits. Its wakes land, with kind `observe`, in the delivery ledger the
  session-facts work keeps for every niwa wake, which shirabe's question
  guard and the last-person-activity fact both read.
rationale: |
  Reusing retask keeps one trusted path to stop and wake, with its lock,
  option drift check and copy removal, and keeps the observer free of
  process code by construction. Acting off the pass keeps record lines on
  their cadence. Sharing the session-facts work's ledger keeps one record of
  every wake for every reader instead of two that could drift, at the cost
  of a time-window match and of trusting the worker sandbox as holds do.
  Record-only phases ship first, and nothing acts until the parallel facts
  exist and a person arms the host.
upstream: docs/prds/PRD-session-unstick-dialog.md
decision_provenance: inline-resolved
---

# DESIGN: session-unstick-dialog

## Status

Current

## Context and Problem Statement

The observer started by `niwa dispatch` runs one pass every 120 seconds on a
single goroutine (`internal/observe/watcher.go`). Each pass reads the runner's
session listing, job state, transcript tail and liveness, gives every
dispatched session a class, and appends a session line to a private record
under `~/.niwa/observer/record/` when the session's reading changes. Two
classes, `permission prompt` and `question dialog`, carry `would:
unstick-dialog`. Nothing stands behind that word: the package doc and the
import guard (`internal/observe/import_test.go`) keep the observer from
importing `internal/cli`, `internal/workspace` or `internal/watch`, from using
`os/exec` outside its runner, and from sending signals. Facts from those
packages reach it only through function fields on `observe.Config` that
`internal/cli/observe.go` fills in.

The mechanism to move a stuck session exists in `internal/cli`. `retaskCore`
(`internal/cli/retask.go`) takes a worker view and a caller: it checks the
hold (`held-for-person`, `internal/cli/retask_hold.go`), stops a session
waiting on a person without `--interrupt`, re-reads its pending calls after
the stop, writes a decline block naming each call `waiting` or `cut`, wakes it
with `claude --bg --resume <sid> -- <task>` and no flags (flags would start a
copy), verifies the same session is running again, and removes any copy the
runner started. Two callers use it today, the CLI and `niwa watch`
(`retaskCallerWatch`, with a fixed prompt), and the deliverer accepts only
those two kinds. A worst-case retask takes about 110 seconds, close to a whole
pass.

The PRD asks for five things this design has to supply.

First, a decision per session standing on a dialog, made in a fixed order: if
any of the session's mode, wait record, attempt count, last person activity
or dialog age can't be read, record `cant-tell` and do nothing; leave an
`interactive` session (a readable launch record with no mode counts as
interactive) with `interactive`; leave a question dialog, or a permission prompt with a question among its
pending calls (read from the transcript tail the pass already classes), on a
session holding a wait record with `held`; leave a session with 3 attempts with
`attempts-used`; leave a session with person activity in the last 30 minutes
with `person-active`; leave a dialog younger than 10 minutes with `too-soon`;
otherwise `act`, or `would-act` when acting is off. Person activity means a
turn a person started after the opening task, or a person's answer to a
dialog, and never a turn niwa delivered. The dialog's age, the attempt count,
the latest attempt time and any pending wake survive observer restarts; the
count resets on person activity, on a clean turn end after an attempt, or 30
minutes after the latest attempt with no dialog seen.

Second, the act itself: retask's existing path with a fixed message, facts
re-read just before the stop and again between the stop and the wake, every
open call declined and nothing approved or answered, the same session id and
options, no copy left running. Only a `delivered` wake is an attempt; every
other retask outcome is `cant-tell` with retask's state word, and a session
stopped without a delivered wake keeps a pending wake that a later pass
finishes, after re-checking mode, wait record and person activity.

Third, a per-host gate: acting stays off until a person turns it on with a
niwa command that refuses unless all four accuracy conditions `niwa observe
summary` reports hold (at least 200 stops, every planted case right, fewer
than 1 in 100 corrected, no more than 1 in 5 can't tell). It stays on across
restarts until turned off.

Fourth, a decision line per deciding pass with the session, class, decision,
reason word, attempt count and outcome, listed in
`docs/guides/session-watcher.md` and held to the code by a test, without
moving the summary's counts.

Fifth, a wake record niwa writes before every wake from every caller (the
observer, `niwa retask`, `niwa watch`), outside the session's instance, that
names the woken turn from structured transcript fields and is documented as a
contract shirabe's question guard can read; the PRD makes it the delivery
ledger the parallel session-facts work keeps. Last person activity excludes the
turns it matches. Today a flagless `claude --bg --resume` turn is recorded
exactly like a person's typed later turn, so the guard allows a question in it
and starts its 30-minute "typed recently" window.

Mode, wait record and last person activity are recorded by separate work
running in parallel. This design reads them through an interface and doesn't
build them. Acting also has to wait on the host's accuracy record and on a
shirabe guard change that is out of this repository.

## Decision Drivers

- **No new way to move a session.** Retask's stop, wake-in-place and decline
  is the only mechanism; no forked copies, no resume with different options,
  no hook in launch settings (which `niwa resume` refuses).
- **The observer stays a recorder by construction.** Whatever acts must be
  supplied by `internal/cli`; the import guard must still prove the observer
  can't start processes or signal anything on its own.
- **Never act on doubt.** Every unreadable fact, every refusal and every
  unconfirmed outcome lands on `cant-tell` or leaves the session stopped, never
  on an approval, an answer or a copy.
- **Recording keeps its cadence.** A 110-second retask can't hold up the pass
  that records every other session.
- **The record-only path ships first and is useful alone.** Decisions,
  reasons and the gate must work and be readable before any acting code runs.
- **The parallel facts are an interface, not an assumption.** The observer
  reads mode, wait record and last person activity only through the
  session-facts document, and a fact that document can't give is unreadable.
- **One record of niwa's wakes.** The guard, the activity fact and the
  observer read the same ledger; shirabe's guard reads it under a 4-second
  watchdog, so it must be cheap to find and stable to parse.
- **Restarts don't shorten a wait or lose a count.** Per-session state
  persists in a private store beside the record.

## Considered Options

### Decision 1: The wake record

Resolved inline.

Every wake niwa delivers passes through one point, `retaskCore`'s step 8,
where `resumeWakeDeliverer.Deliver` runs `claude --bg --resume <sid> -- <task>`.
The runner records that turn exactly like a person's typed later turn
(`turnOrigin` human, `promptSource` typed). Two readers need to tell it apart:
shirabe's question guard, a hook with a 4-second watchdog that must fail
toward refusing a question, and the last-person-activity fact, which must not
count niwa's turn as a person's. The parallel session-facts work (niwa#697)
already adds such a record for its own activity fact: a per-session state file
in the launch store with a delivery ledger the shared retask core appends to
before every wake. Two records of the same event would drift, and readers
would have to reconcile them.

Key assumptions:

- The parallel work's ledger ships as its design describes: file
  `<root>/.niwa-launch/session-state/<sid>.json` (schema
  `niwa.session-state/v1`), entries `{at, kind}` appended under the file's
  writer lock before the prompt reaches the agent, each claiming the first
  human-labelled turn at or after it within 120 seconds, the newest 32 kept.
- Claude Code writes a woken session's user entry within 120 seconds of the
  wake, which that work measures on live sessions.
- The worker can't write the workspace root's `.niwa-launch/` directory (its
  sandbox denies writes to the root); file mode alone doesn't protect it,
  since the worker runs as the same user.

#### Chosen: the parallel work's delivery ledger, with an observer kind

The observer writes no wake record of its own. Its wakes go through
`retaskCore`, so they land in the same ledger as `niwa retask`, `niwa watch`
and `niwa resume`, with `kind` set to `observe` so a reader can tell an
unattended wake from a person's retask. Last person activity is the
parallel work's: transcript turns minus ledger claims, read by the observer
through `Config.Facts`. shirabe's question guard reads the same ledger with
the same claiming rule, so a question in a turn the ledger claims is refused
and the turn doesn't open the guard's "typed recently" window.

What this design needs from that work, beyond what its draft states, is in
Solution Architecture under Key Interfaces: the `observe` kind, the append
point after retask's final re-read, a documented way for the guard to find
and read the ledger, and an `unknown` activity when one claim window holds
more than one human-labelled turn.

The ledger's matching is by time, not exact. If a person types in the 120
seconds before niwa's turn is written, the entry can claim the person's turn
and leave niwa's reading as a person's. For the observer that error falls on
the safe side for acting (a turn that reads as a person's makes the session
`person-active`) and on the unsafe side for the attempt count (it resets it),
which the per-session daily limit in Decision 4 bounds.

#### Alternatives Considered

**A separate strict wake file per session, pinned by prompt id.** The earlier
draft of this design: `<root>/.niwa-launch/woken/<sid>.json` with a window
rule for the guard and an exact prompt-id match for activity. It would give
an exact match where the ledger gives a 120-second one, but it duplicates the
ledger for the same event, needs a second environment variable and dispatch
change, and rests on an unmeasured assumption that a resume writes a fresh
prompt id. Rejected in favor of one record niwa keeps for every reader.

**A host-level append-only log under `~/.niwa/`.** The guard would scan every
session's history, rotation loses entries, and it sits outside the
per-workspace launch store and its cleanup by reap.

**A marker in the task text.** Breaks the rule that readers never match on
message text.

### Decision 2: How acting runs beside the pass

Resolved inline.

A retask can take about 110 seconds against a 120-second pass on one
goroutine, and the PRD bounds how late an act may make any pass's lines (one
pass interval). The observer must also stay unable to act by construction.

Key assumptions:

- One act at a time across the host is enough: a stuck session waits at most
  one more pass for each act queued ahead of it.

#### Chosen: a background actor goroutine calling a function cli supplies

The watcher starts one actor goroutine when `Config.Unstick` is set. A pass
that decides `act` puts the session on the actor's queue (one slot per
session, so a session is never acted on twice at once) and returns; the actor
calls `Config.Unstick`, and its outcome comes back on a channel the next pass
drains into the state store and a decision line. The pass is the state
store's only writer: before it enqueues, it writes `in_flight` (the act's
start time) to the session's state file, and when it drains the outcome it
writes the attempt or the pending wake. A restart that finds `in_flight` with
no outcome reads the session: stopped, with a stop note that names the
observer's own stop and no interruption by a person, means a pending wake (the one
pass already wrote from the drained result, or, if the restart came first,
one built from `in_flight`'s time and the transcript's last turn id); stopped
where that can't be shown means no wake but a `turn-unproven` mark in
`dropped_wake`, with the line `cant-tell`, `outcome-lost`, since a person may
have made the stop and a wake would disturb them; running,
or stopped after a turn that began since and ended by itself, means the
outcome was lost and the line is `cant-tell`, `outcome-lost`, with no attempt
counted. The queue itself isn't kept; on shutdown the context is cancelled,
retask returns early with the worker stopped, and the next start finds
`in_flight`. Acts run in queue order, each bounded by retask's own timeouts,
and a host-wide rate limit (below) keeps one stalling session from taking
every slot.

The only acting code is the function value `internal/cli/observe.go` puts in
`Config.Unstick`; `observe` imports nothing new. The decision table takes a
`canAct` input, true only when `Config.Unstick` is set and the host is armed;
with it false, the table's last row is `would-act`, never `act`. With
`Unstick` nil, as in every record-only build and in the observer's own tests,
no actor starts and `act` is never reachable.

#### Alternatives Considered

**Acting inline in the pass.** One slow retask would delay every other
session's lines past the bound.

**A separate process per act.** Needs a spawner `observe` may not have, and
splits ownership of the state store between two processes.

### Decision 3: How retask admits the observer

Resolved inline.

`retaskCore` accepts the caller kinds `cli` and `watch`. The CLI runs the
saved-options and policy checks before the stop and the drift check after the
wake; watch skips both. A view built without cobra (`resolveRetaskTarget`)
lacks the host's `dispatch_permission_mode`, so its `policy-tightened` check is
incomplete. And retask refuses any session holding a hold
(`held-for-person`), while the PRD wants a held session's permission prompt
acted on and its question dialog left.

Key assumptions:

- The question tools are the ones the observer's question-dialog class
  already recognizes, so "is a question pending" has one answer across the
  observer and retask.

#### Chosen: a third caller kind with the CLI's checks and a narrow hold admission

`retaskCallerObserve` joins `resumeWakeDeliverer.Accepts`
(`internal/cli/retask_deliver.go`) for a live idle, live waiting or
`stoppedWithEntry` worker (the last is how a pending wake is finished), never
`liveBusy`, and runs `checkOptionsAndPolicy` and
`checkAfterWake` like the CLI (so a woken session can never carry other
options), and names the lock holder `observe`. The host-mode step of
`resolveWorkerTarget` moves into a helper both paths call. The fixed message
from the PRD is a constant checked once by `checkRetaskPrompt` in a test.

`retaskCaller` already has `PreStop`, `PreWake` and `PostCommit`
(`internal/cli/retask.go`). In the core's step 4 the CLI runs
`checkOptionsAndPolicy` and watch runs `PreStop`, as exclusive arms; for
`observe` that step runs both, the option check first. The observer's
`PreStop` re-reads the facts just before the stop, and for a pending wake
(where no stop follows) it is also where the check that the transcript still
ends on the recorded turn runs. The observer's `PreWake`, which runs once the
stop is confirmed, notes the stop's time and the transcript's last turn id
into the result `Unstick` returns. One hook is new, `PreDeliver`. Its order in the
core is `PreWake` (step 6), the final re-read (step 7), `PreDeliver`, the
ledger append, `Deliver`, then `PostCommit`; so the observer's last re-read
of the facts falls between the stop and the wake, and a `PreDeliver` refusal
leaves no ledger entry. `PostCommit` is unchanged; the observer sets none. A refusal from `PreStop` or `PreDeliver` comes back in
`UnstickResult.Reason` and is recorded as `leave` or `cant-tell` with that
word.

A new caller field, `AdmitHeldPrompt`, set only by the observer for a
permission prompt, lets a readable hold pass both hold checks when no
pending call read before the stop, nor again after it, is a question tool.
The pending calls can be anything else, a flagged shell command or an MCP
tool included: the safety comes from retask declining every open call and
approving nothing, not from which tool was flagged. So a held session that
hits an unrelated permission prompt is got moving, and only the held
question's dialog is left standing. A question tool among the pending calls
refuses `held-for-person`, as does an unreadable hold. The pass's table
normally catches both first (`leave`, `held`; `cant-tell`,
`hold-unreadable`); when retask's own check catches one the pass missed,
cli's `Unstick` maps `held-for-person` to `Reason` `held`, and the line is `leave`,
`held` as the PRD's table says, not a `cant-tell` with retask's word. The CLI and watch
never set it, so the refusal is unchanged for them. When the CLI or `niwa watch` already holds the instance lock, the
observer's retask refuses `concurrency` and the line is `cant-tell`.

#### Alternatives Considered

**Reusing the `cli` kind.** The lock holder and messages would name `retask`
for an act nobody typed.

**Clearing the hold around the act.** Leaves a window where a person-facing
hold is gone, and a crash leaves it cleared.

### Decision 4: Where state, the gate and decision lines live

Resolved inline.

#### Chosen: per-session state files, an armed marker, and a decision line kind

Per-session state lives in `~/.niwa/observer/unstick/<sid>.json` (schema
`niwa.observe.unstick/v1`: dialog class, `first_seen`, `prompt_id` (which
permission prompt it is, Decision 6), `attempts`,
`last_attempt`, `wakes` (the times of its delivered wakes in the last 24
hours, which no count reset clears), `in_flight`, `pending_wake` with the
stop's time and the transcript's last turn id, `updated`), written with
private modes and atomic rename. The host's acts live beside them in
`~/.niwa/observer/unstick/host.json` (schema `niwa.observe.unstick-host/v1`:
`acts`, the times of acts begun in the last hour). The pass writes both, as
the only writer: it appends to `acts` when it enqueues an act and to `wakes`
when it drains a delivered outcome, and drops entries past their window on
every write. An unreadable file is the unreadable-fact path; a missing one means no
history. Files go when the session's marker or instance does, and with the
record's 30-day bound.

A pending wake is finished only while the session is still stopped on the
turn the stop recorded. Its wait-record check is the one `AdmitHeldPrompt`
makes, so a held session whose first wake failed can still be finished: a
readable hold passes when no pending call is a question tool, and an
unreadable hold or a pending question tool leaves it stopped with `held` or
`hold-unreadable`. A session that moved on, or whose instance is gone,
clears it with a `cant-tell` line naming `wake-stale`. A pending wake older than 24 hours is dropped the
same way, leaving the session stopped for a person.

The gate is `~/.niwa/observer/armed` (schema `niwa.observe.armed/v1`:
`armed_at`, the summary it passed, and `guard_ack`), written by `niwa observe
arm`, which runs `observe.ReadSummary` once and refuses with each failing
condition named. `arm` also refuses unless given
`--guard-reads-wake-record`, the person's statement that the shirabe guard on
this host reads the delivery ledger; that's recorded as `guard_ack`.
`niwa observe disarm` removes the marker. Every pass reads and parses it: a
marker that doesn't parse, has another schema, or lacks `guard_ack` is
unarmed. Once a day the pass runs `ReadSummary` again; if a condition has
stopped holding, it removes the marker itself and writes a `decision` line
with `disarmed` and the failing condition, so a regressing record turns
acting off without a person.

Two limits sit above the table. A session gets at most 6 delivered wakes in
any 24 hours, however often its count resets (reason word `daily-limit`), and
the host gets at most 12 acts an hour across all sessions (`host-limit`),
which bounds a host at 288 acts a day. Both are `leave` rows checked after the
attempt limit, read from `wakes` and `acts`, with an act still `in_flight`
counted toward the daily limit; an unreadable `host.json` is
`cant-tell` with `attempts-unreadable`, like an unreadable session file.

Decision lines are a new record kind, `decision`. The record's reader already
skips kinds it doesn't know, so `log`, `summary` and the stop count are
unchanged, and the session line and its change-only writing stay as they are.

#### Alternatives Considered

**New fields on the session line.** Would change when session lines are
written and what the comparable reading holds.

**Checking the summary on every pass.** Reads up to 64 MiB a pass and lapses
whenever retention drops old days.

### Decision 5: The facts the parallel work supplies

Resolved inline.

#### Chosen: one facts function with three tri-state fields

`Config.Facts(Marker) SessionFacts` returns `Mode` (`interactive`, `auto`,
unreadable), `Wait` (none, held, unreadable) and `LastPersonActivity` (a
time, none, unreadable). cli fills it from the session-facts document alone,
as Key Interfaces maps it; there's no stand-in built from older records,
because the work is built after the session-facts work lands. What the
observer needs from that work is the contract in Solution
Architecture.

#### Alternatives Considered

**The observer deriving person activity from the transcript itself.**
Duplicates the parallel work and can't reliably see dialog answers.

### Decision 6: Which prompt an act is for

Resolved inline.

Added after the decisions above had shipped. The act they describe checked only
that the session still stood on a dialog of the same kind. But Claude Code lists
a session as standing at a permission prompt while a question is queued behind
it, and one prompt can follow another between a pass and the stop. So an act
could decline a question a person was about to answer, or stop a session that had
moved on to another prompt.

#### Chosen: one reader and one identity, for the pass and right before the stop

`observe.ReadPrompt` reads the session's transcript, its subagents' transcripts,
its job state and the status record of its process. It answers with a refusal, or
with an identity: a digest of `statusUpdatedAt`, the record's `waitingFor` and
the open calls' ids. Neither the time nor the ids are enough alone. The time
stands still when one of two waiting subagents is
answered, and the open calls can stay the same while the session goes from one
prompt to the next. With a subagent's call open beside another call the two
together can't tell either, so niwa leaves that session, and the alert and the
decision line say so.

The pass keeps the identity in the session's unstick state, so the ten minutes
belong to one prompt, and hands it to the act. The act compares it in
`PreStopFinal`, a hook the wake pass already had, which for the observer runs last
of all before the stop note: after the core's second listing and its second look
for a standing stop. A pending wake skips it, since no stop follows. A question
that a workspace lets the observer act on goes through the same hook, by the
listing's word, the session's open call, a subagent's open question,
`statusUpdatedAt` and the record's `waitingFor`: one call can bring up several
questions while it stays open.

A record that's missing or unreadable leaves the session, and so does a missing
field that every session at a dialog carries, and work in flight of a kind niwa
doesn't know: it may have open calls of its own. A Claude Code version that
renames such a field stops the observer from acting on permission prompts.
`needsAsk`, `block` and a question tool's name are different: missing is their
ordinary state, so a rename isn't noticed, and a question behind a permission
prompt could then be missed.

The reader of a session's own calls, which an ordinary retask and the wake pass
share, changed in one case: a transcript that holds only subagents' turns used to
read as nothing open, and now reads as unknown. The old answer was wrong for any
caller handed a subagent's file. A session's own transcript has turns of its own,
so for those callers nothing else changes.

A short time remains between the hook and the stop, because `claude stop` takes no
condition. The guide says what can happen in it. If Claude Code gets a conditional
stop, this act should use it.

#### Alternatives Considered

**The open calls alone.** They don't change when the session goes on to the next
of several open calls' prompts before a result is written.

**`statusUpdatedAt` alone.** It stands still when one of two subagents' prompts is
answered.

**Trusting the listing's word.** It reads `permission prompt` with a question open
behind the prompt.

## Decision Outcome

The observer stays a recorder that decides. Each pass, for every dispatched
session standing on a dialog, it reads the session's facts through a function
cli supplies, its kept state from its own store, and the gate from a marker
file, and runs the PRD's ordered table to one decision and reason word, which
it writes as a `decision` line. On a host that hasn't been armed, or in any
build where cli supplies no acting function, that is all it does. On an armed
host, an `act` goes to a background actor that runs retask's core as a third
caller kind, with the CLI's option checks, the facts read again before the
stop and between the stop and the wake, and a narrow admission for a held
session's permission prompt. Every wake from any caller is appended to the
session's delivery ledger before it's sent, the observer's with kind
`observe`, so shirabe's guard can refuse a question in that turn and the
last-person-activity fact leaves it out.

The work is built after the session-facts work lands, so there's no interim
facts source: from the first step, `Config.Facts` maps the session-facts
document, and a session whose activity reads `unknown` gets `cant-tell` with
`activity-unreadable`. Acting needs three things on a host: the parallel facts, the
host's record passing the accuracy check and a person arming it, and, by the
person's acknowledgement at arming, shirabe's guard reading the ledger.

## Solution Architecture

### Overview

```
pass (internal/observe)                         actor goroutine
  classify -> standing on a dialog?               Config.Unstick (cli)
  Config.Facts (cli) + unstick store + armed  ->    retaskCore, kind observe
  decision table -> decision line                    PreStop: re-read facts
  act? enqueue -------------------------------->     PreDeliver: re-read facts
  drain outcomes <------------------------------     step 8: ledger append, Deliver
                                                     step 9: verify
```

### Components

- **`internal/observe/decide.go`**: the decision table as a pure function over
  the class, `SessionFacts`, the session's state and the clock, returning the
  decision and reason word. The decision and reason words are constants listed
  in one table that a test holds against `docs/guides/session-watcher.md`.
- **`internal/observe/unstick_store.go`**: reads and writes
  `~/.niwa/observer/unstick/<sid>.json`; keeps `first_seen` per dialog
  (restarted when the class changes, and for a permission prompt when it's
  another prompt or niwa can't tell, Decision 6), the attempt count and its
  reset rules,
  and the pending wake.
- **`internal/observe/actor.go`**: the queue, the single actor and the outcome
  channel; started only when `Config.Unstick` is set. The pass alone writes
  the state store, marking `in_flight` before it enqueues.
- **`internal/observe/record.go`**: the `decision` line kind
  `{t, kind: "decision", session, class, decision, reason, attempts, outcome}`.
- **`internal/cli/observe.go`**: fills `Config.Facts` and `Config.Unstick`,
  and adds `niwa observe arm` and `niwa observe disarm`.
- **`internal/cli/observe_unstick.go`**: the `Unstick` implementation: builds
  the worker view, resolves host mode through the shared helper, and calls
  `retaskCore` with kind `observe`, the fixed message, `AdmitHeldPrompt` for a
  permission prompt, and `PreStop`/`PreDeliver` hooks that re-read the facts and
  refuse with the table's reason word.
- **The session-facts work's store and facts builder** (its
  `internal/workspace/session_state.go`, `internal/activity` and
  `internal/cli/session_facts.go`), which this design uses, not builds: cli's
  `Config.Facts` maps that builder's document onto `SessionFacts`, and the
  observer caller passes kind `observe` to the ledger append in the shared
  retask core.

### Key Interfaces

```go
// observe.Config additions
Facts   func(Marker) SessionFacts
Unstick func(ctx context.Context, m Marker, req UnstickRequest) UnstickResult

type SessionFacts struct {
    Mode         Fact[string]    // "interactive" | "auto"
    Wait         Fact[bool]      // held or not
    LastPersonActivity Fact[time.Time] // zero with OK = none
}
type Fact[T any] struct { Value T; OK bool } // OK false = unreadable

type UnstickRequest struct {
    Class     Class
    Finish    bool      // true = finish a pending wake; retask skips the stop
    StoppedAt time.Time // set when Finish: pending_wake's stop time
    TurnID    string    // set when Finish: the turn the stop recorded
}
type UnstickResult struct {
    State     string    // retask's state word
    Reason    string    // the reason word a hook refusal named; empty otherwise
    Stopped   bool
    StoppedAt time.Time // when Stopped: the confirmed stop's time
    TurnID    string    // when Stopped: the transcript's last turn id
}

// WakeLedgered reports whether the session's delivery ledger holds an
// `observe` entry with at in [from, to]: from is the act's in_flight time,
// to the time the outcome was drained. ok is false when the ledger can't be
// read. cli implements it over the session-facts work's state file.
WakeLedgered func(m Marker, from, to time.Time) (found, ok bool)
```

`Config.Facts` maps the session-facts document (`niwa.session.facts/v1`)
like this. `mode.value` gives `Mode`; `set_by: not-recorded` reads
`interactive`, as the PRD says, and `unreadable: true` reads unreadable.
`wait: null` is not held, an object is held, and `{"unreadable": true}` is
unreadable. `activity.state` `at` gives the time, `none` gives none, and
`unknown` (any reason) reads unreadable. There's no other source: the work
is built after the session-facts work lands.

`Unstick` runs retask as the `observe` caller. For an act (`Finish` false)
the result carries `StoppedAt` and `TurnID` when the stop reached `PreWake`
(a stop refused earlier, by a settle timeout or the hold re-check, carries
`Stopped` alone, and the pass builds the pending wake as the restart path
does); the
actor sends the result on its one outcome channel, and the next pass drains
it and, when the session was stopped but no wake delivered, writes them as
`pending_wake`. A stop whose command failed (`stop-failed`) may have worked or
not, so it leaves a mark and no pending wake. A restart before that drain finds
only `in_flight`, and, unless a turn has run since and ended by itself, builds
the pending wake from `in_flight`'s time and the transcript's last turn id when
the stop note shows the observer's own stop, and leaves a mark when it doesn't
or a person interrupted the session: the turn id is what the finish check matches on, and the earlier
time only makes the 24-hour drop come sooner. For a pending
wake (`Finish` true) the request carries `pending_wake`'s stop time and turn
id, retask skips the stop (the worker is already `stoppedWithEntry`), and the
hook checks the transcript still ends on that turn. `Reason` carries the
reason word a hook refusal names (`person-active`, `held`, `hold-unreadable`,
`interactive`, an unreadable fact's word, or `wake-stale`); the hooks return
it as a typed error retask passes back unchanged. With `Reason` empty, `State`
is retask's own state word.

What this design needs from the session-facts work that its draft doesn't
yet state, sent to its coordinator as asks rather than assumed:

1. A ledger `kind` value `observe`, passed by the retask caller, beside the
   kinds retask, watch and resume write.
2. The ledger append placed after retask's final re-read (step 7) and the new
   `PreDeliver` hook, immediately before `Deliver`, not after `PreWake`, so
   an append is never left for a wake the observer's last re-read cancels
   (the draft's remove-on-refusal also covers that, but the order keeps the
   window shortest).
3. A reader contract for outside readers: the state file's location given to
   a session through a variable in the dispatch settings env and launch env
   (recorded in the launch record and set again on every wake, as
   `NIWA_DISPATCH_MODE` is), and the schema, ledger fields and claiming rule
   documented in a guide as stable, so shirabe's guard can read the ledger
   directly within its watchdog without running niwa.
4. `activity` reading `unknown` (a new reason, such as `ambiguous-claim`)
   when one ledger entry's 120-second window holds more than one
   human-labelled turn, so the claiming error the draft accepts never reads
   as "no person activity".

The facts reader must stay lock-free and write nothing, as that draft
already states, because the observer calls it every pass.

### Data Flow

1. A pass classes session S as `permission prompt` for the first time; the
   store records `first_seen`. The decision line reads `leave`, `too-soon`.
2. Ten minutes on, with S in auto mode, no hold, no person activity in 30
   minutes and fewer than 3 attempts, the table gives `act`. Unarmed, the line
   reads `would-act`. Armed, S is enqueued and no line is written yet; the pass that drains the
   outcome writes one line, `act` with outcome `delivered` or `cant-tell` with
   retask's state word.
3. The actor's `Unstick` re-reads the facts in `PreStop` and looks at the
   dialog once more right before the stop (Decision 6); retask stops S,
   re-reads pending calls, re-reads the facts in `PreDeliver`, appends a
   ledger entry with kind `observe`, delivers the wake and verifies S running
   under its own id.
4. The next pass drains the outcome: `delivered` increments the attempt
   count; anything else is a `cant-tell` line with retask's state word, and a
   stopped S gets a pending wake that later passes finish after re-checking
   mode, hold and person activity and that S is still stopped on the same
   turn.

## Implementation Approach

One pull request, in this order, so every commit before the acting step
leaves a build that records and never acts. It's built after the
session-facts work lands, and reads that work's facts and ledger.

### Phase 1: Decision record (record-only)

The decision table with its `canAct` input (always false in this phase),
every row of it including the two rate-limit rows, the state store with its
`wakes` and `host.json` history, `Config.Facts` mapped from the
session-facts document, the `decision` line kind, and the full reason-word
list, including the words later phases first produce (`outcome-lost`,
`wake-stale`, `disarmed` and its `ledger-missing` condition), in
`docs/guides/session-watcher.md` with its test.
The limit rows are tested on seeded history, since nothing delivers a wake
yet.
`Config.Unstick` stays nil. Every decision is visible on the record; nothing
acts.

### Phase 2: The gate (record-only)

`niwa observe arm` (with `--guard-reads-wake-record`) and `disarm`, the armed
marker's strict reader, the daily re-check and automatic disarm, and the
gate's documentation, which points at the session-facts
work's ledger contract and names the shirabe dependency. `canAct` still can't
be true: no acting function exists.

### Phase 3: The observer caller in retask

`retaskCallerObserve` in the deliverer's `Accepts`, the shared host-mode
helper, the `PreStop` and `PreDeliver` hooks, the ledger kind `observe`, the
fixed message constant, and `AdmitHeldPrompt` with its question-tool check, with
retask tests for each refusal path. No observer code calls it yet.

### Phase 4: Acting

The actor goroutine, `Config.Unstick` from cli, `in_flight` and pending wakes
with their restart handling, acting only on armed hosts, and `Config.WakeLedgered` with the `ledger-missing` disarm. The import guard
gains a test that the only path to retask is the `Unstick` value.

## Security Considerations

The feature stops and wakes sessions without a person asking. Treating the
worker as a possible adversary, the risks are acting on the wrong session,
approving or answering something, starting a session with different options,
a worker forging the record that tells niwa's turns from a person's, a worker
that keeps stalling to burn unattended turns, and acting before shirabe's
guard can tell niwa's wake from a person.

**Acting on the wrong session** is bounded by the gate and the table: nothing
acts until a person arms the host against a record that passed the accuracy
check, every unreadable fact lands on `cant-tell`, and the facts are read
again just before the stop and between the stop and the wake. Retask's own
checks (the instance lock, the job entry, the stray-session and busy checks,
the saved options and host policy) still run, since the observer is a caller
of the same core with the CLI's checks. Session ids are checked against the
runner's grammar before they form a file path.

**Nothing is approved or answered.** Retask declines every open call and the
observer passes no approval to the runner. The fixed message (a constant; no
session-written text reaches the wake) tells the agent nothing was approved
and not to retry the declined call or reach the same result another way.
A woken session keeps its options because the wake carries no flags and the
drift check after the wake stops a session that came back different. A copy
the runner starts is removed.

**The ledger is a trust boundary.** A worker that could write the
session-state file could add entries, making more of its turns read as
niwa's (the guard refuses more, which is safe, but the observer could also
miss a person's turn). Or it could remove entries, making niwa's woken turn
look typed, so the guard would allow a question and the turn would count as
person activity. Since the session-facts work creates the file lazily, a
deleted file reads the same as one that never had entries. The only
protection is the worker's sandbox denying writes to the workspace root's
launch store, which already protects the hold and launch records. File modes
don't help against the same user. The ephemeral-instance guide's deny list
reaches the ledger only through its entry for the workspace root directory
itself (`.niwa-launch/` is under the root and is no instance), so the gate's
documentation adds `.niwa-launch/session-state/` to that list by name, and
the observer's own `~/.niwa/observer/` is already on it through `~/.niwa/`.

Deletion is the case that matters: a deleted ledger reads like one that never
had entries, so the guard would treat niwa's woken turn as typed. niwa can't
prevent that for the turn in which it happens. It can notice it: when the pass
drains a delivered wake, it calls `Config.WakeLedgered` for the window from
the act's `in_flight` time to the drain, and if no `observe` entry falls in
it, or the ledger can't be read, it disarms the host with a `disarmed` line
naming `ledger-missing`. Each pass drains the actor's outcomes before it
decides anything, so the host's next act always comes after this check;
the one woken turn is the whole gap. The check catches deletion only: a
worker that deletes the ledger and writes a forged `observe` entry in the
window passes it, so it is a tripwire for the crude case, not a control; when it fires, one tampered session turns
acting off rather than being acted on again. The ledger holds times and
kinds, never message text or credentials.

This residual risk, forging or deleting the ledger from inside an
unsandboxed or misconfigured worker, is accepted, not mitigated by niwa: it's
stated in the PRD's Known Limitations, and the gate's documentation tells the
person arming a host that the deny list is what it rests on.

**The time match.** The ledger claims the first human-labelled turn within
120 seconds of a wake. A person typing in that window can have their turn
claimed and niwa's read as theirs. For acting, that reads as `person-active`
and the observer leaves the session; the ask for an `unknown` reading when a
window holds two such turns turns it into `cant-tell`. The guard's side is
the unsafe one: if a person types within the window just before niwa's wake
lands, the entry claims the person's turn, niwa's turn reads as typed, and
the guard would let a question through in it. The `unknown` reading narrows
this only once both turns have landed. The residual case needs a person
typing into a session in the same two minutes the observer decided nobody had
been there for 30, and it's escalated with the ledger risk above.

**Unattended spend.** A worker that stalls, ends a turn cleanly and stalls
again would reset its count each cycle, and a niwa turn misread as a
person's resets it too. The per-session limit of 6 wakes in 24 hours and the
host limit of 12 acts an hour cap the stops, wakes and model turns the
observer can cause, whatever the count resets: at most 288 acts a day on one
host. The cap rests on `wakes` and `host.json`, so like the ledger it holds
only while the sandbox keeps workers out of `~/.niwa/`; a worker that could
write there could clear its history and the cap with it.

**A person at the dialog.** The observer can't see someone looking at a
dialog they haven't answered yet; only person activity the session-facts
work reports holds it back. The 10-minute dialog window and 30-minute person
window narrow this, and the hold remains the way a person keeps a question
for themselves.

**The gate's integrity.** The armed marker is parsed, not stat'ed; a marker
lacking the guard acknowledgement is unarmed. The accuracy condition is
re-checked daily and acting turns itself off when it stops holding. The
record and marker live under `~/.niwa/observer/` with private modes, in the
same place the observer already writes and the same deny list covers. The
unstick state files and `host.json` sit there too, and need it: deleting them
would reset the limits' history and drop a pending wake.

**Acting before shirabe's guard reads the ledger** is the largest remaining
risk: a woken worker could open a question and the guard would let it
through as a typed turn. `niwa observe arm` refuses without
`--guard-reads-wake-record`. That flag is a documentation gate, not a
control: it makes the person state, when arming, that the guard reads the
ledger, and niwa verifies nothing about it. It can go stale if the guard
regresses or the host's shirabe changes, and the daily re-check covers only
the accuracy conditions, not the guard. The gate's documentation says to
disarm when the guard changes.

**Sandboxed workers are an assumption.** Every protection above that rests
on the deny list holds only for a worker running under sandbox write
restrictions, as dispatched workers do under the ephemeral-instance guide.
The gate's documentation says acting shouldn't be armed on a host whose
dispatched workers run without them.

**Decision lines carry session-derived text** (session names, retask's state
words). They follow the untrusted display text rule in
`docs/guides/program-results.md`: a reader shows them and acts on none of
them.

**Not applicable.** Nothing is downloaded or run beyond the existing
`claude --bg --resume` wake, and no new dependency is added. The shirabe
change is a consumer of a file niwa writes; it reads niwa's file and trusts
nothing in it beyond times and kinds, so it adds no path for niwa to run
shirabe code or the reverse.

`AdmitHeldPrompt` narrows a refusal: only the observer sets it, only for a
permission prompt, only when no pending call is a question tool, and an
unreadable hold still refuses. On a held session a question tool is never
declined by the observer: a pending set that mixes a question with a flagged
command refuses `held-for-person` before the stop, so nothing is declined
and the dialog stays for the person. On a session with no hold, the
observer declines a question unless the workspace's answers hold the session,
a workspace with no answer command included, and tells the agent it was
answered for nobody; a question open at
a permission prompt leaves the session alone (Decision 6). It never approves
the flagged call; retask
declines it like every other open call, and the fixed message tells the
agent not to retry it or reach its result another way.

## Consequences

### Positive

- Auto workers stuck on a dialog nobody answers get moving again without a
  person, through the one path niwa already trusts to stop and wake.
- The record shows every decision and its reason on every host, armed or not,
  which is the evidence for tuning the windows and the attempt limit.
- One ledger records every niwa wake for every reader, so `niwa retask` and
  `niwa watch` wakes stop passing for a person's turn as soon as shirabe
  reads it.

### Negative

- The observer gains a path to act, so the "acts on none" statement in its
  package doc and guide becomes "acts only through the function cli supplies,
  only on armed hosts".
- The observer's acting depends on the session-facts work landing with the
  four asks in Key Interfaces; until it does, every decision is `cant-tell`.
- The ledger's match is by a 120-second window, not exact, so one turn per
  wake can be misattributed.
- Until shirabe's guard reads the ledger, a woken worker can still open a
  question.
- A held session's unrelated question dialog stays standing, since the hold
  doesn't say which question it's for.

### Mitigations

- The import guard keeps proving the observer starts no process and signals
  nothing; a new test proves `Config.Unstick` is the only route to retask.
- `niwa observe arm` refuses without `--guard-reads-wake-record`, so a host
  isn't armed before the guard change ships without someone saying it has.
- The per-session and host limits cap what a stalling worker, or a
  misattributed turn, can cost.

### Dependency on shirabe

niwa's side is self-contained: the session-facts work writes the ledger,
the observer's wakes go into it with kind `observe`, and niwa documents how
an outside reader finds the ledger and tells its wakes apart. The change
that makes the question guard use it is separate shirabe work: the guard
(and `question render` and `answer`, which share its rule) must, for a
session the ledger's location variable names, read the session's ledger,
treat a turn an entry claims under the documented rule as a turn nobody
typed, both for the question it guards and for its "typed recently" window,
and refuse when the file exists but can't be read. That change ships in
shirabe, is routed separately, and is not part of this design's pull
request.
