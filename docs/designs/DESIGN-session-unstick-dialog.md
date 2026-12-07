---
schema: design/v1
status: Proposed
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
  limits. Every wake from any caller writes a `niwa.wake/v1` entry to a
  per-session file in the launch store before sending, and pins the woken
  turn's prompt id after it's confirmed.
rationale: |
  Reusing retask keeps one trusted path to stop and wake, with its lock,
  option drift check and copy removal, and keeps the observer free of
  process code by construction. Acting off the pass keeps record lines on
  their cadence. A strict per-session wake file in the launch store gives
  the guard and niwa's activity fact the same evidence with opposite safe
  readings, at the cost of trusting the worker sandbox as holds already do.
  Record-only phases ship first, and nothing acts until the parallel facts
  exist and a person arms the host.
upstream: docs/prds/PRD-session-unstick-dialog.md
decision_provenance: inline-resolved
---

# DESIGN: session-unstick-dialog

## Status

Proposed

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
interactive) with `interactive`; leave a question dialog on a session holding
a wait record with `held`; leave a session with 3 attempts with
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
contract shirabe's question guard can read. Last person activity excludes the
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
- **The parallel facts are an interface, not an assumption.** Until mode,
  wait record and last person activity exist, the rule decides `cant-tell`.
- **The wake record is a cross-repo contract.** shirabe's guard reads it under
  a 4-second watchdog, so it must be cheap to find, stable to parse, and fail
  toward refusing.
- **Restarts don't shorten a wait or lose a count.** Per-session state
  persists in a private store beside the record.

## Considered Options

### Decision 1: The wake record

Delegated to /decision. Its report stays with the design run; the substance is carried here in full.

Every wake niwa delivers passes through one point, `retaskCore`'s step 8,
where `resumeWakeDeliverer.Deliver` runs `claude --bg --resume <sid> -- <task>`.
The runner records that turn exactly like a person's typed later turn
(`turnOrigin` human, `promptSource` typed). Two readers need to tell it apart:
shirabe's question guard, a Rust hook with a 4-second watchdog that must fail
toward refusing a question, and niwa's own last-person-activity fact, which
must not count a person's turn as niwa's. The record has to be written before
the wake is sent, live outside the session's instance, and match a turn by
session id, turn time and prompt id only, never by message text.

Key assumptions:

- A flagless `claude --bg --resume` writes its first turn-start line with a
  fresh prompt id, timestamped after the wake was sent. This needs a live check
  before the contract ships; until then the pin takes the first turn start in
  the window whatever its origin fields and records those fields for audit.
- The guard's hook input carries the session id, prompt id and transcript path.
- The worker can't write the workspace root's `.niwa-launch/` directory (its
  sandbox denies writes to the root); file mode alone doesn't protect it, since
  the worker runs as the same user.
- Every writer holds the retask instance lock taken at the core's first step.

#### Chosen: one strict wake file per session in the launch store

`<root>/.niwa-launch/woken/<sid>.json`, schema `niwa.wake/v1`, beside the hold
records in `<root>/.niwa-launch/held/`. Fields: `schema`, `session_id`, and
`wakes`, a list of entries `{wake_id, caller (observer|cli|watch), sent_at,
not_before, not_after, state (sent|pinned|unpinned), prompt_id, turn_at,
turn_origin, prompt_source}`. `retaskCore` writes the entry in step 8 after its
final re-read and before `Deliver`; a failed write refuses the retask and
leaves the worker stopped, as a failed stop note does today. In step 9, after
the wake is confirmed, niwa reads the transcript tail for up to 3 seconds for
the first user line with the session's id and a timestamp in the window, and
pins its prompt id; with none it marks the entry `unpinned`. Only retask writes
the file, always under the instance lock; nothing pins an entry later.
Session ids are checked against the runner's id grammar before they form a
path. Dispatch writes an empty
file (`wakes: []`) for every session it starts, so a missing file means
"refuse", never "never woken".

The location reaches readers through `NIWA_WAKE_DIR`, set in the dispatch
settings env and launch env exactly as `NIWA_DISPATCH_MODE` is, recorded in
the launch record, and set again on every wake's process environment from the
record. Because every wake builds its environment from the launch record, a
session dispatched with the variable keeps it on every wake. Variable unset
means the session predates the contract, which the observer treats as a
reason not to act (`no-wake-record`).
Variable set and the file missing, unreadable, over 64 KiB or of the wrong
schema means a reader refuses.

The two readers apply opposite safe directions. The guard treats a turn as
niwa's, and refuses a question in it, if its prompt id matches an entry or its
turn-start time falls in any entry's window `[sent_at - 2s, sent_at + 25s]`
(2 seconds of slack before; 20 of verify, 3 of pinning and 2 of slack after),
pinned or not. Last person activity counts a turn as niwa's on an exact
prompt-id match. A turn inside the window of an `unpinned` entry is read
toward safety for each use: it counts as person activity for the
`person-active` check (the dialog is left), and it never resets the attempt
count, so a wake that failed to pin can't open the person window for a worker
nor lift its attempt cap. The file keeps at
most 16 entries and drops entries older than 14 days, pruned only by a writer
under the lock; `niwa reap` removes it next to the hold.

#### Alternatives Considered

**One file per wake under `woken/<sid>/`.** The guard would list a directory
and parse several files inside its watchdog, an empty directory can't be told
from swept history, and per-wake isolation buys little when writers are
serialized by the instance lock.

**A host-level append-only log under `~/.niwa/`.** The guard would scan every
session's history, rotation loses entries, and it sits outside the
per-workspace launch store and its cleanup by reap.

**A time window with no pinned prompt id.** Last person activity couldn't be
exact, no one window length is safe for both readers, and a failed wake would
mark a person's turn as niwa's. Its window rule survives as the guard's
fallback.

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
no outcome reads the session: stopped means a pending wake, running means the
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

- The runner's built-in tools that never ask a person are a fixed, known set
  niwa can list.

#### Chosen: a third caller kind with the CLI's checks and a narrow hold admission

`retaskCallerObserve` joins `resumeWakeDeliverer.Accepts`
(`internal/cli/retask_deliver.go`), runs `checkOptionsAndPolicy` and
`checkAfterWake` like the CLI (so a woken session can never carry other
options), and names the lock holder `observe`. The host-mode step of
`resolveWorkerTarget` moves into a helper both paths call. The fixed message
from the PRD is a constant checked once by `checkRetaskPrompt` in a test.

Two hooks join `retaskCaller`. `PreStop` runs after classification and before
the stop (the CLI's option check moves into it for the `cli` kind, unchanged
in effect). `PreDeliver` runs after step 7's final re-read and immediately
before the wake entry is written, so the observer's last re-read of the facts
falls between the stop and the wake. A refusal from either is a `cant-tell`
or `leave` with the reason word the hook returns.

A new caller field, `AdmitHeldPrompt`, set only by the observer for a
permission prompt, lets a readable hold pass both hold checks when every
pending call read before the stop, and again after it, names a tool on an
allow-list of built-in tools that never ask a person (shell, file edit and
write, file read and search, web fetch). A question tool, a tool from an MCP
server, or any name not on the list refuses `held-for-person`, as does an
unreadable hold. The CLI and watch never set it, so the refusal is unchanged
for them. When the CLI or `niwa watch` already holds the instance lock, the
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
`niwa.observe.unstick/v1`: dialog class, `first_seen`, `attempts`,
`last_attempt`, `in_flight`, `pending_wake` with the stop's time and the
transcript's last turn id, `updated`), written with private modes and atomic
rename. An unreadable file is the unreadable-fact path; a missing one means no
history. Files go when the session's marker or instance does, and with the
record's 30-day bound.

A pending wake is finished only while the session is still stopped on the
turn the stop recorded; a session that moved on clears it with a `cant-tell`
line naming `wake-stale`. A pending wake older than 24 hours is dropped the
same way, leaving the session stopped for a person.

The gate is `~/.niwa/observer/armed` (schema `niwa.observe.armed/v1`:
`armed_at`, the summary it passed, and `guard_ack`), written by `niwa observe
arm`, which runs `observe.ReadSummary` once and refuses with each failing
condition named. `arm` also refuses unless given
`--guard-reads-wake-record`, the person's statement that the shirabe guard on
this host reads the wake record; that's recorded as `guard_ack`.
`niwa observe disarm` removes the marker. Every pass reads and parses it: a
marker that doesn't parse, has another schema, or lacks `guard_ack` is
unarmed. Once a day the pass runs `ReadSummary` again; if a condition has
stopped holding, it removes the marker itself and writes a `decision` line
with `disarmed` and the failing condition, so a regressing record turns
acting off without a person.

Two limits sit above the table. A session gets at most 6 delivered wakes in
any 24 hours, however often its count resets (reason word `daily-limit`), and
the host gets at most 12 acts an hour across all sessions (`host-limit`).
Both are `leave` rows checked after the attempt limit.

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
time, none, unreadable). cli fills it today from what exists: mode from the
launch record (a readable record with no mode is `interactive`), the wait
record from `workspace.ReadHold`, and last person activity always unreadable.
When the parallel work lands its records, only cli's implementation changes.
What the observer needs from that work is the contract in Solution
Architecture.

#### Alternatives Considered

**The observer deriving person activity from the transcript itself.**
Duplicates the parallel work and can't reliably see dialog answers.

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
session's permission prompt. Every wake from any caller first writes an entry
to a per-session wake file in the launch store and pins the woken turn's prompt
id after confirming it, so shirabe's guard can refuse a question in that turn
and niwa's last-person-activity fact can leave it out.

Until the parallel work supplies last person activity, every decision is
`cant-tell` with `activity-unreadable`, so the observer records the rest of
its reasoning and acts on nothing, which is also the record-only behavior the
plan ships first. Acting needs three things on a host: the parallel facts, the
host's record passing the accuracy check and a person arming it, and, by the
documentation's instruction, shirabe's guard reading the wake record.

## Solution Architecture

### Overview

```
pass (internal/observe)                         actor goroutine
  classify -> standing on a dialog?               Config.Unstick (cli)
  Config.Facts (cli) + unstick store + armed  ->    retaskCore, kind observe
  decision table -> decision line                    PreStop: re-read facts
  act? enqueue -------------------------------->     PreDeliver: re-read facts
  drain outcomes <------------------------------     step 8: wake entry, Deliver
                                                     step 9: verify, pin prompt id
```

### Components

- **`internal/observe/decide.go`**: the decision table as a pure function over
  the class, `SessionFacts`, the session's state and the clock, returning the
  decision and reason word. The decision and reason words are constants listed
  in one table that a test holds against `docs/guides/session-watcher.md`.
- **`internal/observe/unstick_store.go`**: reads and writes
  `~/.niwa/observer/unstick/<sid>.json`; keeps `first_seen` per dialog
  (restarted when the class changes), the attempt count and its reset rules,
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
- **`internal/workspace/wake.go`**: the wake file's schema, strict reader,
  locked writer, pruning and removal; `internal/cli/retask.go` writes in step
  8 and pins in step 9 for every caller kind; dispatch writes the empty file
  and sets `NIWA_WAKE_DIR`; reap removes the file next to the hold.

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

type UnstickRequest struct { Class Class; Finish bool } // Finish = pending wake
type UnstickResult  struct { State string; Stopped bool } // retask's state word
```

The parallel work's side of the facts contract: a per-session last person
activity time that counts turns a person started after the opening task and a
person's answers to dialogs, excludes every turn the wake record matches
(exact prompt id), and reports unreadable rather than guessing; a mode that
reads `interactive` when the launch record has none; and a wait record that
replaces or wraps the hold without changing what `held` means here.

The wake file contract (`niwa.wake/v1`, `NIWA_WAKE_DIR`, the two matching
rules and the window) is documented in a new section of
`docs/guides/session-watcher.md` and is versioned by its schema string.

### Data Flow

1. A pass classes session S as `permission prompt` for the first time; the
   store records `first_seen`. The decision line reads `leave`, `too-soon`.
2. Ten minutes on, with S in auto mode, no hold, no person activity in 30
   minutes and fewer than 3 attempts, the table gives `act`. Unarmed, the line
   reads `would-act`. Armed, S is enqueued and the line reads `act` with the
   outcome filled when the actor reports.
3. The actor's `Unstick` re-reads the facts in `PreStop`; retask stops S,
   re-reads pending calls, re-reads the facts in `PreDeliver`, writes the wake
   entry, delivers the wake, verifies S running under its own id, and pins the
   prompt id.
4. The next pass drains the outcome: `delivered` increments the attempt
   count; anything else is a `cant-tell` line with retask's state word, and a
   stopped S gets a pending wake that later passes finish after re-checking
   mode, hold and person activity and that S is still stopped on the same
   turn.

## Implementation Approach

One pull request, in this order, so every commit before the acting step
leaves a build that records and never acts.

### Phase 1: Decision record (record-only)

The decision table with its `canAct` input (always false in this phase), the
state store, `Config.Facts` with cli's current implementation, the `decision`
line kind, and the full reason-word list, including the words later phases
first produce (`no-wake-record`, `outcome-lost`, `wake-stale`, `daily-limit`,
`host-limit`, `disarmed`), in `docs/guides/session-watcher.md` with its test.
`Config.Unstick` stays nil. Every decision is visible on the record; nothing
acts.

### Phase 2: The wake record

`internal/workspace/wake.go`, the step 8 write and step 9 pin in
`retaskCore` for every caller, the empty file and `NIWA_WAKE_DIR` at
dispatch, removal at reap, and the contract section in the guide. This changes
`niwa retask` and `niwa watch` wakes too, and ships before any observer act.

### Phase 3: The gate (record-only)

`niwa observe arm` (with `--guard-reads-wake-record`) and `disarm`, the armed
marker's strict reader, the daily re-check and automatic disarm, the two rate
limits, and the gate's documentation, which points at the contract section
from Phase 2 and names the shirabe dependency. `canAct` still can't be true:
no acting function exists.

### Phase 4: The observer caller in retask

`retaskCallerObserve` in the deliverer's `Accepts`, the shared host-mode
helper, the `PreStop` and `PreDeliver` hooks, the fixed message constant, and
`AdmitHeldPrompt` with its allow-list, with retask tests for each refusal
path. No observer code calls it yet.

### Phase 5: Acting

The actor goroutine, `Config.Unstick` from cli, `in_flight` and pending wakes
with their restart handling, and acting only on armed hosts for sessions
whose launch record carries `NIWA_WAKE_DIR` (a session without it gets
`cant-tell`, `no-wake-record`, checked with the unreadable facts). The import
guard gains a test that the only path to retask is the `Unstick` value.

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

**The wake file is a trust boundary.** A worker that could write it could add
entries (making the guard refuse more, which is safe) or delete or corrupt it
(readers refuse, also safe). But a worker that could write a valid file with
an entry removed would make niwa's woken turn look typed, so the guard would
allow a question and niwa would count the turn as person activity. The only
protection against that is the worker's sandbox denying writes to the
workspace root's launch store, which already protects the hold. File modes
don't help against the same user. This residual risk is accepted and
escalated: the design relies on the sandbox for the wake file exactly as niwa
does today for holds and launch records, and the ephemeral-instance guide's
deny list already covers the root's `.niwa-launch/`. The file holds session
ids, times and prompt ids, never message text or credentials.

**Unattended spend.** A worker that stalls, ends a turn cleanly and stalls
again would reset its count each cycle. The per-session limit of 6 wakes in
24 hours and the host limit of 12 acts an hour cap the stops, wakes and model
turns the observer can cause, whatever the resets. An `unpinned` wake never
resets the count, so a failed pin can't lift the cap either.

**A person at the dialog.** The observer can't see someone looking at a
dialog they haven't answered yet; only person activity the parallel work
reports holds it back. The 10-minute dialog window and 30-minute person
window narrow this, and the hold remains the way a person keeps a question
for themselves.

**The gate's integrity.** The armed marker is parsed, not stat'ed; a marker
lacking the guard acknowledgement is unarmed. The accuracy condition is
re-checked daily and acting turns itself off when it stops holding. The
record and marker live under `~/.niwa/observer/` with private modes, in the
same place the observer already writes and the same deny list covers.

**Acting before shirabe's guard reads the wake record** is the largest
remaining risk: a woken worker could open a question and the guard would let
it through as a typed turn. `niwa observe arm` refuses without
`--guard-reads-wake-record`, so arming is an explicit statement about the
guard, not a missed line of documentation.

**Not applicable.** Nothing is downloaded or run beyond the existing
`claude --bg --resume` wake, and no new dependency is added. The shirabe
change is a consumer of a file niwa writes; it reads niwa's file and trusts
nothing in it beyond ids and times, so it adds no path for niwa to run
shirabe code or the reverse.

`AdmitHeldPrompt` narrows a refusal: only the observer sets it, only for a
permission prompt, only when every pending call names a tool on the
allow-list, and an unreadable hold still refuses.

## Consequences

### Positive

- Auto workers stuck on a dialog nobody answers get moving again without a
  person, through the one path niwa already trusts to stop and wake.
- The record shows every decision and its reason on every host, armed or not,
  which is the evidence for tuning the windows and the attempt limit.
- `niwa retask` and `niwa watch` wakes stop passing for a person's turn as
  soon as shirabe reads the wake record.

### Negative

- The observer gains a path to act, so the "acts on none" statement in its
  package doc and guide becomes "acts only through the function cli supplies,
  only on armed hosts".
- Every wake writes and pins a record, adding up to 3 seconds to every retask
  and a file per session to the launch store.
- Until the parallel work supplies last person activity, nothing acts, and
  until shirabe's guard reads the wake record, a woken worker can still open a
  question.
- A held session's unrelated question dialog stays standing, since the hold
  doesn't say which question it's for.

### Mitigations

- The import guard keeps proving the observer starts no process and signals
  nothing; a new test proves `Config.Unstick` is the only route to retask.
- The pin waits at most 3 seconds and never fails a delivered wake.
- `niwa observe arm` refuses without `--guard-reads-wake-record`, so a host
  isn't armed before the guard change ships without someone saying it has.
- The per-session and host limits cap what a stalling worker can cost.

### Dependency on shirabe

niwa's side is self-contained: niwa writes the wake file, sets
`NIWA_WAKE_DIR`, and documents how a reader tells its wakes apart. The change
that makes the question guard use it is separate shirabe work: the guard (and
`question render` and `answer`, which share its rule) must, when
`NIWA_WAKE_DIR` is set, read the session's wake file, treat a turn the guard
rule above matches as a turn nobody typed for both the question it guards and
its "typed recently" window, and refuse when the file is missing or malformed.
That change ships in shirabe, is routed separately, and is not part of this
design's pull request.
