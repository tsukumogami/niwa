---
schema: design/v1
status: Draft
problem: |
  The observer (`internal/observe`) classes a dispatched session standing on a
  permission prompt or question dialog but is built to act on nothing: its
  package may not import `internal/cli` or `internal/workspace`, and it can't
  start processes. Acting needs the dispatch mode, the hold, person activity,
  kept per-dialog state and retask's stop-and-wake core, all of which live
  outside it, plus a way to keep niwa's own wake from reading as a typed turn
  to shirabe's question guard.
upstream: docs/prds/PRD-session-unstick-dialog.md
---

# DESIGN: session-unstick-dialog

## Status

Draft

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

Delegated to /decision.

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
pins its prompt id; with none it marks the entry `unpinned`, and the observer
may pin it on a later pass while the window is open. Dispatch writes an empty
file (`wakes: []`) for every session it starts, so a missing file means
"refuse", never "never woken".

The location reaches readers through `NIWA_WAKE_DIR`, set in the dispatch
settings env and launch env exactly as `NIWA_DISPATCH_MODE` is, recorded in
the launch record, and set again on every wake's process environment from the
record. Variable unset means the contract doesn't apply to that session.
Variable set and the file missing, unreadable, over 64 KiB or of the wrong
schema means a reader refuses.

The two readers apply opposite safe directions. The guard treats a turn as
niwa's, and refuses a question in it, if its prompt id matches an entry or its
turn-start time falls in any entry's window `[sent_at - 2s, sent_at + 27s]`
(20 seconds of verify, 3 of pinning, 2 of slack each side), pinned or not.
Last person activity counts a turn as niwa's only on an exact prompt-id match;
a turn inside the window of a not-yet-pinned entry is unreadable; once that
window closes without a pin, the turn counts as a person's. The file keeps at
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
drains into the state store and a decision line. The only acting code is the
function value `internal/cli/observe.go` puts in `Config.Unstick`; `observe`
imports nothing new. With `Unstick` nil, as in every record-only build and in
the observer's own tests, no actor starts and `act` is never reachable.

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

- The set of question tools is the one the observer's question-dialog class
  already recognizes.

#### Chosen: a third caller kind with the CLI's checks and a narrow hold admission

`retaskCallerObserve` joins `Accepts`, runs `checkOptionsAndPolicy` and
`checkAfterWake` like the CLI (so a woken session can never carry other
options), and names the lock holder `observe`. The host-mode step of
`resolveWorkerTarget` moves into a helper both paths call. The fixed message
from the PRD is a constant checked once by `checkRetaskPrompt` in a test. A new
caller field, `AdmitHeldPrompt`, set only by the observer for a permission
prompt, lets a readable hold pass both hold checks when every pending call
read before the stop, and again after it, is a non-question tool. An
unreadable hold, or any question tool among the pending calls, still refuses
`held-for-person`. The CLI and watch never set it, so the refusal is
unchanged for them.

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
`last_attempt`, `pending_wake`, `updated`), written with private modes and
atomic rename. An unreadable file is the unreadable-fact path; a missing one
means no history. Files go when the session's marker or instance does, and
with the record's 30-day bound.

The gate is `~/.niwa/observer/armed` (schema `niwa.observe.armed/v1`:
`armed_at` and the summary it passed), written by `niwa observe arm`, which
runs `observe.ReadSummary` once and refuses with each failing condition named,
and removed by `niwa observe disarm`. Every pass stats it, so either command
takes effect on the next pass and survives restarts.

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
  act? enqueue -------------------------------->     PreWake: re-read facts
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
  channel; started only when `Config.Unstick` is set.
- **`internal/observe/record.go`**: the `decision` line kind
  `{t, kind: "decision", session, class, decision, reason, attempts, outcome}`.
- **`internal/cli/observe.go`**: fills `Config.Facts` and `Config.Unstick`,
  and adds `niwa observe arm` and `niwa observe disarm`.
- **`internal/cli/observe_unstick.go`**: the `Unstick` implementation: builds
  the worker view, resolves host mode through the shared helper, and calls
  `retaskCore` with kind `observe`, the fixed message, `AdmitHeldPrompt` for a
  permission prompt, and `PreStop`/`PreWake` hooks that re-read the facts and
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
    LastActivity Fact[time.Time] // zero with OK = none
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
   re-reads pending calls, re-reads the facts in `PreWake`, writes the wake
   entry, delivers the wake, verifies S running under its own id, and pins the
   prompt id.
4. The next pass drains the outcome: `delivered` increments the attempt
   count; anything else is a `cant-tell` line with retask's state word, and a
   stopped S gets a pending wake that later passes finish after re-checking
   mode, hold and person activity.

## Implementation Approach

One pull request, in this order, so every commit before the acting step
leaves a build that records and never acts.

### Phase 1: Decision record (record-only)

The decision table, the state store, `Config.Facts` with cli's current
implementation, the `decision` line kind, and the reason-word list in
`docs/guides/session-watcher.md` with its test. `Config.Unstick` stays nil.
Every decision is visible on the record; nothing acts.

### Phase 2: The gate (record-only)

`niwa observe arm` and `disarm`, the armed marker, `would-act` versus `act`
in the table, and the gate's documentation including the shirabe guard
dependency. Still no acting function.

### Phase 3: The wake record

`internal/workspace/wake.go`, the step 8 write and step 9 pin in
`retaskCore` for every caller, the empty file and `NIWA_WAKE_DIR` at
dispatch, removal at reap, and the contract section in the guide. This changes
`niwa retask` and `niwa watch` wakes too, and ships before any observer act.

### Phase 4: The observer caller in retask

`retaskCallerObserve`, the shared host-mode helper, the fixed message
constant, and `AdmitHeldPrompt`, with retask tests for each refusal path. No
observer code calls it yet.

### Phase 5: Acting

The actor goroutine, `Config.Unstick` from cli, the `PreStop`/`PreWake`
re-reads, pending wakes, and acting only on armed hosts for sessions whose
launch record carries `NIWA_WAKE_DIR` (a session dispatched before the wake
record existed gets `cant-tell` with the added reason word `no-wake-record`,
checked with the unreadable facts). The import guard gains a test that the
only path to retask is the `Unstick` value.

## Security Considerations

The feature stops and wakes sessions without a person asking, so the risks are
acting on the wrong session, approving or answering something, starting a
session with different options, and a worker forging the record that tells
niwa's turns from a person's.

Acting on the wrong session is bounded by the gate and the table: nothing
acts until a person arms the host against a record that passed the accuracy
check, every unreadable fact lands on `cant-tell`, and the facts are read
again just before the stop and between the stop and the wake. Retask's own
checks (the instance lock, the job entry, the stray-session and busy checks,
the saved options and host policy) still run, since the observer is a caller
of the same core with the CLI's checks.

Nothing is approved or answered: retask declines every open call and the
observer passes no approval to the runner. A woken session keeps its options
because the wake carries no flags and the drift check after the wake stops a
session that came back different. A copy the runner starts is removed.

The wake file is a trust boundary. A worker that could write it could mark
its own turns as niwa's (making the guard refuse more, which is safe) or
delete it (making readers refuse, also safe), but it couldn't make a turn
count as a person's, because readers refuse on a missing or malformed file. It
lives in the workspace root's launch store, which a worker's sandbox doesn't
let it write; file modes don't protect it against the same user, so the
protection is the sandbox's, as it already is for the hold. The file holds
session ids, times and prompt ids, never message text or credentials. The
state store and armed marker live under `~/.niwa/observer/` with the record's
private modes.

`AdmitHeldPrompt` narrows a refusal: only the observer sets it, only for a
permission prompt, only when every pending call is a non-question tool, and an
unreadable hold still refuses. The fixed message is a constant; no
session-written text reaches the wake prompt.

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
- The gate's documentation tells a person not to arm a host before the guard
  change ships.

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
