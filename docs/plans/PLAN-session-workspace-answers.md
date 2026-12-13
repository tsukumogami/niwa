---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-workspace-answers.md
milestone: "Session Workspace Answers"
step_count: 7
---

# PLAN: Session Workspace Answers

## Status

Active

## Scope Summary

A workspace can point niwa's three questions about a session stuck on a
dialog (`mode`, `leave-standing` and `reason-gone`) at its own commands,
declared under `[session.answers.*]` in `.niwa/workspace.toml`. An answer gate
runs after `observe.Decide`, only when the decision would get a session
moving, and again in retask's PreStop and PreDeliver hooks after the
authority check. A command can only turn an act into a leave; a run that
fails, times out or answers `undecided` reads as `leave`, and an answer or
configuration that can't be read reads as `cant-tell`. The contract also
fixes the shape of a fourth question, `question-owner`, for the orphan
decision return and the due-question wake; no step here builds it, since its
first caller does. With nothing configured, niwa decides exactly as
it does today and starts no process. All of it lands in one pull request.

## Decomposition Strategy

Walking skeleton. Step 1 opens the whole path once: a `leave_standing` table
in the workspace file, the runner shared with `before_remove`, the gate after
`Decide`, and the decision line, run on a fixture workspace with one session
stuck on a question dialog and a `printf` script that answers `leave`. Each
later step adds one behaviour on that path: the failure words and the
no-configuration baseline, the kept reason and its release, the `mode`
question, the act-path re-reads, the pass budget, and the written contract
with its example command and functional scenarios.

## Steps

### Step 1: a leave_standing command that answers leave holds a stuck session

**Goal**: Open the whole answer path once, end to end. A `[session.answers.leave_standing]` table in `.niwa/workspace.toml` names a command. The before_remove gate's runner is pulled out of `removalGate.exec` into a shared `runWorkspaceCommand` (`/bin/sh -c` from the workspace root, fixed `PATH` and `HOME`, its own process group, a 64 KiB stdout cap, the request on stdin), and the before_remove gate moves onto it with no change in behavior. The watcher calls an answer gate through `Config.Answers` after `observe.Decide`, and only when the result is `act` or `would-act` with reason `nobody-there`. The gate sends a `niwa.session.question/v1` request and reads a `niwa.session.answer/v1` answer. A `leave` turns the pass's decision into `leave` with reason `workspace-held`, and the decision line gains `question`, `command` and `detail`. A test seam counts command starts. The fixture is a workspace with one dispatched session stuck on a question dialog that nobody is there to answer, plus a shell script that uses only `printf` to answer `leave` with a fixed reason. Mode, reason-gone, the act-path re-check, the pass budget and the failure words come in later steps.

**Acceptance Criteria**:
- [ ] On the fixture, one observer pass writes a decision line for the session with `decision` `leave`, `reason` `workspace-held`, `question` `leave-standing`, `command` set to the script as configured, and `detail` quoting the reason the script printed.
- [ ] The script gets one JSON request on stdin with `schema` `niwa.session.question/v1`, `question` `leave-standing`, the session's `session_id`, `dialog.kind` `question` and `dialog.call_id` set to the open call's id. Its environment holds only `PATH`, `HOME`, the names listed in `env`, `NIWA_ANSWER_CONTRACT=1`, `NIWA_QUESTION`, `NIWA_SESSION_ID` and `NIWA_DISPATCH_ID`.
- [ ] On the same fixture with no `[session.answers]` table, the pass writes the same decision line as before this step (`would-act`, reason `nobody-there`, no `question`, `command` or `detail` fields), and no process starts.
- [ ] When the script answers `go`, the decision stays `would-act` with reason `nobody-there`, gains no `question` or `command` field, and lists `leave-standing=go` in its `answers` field.
- [ ] Every existing before_remove test passes unchanged: a non-zero exit still spares the instance with its scrubbed reason, and exit 0 still removes it.

**Check**: Run `go test ./internal/cli -run TestAnswerGateLeaveStandingPass -v`. It builds the fixture workspace in a temp dir, writes the `printf` script under the workspace's `.niwa/`, runs one real observer pass with the real script, and reads the decision line back from the observer's log. Look for `decision` `leave`, `reason` `workspace-held`, `question` `leave-standing`, `command` naming the script, and `detail` quoting its reason. Then run `go test ./internal/cli -run RemovalGate` and see every test pass without edits to `removal_gate_test.go`. Neither command touches the network.

**Dependencies**: None

**Files**: `internal/cli/workspace_command.go`, `internal/cli/removal_gate.go`, `internal/cli/answers.go`, `internal/cli/answers_test.go`, `internal/cli/observe.go`, `internal/config/session.go`, `internal/vault/resolve/deepcopy.go`, `internal/observe/watcher.go` (`readPending` returns the dialog's call id), `internal/observe/unstick_store.go`, `internal/observe/decide.go`, `internal/observe/record.go`

### Step 2: anything a command can't settle reads as leave, and no configuration changes nothing

**Goal**: Every way an answering command can fail to settle a question leaves the session standing with its own reason word on the decision line, with the decision the design's word table gives it (`cant-tell` for `answer-unreadable` and `answers-config-unreadable`, `leave` for the rest), a workspace with no `[session.answers]` table decides exactly as it does today and starts no process, and a bad time limit is refused when the configuration loads. A non-zero exit or a program that can't start reads `answer-failed`. A run past its time limit reads `answer-timeout`, and its whole process group is killed. Output that isn't one JSON object, runs over 64 KiB, carries an unknown answer word, or has a missing or mismatched `session_id`, `call_id` or `question` echo reads `answer-unreadable`. An `undecided` answer reads `answer-undecided`. A `workspace.toml` that doesn't parse reads `answers-config-unreadable` for every session in that workspace.

**Acceptance Criteria**:

- [ ] A `leave_standing` command that exits 1, or names a program that doesn't exist, leaves the session on `leave` with reason `answer-failed`, and the decision line names the question and the command. No attempt is counted.
- [ ] A command that sleeps past a 1 s limit leaves the session with `answer-timeout`, returns within about a second of that limit, and leaves no process behind, including a child it forked.
- [ ] Garbage output, output over 64 KiB, an answer word outside the question's set, and an answer that echoes another session's id, another call's id or another question each read `answer-unreadable` with the decision `cant-tell`. An answer carrying an extra unknown field is still accepted.
- [ ] A command that answers `undecided` leaves the session with `answer-undecided`.
- [ ] A `workspace.toml` that fails to parse gives every session in that workspace `cant-tell` with `answers-config-unreadable`, and no command starts.
- [ ] With no `[session.answers]` table, every decision matches the decision niwa gives today for the same snapshot, and the command-start counter reads zero.
- [ ] A table with no `timeout` runs its command under a 5 s limit, and a table with an unknown key is refused at load, naming the key.
- [ ] A `leave` answer with a missing or empty `reason` reads `answer-unreadable`, `cant-tell`.
- [ ] The guide's rendered reason table gives `workspace-held`, `answer-failed`, `answer-timeout` and `answer-undecided` the decision `leave`, and `answer-unreadable` and `answers-config-unreadable` the decision `cant-tell`.
- [ ] `timeout = "20s"` loads. `"0s"`, `"-1s"` and `"21s"` are each refused at load with an error that names `session.answers.leave_standing.timeout`.

**Check**: Run `go test ./internal/cli/ -run TestAnswerGateFailureWords -v` and `go test ./internal/config/ -run TestSessionAnswersTimeout -v`. The first is a table-driven test over local fixture scripts written to a temp dir: exit 1, sleep 5 past a 1 s limit (forking a sleeping child), garbage on stdout, 65 KiB of stdout, an unknown word, a wrong `session_id`/`call_id`/`question` echo, `undecided`, a missing program path, an unparseable `workspace.toml`, and a workspace with no answers table. Each row should pass with its reason word and decision: `answer-failed`, `answer-timeout` and `answer-undecided` with `leave`, `answer-unreadable` and `answers-config-unreadable` with `cant-tell`. The timeout row should also find no surviving child pid, and the no-config row should report a start counter of 0 and the same decision as the no-gate baseline. The config test should pass with 20s accepted and 0s, -1s and 21s rejected, each error string containing the key name. Nothing touches the network.

**Dependencies**: Step 1

**Files**: `internal/cli/answers.go`, `internal/cli/answers_test.go`, `internal/cli/workspace_command.go`, `internal/config/session.go`, `internal/config/session_test.go`, `internal/vault/resolve/deepcopy.go`, `internal/observe/decide.go`

### Step 3: a leave is kept per dialog call and released when its reason has gone
A leave's reason survives later passes and a restart for the same call, and reason_gone answering gone (or leave_standing answering go when reason_gone is unset) releases it; removing both commands from the configuration drops a kept hold on the next pass.

### Step 4: a mode command answering interactive holds the session
With a mode command, interactive holds the session with workspace-held and auto lets the other questions run.

### Step 5: retask refuses an act a command now says to leave
PreStop and PreDeliver re-ask the questions after the authority check, and a leave refuses the act with its reason word on the decision line.

### Step 6: answer commands stay inside a 30 s pass budget
A pass spends at most 30 s on answer commands, a run that cannot fit reads answer-timeout with pass budget spent, and that ask is asked first next pass, in skip order. The skip-first list holds asks of any question, so when a caller later adds question-owner asks, a pass asks the skipped list, then its new dialog questions, then its new owner asks.

### Step 7: the written contract's example command works against the gate
The session-watcher guide carries the contract and a copyable example command that a test runs against the gate, with functional scenarios for leave, the failures and reason-gone.

## Implementation Sequence

The steps run in order in one branch. Steps 3, 4 and 6 each need only step 2
and can be built in any order after it; step 5 needs step 3's kept reason, and
step 7 closes the plan once the act path exists.
