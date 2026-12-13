---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-orphan-decision-return.md
milestone: "orphan-decision-return"
step_count: 7
---

# PLAN: orphan-decision-return

## Status

Active

## Scope Summary

The observer tells an idle dispatched worker, once per koto question, that the decision is its own again when its parent session is gone for good and koto reads no owner above it. Workers whose parent is still there, or whose question has an owner, are told nothing, and niwa never decides the question. This is not a general wake for idle sessions.

## Decomposition Strategy

Walking skeleton. Step 1 runs one observer pass from a gone parent's job entry through the lineage read, the idle decision, a stubbed owner answer and the existing observe act to a delivered message and a told record. Each later step adds one behaviour on that path: the leave-alone branches for a parent that is not gone for good, the owner answers, the act's re-reads, its limits and gates, the real `question-owner` question on the workspace-answers runner (which needs tsukumogami/niwa#783 merged), and the guide. Every step that adds reason words keeps the guide's rendered reason table current, each word with the decision the design's word table gives it.

## Steps

### Step 1: A worker whose parent is gone gets the orphan message once

**Goal**: One observer pass crosses the three-state job read (`jobstate.ReadPresence`), `parentFacts` in `internal/cli`, `observe.DecideOrphan`, a stub `AskOwner` answering `orphaned` with one identity, and the observe act with Kind `orphan-return`. It runs on a fake jobs directory where the parent's job entry is absent, a lineage entry whose parent link has source `observed`, and an injected clock. The skeleton is thin on purpose: it covers only the path where the worker is idle, the parent is gone for good, the wait has passed and the owner answer is `orphaned`. Later steps fill in the other reason words, the limits and the real owner question.

**Acceptance Criteria**:

- [ ] On the first pass, the worker's line in the observer log carries no act: the parent's absence is recorded as `parent_gone_since` in the unstick state, and the decision line reads `parent-gone-waiting`; the worker is not resumed.
- [ ] On a second pass 10 minutes later on the injected clock, the worker is resumed exactly once with the text of `observeOrphanPrompt`, and the decision line reads reason `orphaned` with the parent's session id and the stub's identity.
- [ ] After that delivered wake, the identity appears in the `told` record of the worker's unstick state on disk with an `orphan-return` kind entry (`identity -> {kind -> at}`), and the decision line lists it under the key `identities`.
- [ ] When the worker's marker is then removed (as a reap removes it), the next pass deletes the worker's unstick state, `told` included, so no unstick file for that session is left on disk.
- [ ] On a third pass, the decision line reads `already-told` and no resume is issued (the stub resume recorder still holds one call).
- [ ] The resumed text holds the five statements in order (the session the question went to is gone with no session above to own it; the decision is the worker's again; read the question back where it was raised; decide it within your own authority or record it as open to a person and ask; nothing was answered, approved or withdrawn for you), differs from `observeUnstickPrompt`, and carries none of the stub's question text.
- [ ] The resume goes through the existing observe act: the ledger gains one entry with caller kind `observe`, and no other delivery path is called.
- [ ] After the first pass the stub `AskOwner` has recorded zero calls.
- [ ] `go test ./internal/observe -run TestGuideTablesMatchTheCode` passes with `parent-gone-waiting`, `orphaned` and `already-told` in the session-watcher guide's rendered reason table.
- [ ] `jobstate.ReadPresence` returns absent for the fake jobs directory with no entry, and `parentFacts` returns the parent's session id with source `observed` and the matching presence.

**Check**: `go test ./internal/cli -run OrphanReturn` runs the three passes end to end and passes, and `go test ./internal/observe -run TestGuideTablesMatchTheCode` passes. Look for: the second pass's resume carrying `observeOrphanPrompt`, `told` holding the stub identity, a decision line with reason `orphaned`, and a third-pass line with reason `already-told` and no further resume.

**Dependencies**: None

**Files**: `internal/jobstate/jobstate.go`, `internal/cli/` (new `parentFacts`, watcher wiring, observe act with `observeOrphanPrompt`, new `orphan_return_test.go`), `internal/observe/decide.go` (`DecideOrphan`), `internal/observe/watcher.go` (`ParentFacts` and `AskOwner` configuration, call from `Watcher.decide`), `internal/observe/unstick_store.go` (`parent_session`, `parent_gone_since`, `told` keyed by identity then kind, `PendingWake.Kind` and `Identities`), `internal/observe/actor.go` (`UnstickRequest.Kind` and `Identities`), `internal/observe/record.go` (`DecisionLine.Identities` as `identities`), `internal/observe/reasons.go`, `docs/guides/session-watcher.md` (rendered reason table)

### Step 2: A worker whose parent isn't gone for good is left alone with the reason on its line

**Goal**: The decision reads `parent-unknown` for a non-`observed` link, `parent-live` for a present entry, `parent-cant-tell` for an unreadable directory or a doubtful entry, and `parent-gone-waiting` inside the 10-minute wait; `parent_gone_since` survives an observer restart and clears when the entry reappears.

Step 1 wired one path: a gone parent leads to a delivered message. This step covers every other answer to "is the parent gone?" so that the observer never acts on a parent that is merely stopped, deleted too recently to trust, or unreadable. Three pieces make that work. `jobstate.ReadPresence(jobsDir, sessionID)` gives a three-state read, where `absent` is returned only after a successful directory read finds no directory named by the full id or by a prefix of it, and an empty `jobsDir`, an unreadable directory, an undecodable `state.json` or an entry naming another session all return `unknown`. `parentFacts` in `internal/cli` returns the parent's session id only when the lineage link's source is `observed`. `DecideOrphan` in `internal/observe` records the first `absent` reading in `parent_gone_since` and treats an `absent` reading at least 10 minutes later as gone for good. A `present` reading clears the field, and an `unknown` reading leaves it unchanged. In every case short of gone for good, the decision is `leave-alone` and no owner ask runs.

**Acceptance Criteria**:

- [ ] `ReadPresence` returns `PresenceAbsent` for a readable jobs directory with no entry, `PresencePresent` for an entry found under the full id and for one found under a prefix, and `PresenceUnknown` for an empty `jobsDir`, an unreadable directory, an entry whose `state.json` doesn't decode, and an entry that names another session.
- [ ] `parentFacts` returns an empty `SessionID` for a `ParentSession` link whose source isn't `observed` (and for a missing lineage entry), and `DecideOrphan` turns that into a `leave-alone` decision with reason `parent-unknown`.
- [ ] `DecideOrphan` returns `leave-alone` with reason `parent-live` for a `present` entry and with reason `parent-cant-tell` for an `unknown` read, and in both cases the stored `parent_gone_since` is unchanged by `unknown` and cleared by `present`.
- [ ] With `parent_gone_since` set, `DecideOrphan` returns `parent-gone-waiting` at 9:59 after the first `absent` reading and moves past the wait (to `ask-owner`) at 10:00, and the first `absent` reading itself writes `parent_gone_since` as the current time.
- [ ] After a simulated observer restart (state reloaded from disk through the unstick store), `parent_gone_since` still holds its original time and the wait is measured from it; when the entry reappears, the stored `parent_gone_since` is empty on disk.
- [ ] For each of `parent-unknown`, `parent-live`, `parent-cant-tell` and `parent-gone-waiting`, the watcher decision line carries that reason word, and the `AskOwner` stub records zero calls.
- [ ] `go test ./internal/observe -run TestGuideTablesMatchTheCode` passes with `parent-unknown`, `parent-live` and `parent-cant-tell` in the guide's rendered reason table.

**Check**: `go test ./internal/jobstate ./internal/observe -run 'Presence|DecideOrphan'` passes, with cases for each read result and for the 9:59 and 10:00 boundaries. Then run the `internal/cli` test from Step 1 with a present parent and look for a `parent-live` line with no owner ask and no wake.

**Dependencies**: Step 1

**Files**: `internal/jobstate/jobstate.go`, `internal/jobstate/jobstate_test.go`, `internal/observe/decide.go`, `internal/observe/decide_test.go`, `internal/observe/unstick_store.go`, `internal/observe/reasons.go`, `internal/observe/watcher.go`, `internal/observe/watcher_decision_test.go`, `internal/cli` (`parentFacts` and its test), `docs/guides/session-watcher.md` (rendered reason table)

### Step 3: A worker whose question has an owner, or no open question, is left alone

`owned`, `none`, `undecided` and each contract failure end at their reason words, and an unconfigured command reads `question-owner-unconfigured`. An owner ask the pass budget leaves unasked reads `answer-timeout` with the detail `pass budget spent` and is asked first next pass. An answer carrying an `open` list parses as its answer word and changes nothing here; an ask with empty parent facts and a zero gone time takes no orphan decision.

### Step 4: The act refuses when anything changed before the stop or the send

`RecheckOrphan` in PreStop, PreDeliver and `finishPending` refuses with `not-idle`, `parent-live`, `owner-live`, `no-open-question`, `parent-cant-tell` or a contract word, writes nothing to `told`, keeps a `PendingWake` of kind `orphan-return` after a PreDeliver refusal (delivered, dropped or kept by `finishPending` as the design says), and a full `told` reads `told-full`, counting identities whatever kinds they hold, with an identity that holds only a `due-wake` entry still eligible. Build note: the cap is checked at the decision, but another kind's entries (a `due-wake` act's) can land in `told` between that check and a delivered wake's write. The `orphan-return` write re-checks the cap under the session's lock at write time: when the identities it adds would take `told` past 64 identities, it writes none of them and the drained line records `told-full` rather than overfilling; that line keeps the decision `act` and the outcome `delivered`, since the message did go, and the attempt counts as any delivered wake's does. The message has already gone, so those identities stay untold and a later `orphaned` answer naming them reads `told-full` again while the record is full. A worker owed the message that no longer classes as stopped is dropped by `finishPending`'s existing staleness rule with `wake-stale` before any re-read or ask; `not-idle` comes only from a first act's hooks, and in a finishing act `pendingWakeStale` is the class check.

### Step 5: The act's limits and gates hold for orphan returns

`mode-not-auto`, then the attempt, daily and host limits and the person window, each reading its own word on an armed and an unarmed host alike, then the armed gate last: `would-act` on an unarmed host with no authority check asked. On an armed host, the `observe-orphan-return` authority check when the act starts and in PreStop and PreDeliver, with its refusals, and `disarmed` when acting is turned off mid-act.

### Step 6: The owner is read through the workspace-answers runner

`question-owner` on the tsukumogami/niwa#783 runner with a stub koto command: the request's `owner` object (`parent_session_id`, `parent_gone_since`, optional `open`), the answer's `open` echo, its caps, and dialog questions asked ahead of it within the pass budget.

### Step 7: The guide explains the orphan branch and how to configure it

The session-watcher guide's prose on the orphan branch, the `question-owner` question and a reference command once koto has its reads (each earlier step already kept the reason table rendered).

## Implementation Sequence

Step 1 comes first. Steps 2, 3, 4 and 5 each build only on step 1. Step 6 follows step 3 and waits for tsukumogami/niwa#783. Step 7 comes last. This walking-skeleton order replaces the phase order in the design's Implementation Approach.
