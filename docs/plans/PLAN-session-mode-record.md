---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-mode-record.md
milestone: "Session mode record"
step_count: 7
---

# PLAN: session-mode-record

## Status

Active

## Scope Summary

For every session started with `niwa dispatch`, niwa records the current mode
(interactive or auto), which a person can switch from outside and the agent
can switch to interactive only in a turn a person typed. It shows the
session's existing wait hold, and works out when a person last typed in the
session without ever counting niwa's own prompts. `niwa sessions <target>`
shows all three in one place, and the session list carries the mode and the
activity for every dispatched session.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the new `niwa mode set` command, the
session-state file in the launch store and the facts read `niwa sessions
<target>`, on one real dispatched session, so the store and the facts
document are proven before anything reads a transcript. Step 2 adds the
label-only transcript scan behind the facts' activity, and captures the
live labels the rest of the plan depends on. Later steps keep niwa's own
prompts out of activity, let the agent switch in a person's turn, add the
list members, carry the record through stop, resume, reap and destroy, and
keep long transcripts readable through a checkpoint.

## Steps

### Step 1: a person switches a dispatched session's mode from outside and niwa sessions <target> shows it

**Goal**: A person can run `niwa mode set <interactive|auto> --session <id>` against a real dispatched session and then read `niwa sessions <id> [--json]` to see the recorded mode, who set it and how, the session's wait, and an activity that reads unknown. This crosses the new `niwa mode set` command, the session-state file in the launch store, and the facts read, on one dispatched session.

**Acceptance Criteria**:

- [ ] Right after `niwa dispatch`, `niwa sessions <id> --json` prints a document with `"schema": "niwa.session.facts/v1"`, `mode.value` equal to the launch record's dispatch mode and `mode.set_by` equal to `dispatch`, and exits 0.
- [ ] `niwa mode set interactive --session <id>` exits 0 and prints a `niwa.mode/v1` document with `mode` `interactive`, `set_by` `person`, `via` `outside`, a `set_at` time and `changed` true. A following `niwa sessions <id> --json` shows `mode.set_by` `person` and `mode.via` `outside`; the plain `niwa sessions <id>` text shows the same mode, who set it and how.
- [ ] Repeating the same switch exits 0 and prints `changed` false, and the mode's `set_at` in `niwa sessions <id> --json` is the same as before the repeat. `niwa mode set auto --session <id>` afterwards prints `changed` true.
- [ ] The state file the switch created sits in the launch store with mode 0600 (`ls -l` shows `-rw-------`) in a directory with mode 0700, and nothing in the `niwa mode set` or `niwa sessions` output prints its contents.
- [ ] `niwa mode set interactive --session <id>` on a session that was not dispatched (for example a watch review session) is refused with reason `not-dispatched`, and `niwa mode set interactive --session no-such-id` is refused with reason `unknown-target`. Both exit non-zero and neither creates a state file.
- [ ] `niwa sessions <id> --json` for a session dispatched before any switch and with no state file shows `wait` as `null` or the hold's reason and `set_at` when the session holds, and `activity` as `{"state": "unknown", "reason": "no-transcript"}`. A session whose launch record carries no dispatch mode shows `mode.value` `interactive` with `set_by` `not-recorded` and a `reason`.
- [ ] After the state file is overwritten with invalid content, `niwa sessions <id> --json` still exits 0 and shows `"mode": {"unreadable": true}`, and `niwa sessions` (the listing) still prints every other row. The next `niwa mode set` succeeds, leaves the bad file beside the new one as `<id>.json.unreadable`, and the facts read shows the new mode.
- [ ] After a switch, the session's launch record and saved settings are byte-for-byte what they were before it (`cmp` against copies taken beforehand shows no difference), and `niwa resume <id>` and `niwa retask <id>` still accept the session rather than refusing it as changed.

**Check**: In a scratch workspace, run `niwa dispatch "say hi" --name mode-check --detach`, note the session id and copy the launch record and saved settings aside. Run `niwa sessions <id> --json` and see `set_by` `dispatch`. Run `niwa mode set interactive --session <id>` and see `changed` true, then `niwa sessions <id> --json` and see `set_by` `person`, `via` `outside` and `activity.reason` `no-transcript`. Run the same switch again and see `changed` false. Run `ls -l` on the state file and see `-rw-------`, and `cmp` the launch record and settings against the copies. Corrupt the state file, run `niwa sessions <id> --json` and `niwa sessions`, and see `unreadable` with exit 0 and the listing intact. Then run `niwa mode set interactive --session <id-of-a-review-session>` and see `not-dispatched`, and `niwa mode set auto --session nope` and see `unknown-target`. Add Go tests for the same flow under `internal/cli` and `internal/workspace`, and run `go test ./internal/...`.

**Dependencies**: None

**Files**: `internal/workspace/session_state.go`, `internal/cli/mode.go`, `internal/cli/session_facts.go`, `internal/cli/sessions_cmd.go`, `internal/clidoc`

### Step 2: niwa sessions <target> shows when a person last typed in the session

**Goal**: `niwa sessions <target>` and its `--json` form report when a person last typed in a dispatched Claude session, read from the transcript's origin labels alone, instead of the unknown/no-transcript stub Step 1 left. The step also captures, from live sessions, the labels Claude Code writes for a keep-alive self-wake and for Remote Control typing, and measures the delay between a wake and its transcript entry. If a self-wake cannot be told apart from typing, the step stops and raises the gap instead of shipping.

**Acceptance Criteria**:

- [ ] After a person types a prompt into a dispatched Claude session, `niwa sessions <id> --json` prints `activity.state` as `at` with `activity.at` equal to that turn's timestamp, and the text form shows the same time.
- [ ] A session whose transcript holds only the dispatch prompt (the opening turn) prints `activity.state` as `none`, and turns labelled as anything other than human (messages from other sessions, task notifications, the agent's own turns, sidechain turns) do not move it off `none`.
- [ ] A typed prompt containing a known marker string leaves that marker out of stdout, stderr and every file niwa writes during the read, in both text and `--json` output.
- [ ] A Codex session prints `activity` as `unknown` with reason `agent-unsupported`, and a session with no transcript file prints `unknown` with reason `no-transcript`.
- [ ] A transcript longer than 8 MiB whose last person turn lies outside the tail prints `unknown` with reason `beyond-read`, while one with a person turn inside the tail still prints `at`. No more than the last 8 MiB is read, and a partial first line of the tail is dropped without error.
- [ ] A line over 1 MiB is treated as unreadable and never counted as a person's turn. A transcript path that is a symlink, a FIFO or a directory is refused without blocking and prints `unknown`, never `none`.
- [ ] A human-labelled turn dated more than a minute after the time of the read is ignored, so a transcript with a forged far-future timestamp does not pin `activity.at` ahead.
- [ ] The fixtures captured from live sessions show the labels for a keep-alive self-wake and for Remote Control typing. A self-wake fixture reads as not a person's, Remote Control typing reads as a person's, and a recorded note gives the measured delay between a wake and its transcript entry. If no field tells a self-wake from typing, the step stops with the gap written up and nothing ships.

**Check**: Start a dispatched session with `niwa dispatch "say hello" --name act-check --detach` and, before typing anything, run `niwa sessions <id> --json`. It must show `activity.state` "none". Type a prompt into the session, for example `reply with the word ok`, run the same command again, and see `activity.state` "at" with `activity.at` equal to that turn's time. Then type a prompt containing the string `MARKER-7f3a91`, run `niwa sessions <id>` and `niwa sessions <id> --json` with output captured, and confirm `grep -c MARKER-7f3a91` over the captured output finds nothing. Run the same read against a Codex session and see `unknown` with `agent-unsupported`, and against a session whose transcript file has been moved away and see `unknown` with `no-transcript`. Run `go test ./internal/activity/... ./internal/cli/...` and see the fixture cases pass: every origin class, the 8 MiB tail, the 1 MiB line, the non-regular files and the future timestamp. Finally open the captured self-wake and Remote Control fixtures and confirm the self-wake reads as not a person's.

**Dependencies**: Step 1

**Files**: `internal/activity/`, `internal/cli/session_facts.go`, `internal/activity/testdata/`

### Step 3: niwa prompts from retask, watch continuation and resume never count as a person

**Goal**: Every prompt niwa puts into an existing transcript (`niwa retask`, a watch continuation through the shared retask core, and `niwa resume` with a prompt) is recorded in the session-state ledger before it is delivered, and the activity read claims the matching human-labelled turn so it never reads as a person's. A delivery the ledger can't record is refused with `concurrency` rather than sent unrecorded. The ledger is also the one record of niwa's own sends that other programs read (a session observer, a question guard inside the session), so its format, its location and the claiming rule are published as a stable contract.

**Acceptance Criteria**:

- [ ] `workspace.SessionState` gains `ledger`, the newest 32 `{at, kind}` entries, under schema `niwa.session-state/v1`. `kind` is one of `retask`, `watch-continue`, `resume` and `observe`; niwa itself never writes `observe`, but a state file holding an `observe` entry reads and is claimed like any other. A state file Step 1 wrote without the member still reads, and a mode-only switch keeps the ledger as it was.
- [ ] The shared retask core appends its entry under the state lock after the final re-read has passed and immediately before the deliverer's `Deliver` call, so `niwa retask` and a watch continuation both write one without either caller doing it. A wake refused or aborted at any point before `Deliver` (in `PreWake`, in the final re-read, or between them) leaves no entry. An entry is kept when `Deliver` was called, whatever its outcome.
- [ ] `niwa resume <id>` with a prompt appends an entry before its prompted launch; a resume with no prompt appends none.
- [ ] When the state lock isn't taken within five seconds, retask, watch continuation and resume refuse with reason `concurrency`, deliver nothing, and leave the ledger as it was.
- [ ] `activity.Resolve` takes the ledger: each entry claims the first human-labelled turn dated at or after it and within 120 seconds, one turn per entry, and a claimed turn is not a person's. An entry older than 120 seconds that claimed nothing claims nothing later. After a retask into a session whose only typed turn is the dispatch prompt, `niwa sessions <id> --json` still prints `activity.state` `none`.
- [ ] When one entry's 120-second window holds two or more human-labelled turns, the read can't tell niwa's turn from a person's, so activity reads `unknown` with reason `ambiguous-claim` whenever the latest unclaimed candidate turn is one of them; it never guesses. A person's turn typed after a delivery's window still reads as `at`, and a person's turn typed before the delivery is unaffected by it.
- [ ] A session launched by `niwa dispatch` or relaunched by `niwa resume` gets `NIWA_SESSION_STATE_DIR`, the absolute path of the session-state directory, in its environment (and its settings env where the agent takes one), so a program inside the session finds its own state file as `$NIWA_SESSION_STATE_DIR/<its session id>.json`. A session dispatched before this change, whose saved settings lack the name, still resumes and retasks without an options-drift refusal.
- [ ] No ledger entry and no output of `niwa sessions` holds the prompt's text.
- [ ] `docs/guides/session-watcher.md` (or the guide that documents the facts) and `docs/guides/program-results.md` describe, as a stable contract for outside readers: the state file's location and `NIWA_SESSION_STATE_DIR`, its schema with the `ledger` member and the four kinds, that a writer takes the lock beside the file, and the claiming rule (window, one turn per entry, `ambiguous-claim`). The `clidoc` reason list gains `ambiguous-claim`.

**Check**: In Go tests, run the retask core against a fake deliverer with a transcript fixture that gains a human-labelled turn 3 seconds after the wake, and see `niwa sessions <id> --json` print `none`; add a second human turn 5 minutes later and see `at` with its time; put a second human turn 20 seconds after the first and see `unknown` with `ambiguous-claim`. Make `PreWake` fail, then make the final re-read refuse, and see no ledger entry either time; let `Deliver` fail and see the entry kept. Hold the state lock from the test and run retask, then resume with a prompt, and see each refused with `concurrency`, nothing delivered and the ledger unchanged. Run the watch continuation path through the same core and see its entry with kind `watch-continue`. Write a state file holding an `observe` entry and see it claim a turn. Build a dispatch launch spec and see `NIWA_SESSION_STATE_DIR` in its environment; resume a session whose saved settings predate the name and see no refusal. Run `go test ./...` and `go vet ./...` under `umask 022`.

**Dependencies**: Step 2

**Files**: `internal/workspace/session_state.go`, `internal/activity/activity.go`, `internal/cli/retask.go`, `internal/cli/watch_continue.go`, `internal/cli/resume.go`, `internal/cli/dispatch_env.go`, `internal/cli/session_activity.go`, `internal/clidoc`, `docs/guides/program-results.md`, `docs/guides/session-watcher.md`

### Step 4: the agent can switch its own session to interactive only in a turn a person typed

**Goal**: Inside a dispatched session (`CLAUDE_CODE_SESSION_ID` set), `niwa mode set` acts on that session instead of refusing every call with `session-context`. The agent can switch its own session to `auto` in any turn. It can switch to `interactive` only when the turn the call runs in was typed by a person, and the switch is then recorded as the person's, arriving `in-session-turn`. A call inside one session that names another session is refused with `session-context`, and a switch to `interactive` outside a person-typed turn is refused with `person-turn-required`. The person-turn test reuses Step 2's transcript scan and Step 3's ledger and claiming rule, so a turn niwa delivered through retask, a watch continuation or resume never counts as a person's.

**Acceptance Criteria**:

- [ ] With `CLAUDE_CODE_SESSION_ID` naming a session niwa dispatched, `niwa mode set auto` with no `--session` switches that session's recorded mode to `auto`, recorded `set_by: agent` with no `via`, in any turn.
- [ ] Inside a session, `--session` naming the same session, by any form `niwa stop` accepts, acts the same as no `--session`. `--session` naming any other session is refused with `session-context` and leaves both sessions' state files as they were.
- [ ] `niwa mode set interactive` inside a session goes through only when the latest prompt-bearing main-chain user turn in the session's transcript is human-labelled and not claimed by the session-state ledger under Step 3's rule (an entry claims the first unclaimed human-labelled turn in its 120-second window, one turn per entry). The switch is recorded `set_by: person`, `via: in-session-turn`, and the `niwa.mode/v1` document says so.
- [ ] A switch to `interactive` inside a session is refused with `person-turn-required`, and the mode stays as it was, when the latest such turn is claimed by a ledger entry (a retask, watch-continue, resume or observe entry), when it falls in an ambiguous window, when it is the opening dispatch prompt, when the transcript is missing, unreadable, beyond the 8 MiB read or from Codex, or when the state file can't be read. A tool result or a permission-prompt answer is not a typed turn, and a self-wake (`turnOrigin: scheduled`), a task notification or a message from another session is not a person's turn. When niwa can't be sure, the switch is refused, never let through.
- [ ] A switch inside a session to the mode already in force reports `changed: false` and keeps the earlier `set_by`, `via` and `set_at`, under the same person-turn check.
- [ ] The read and the write happen under the state lock. A lock not taken within five seconds is refused with `concurrency` and nothing is written. The command never prints, logs or stores message text.
- [ ] A session whose `CLAUDE_CODE_SESSION_ID` names no session niwa dispatched is refused with `not-dispatched` (or the existing unbound-session reason), as from outside.
- [ ] `niwa mode set --help`, `docs/guides/program-results.md` and the clidoc reason list describe the in-session rules and add `person-turn-required`. The help text stops saying that every in-session call is refused. The published claiming rule also says that an unreadable ledger reads activity as `unknown` with `ambiguous-claim`, as Step 3 built it.

**Check**: In Go tests, set `CLAUDE_CODE_SESSION_ID` to a dispatched fixture session whose transcript's latest prompt-bearing user turn is human-labelled and unclaimed, and see `niwa mode set interactive --json` print `set_by` person and `via` in-session-turn. Append a ledger entry, through `workspace.AppendSessionLedger` with kind `retask`, dated 3 seconds before that turn, and see the same call refused with `person-turn-required` and the state file unchanged. Repeat with an `observe` entry. Put a second human turn inside the entry's window and see `person-turn-required`. Make the opening dispatch prompt the only turn and see `person-turn-required`. Run `niwa mode set auto` in each of those transcripts and see it succeed, recorded `set_by` agent. Name another dispatched session with `--session` and see `session-context`. Hold the state lock and see `concurrency`. Run `go test ./...` and `go vet ./...` under `umask 022`.

**Dependencies**: Step 3

**Files**: `internal/cli/mode.go`, `internal/cli/session_activity.go`, `internal/activity/activity.go`, `internal/workspace/session_state.go`, `internal/clidoc`, `docs/guides/program-results.md`

**Notes from Step 3**: `activity.Resolve(res, now, ledger...)` returns only the verdict on the latest unclaimed turn. To decide whether the latest prompt-bearing turn itself is claimed or ambiguous, the step needs the claim pass to report each turn's status, or a small exported helper that runs the same rule; the claiming rule must not be duplicated. Read the state file through the store at the current root, not through `$NIWA_SESSION_STATE_DIR`: after a workspace move, a resumed session keeps the old path in that variable.

### Step 5: niwa sessions lists mode and activity for every dispatched session

**Goal**: Every row of `niwa sessions` for a session `niwa dispatch` started carries the same mode and activity `niwa sessions <target>` shows, in JSON and in text. Activity also counts a person answering a permission prompt, told apart from a setting's or a hook's answer by a transcript label alone. The guides state the outside reader's contract for the state file in full, and say once that the wait record and the hold are the same record.

**Acceptance Criteria**:

- [ ] Each `niwa.session.list/v1` row whose session record says `niwa dispatch` wrote it gains `mode` and `activity` members with exactly the values `niwa sessions <target> --json` gives for that session (the same functions build both). A row for any other session, a `niwa watch` review session included, has neither member. `clidoc.Session` and `held_for_person` are unchanged.
- [ ] The text listing shows MODE and ACTIVE columns only when some row has a mode or an activity, so a listing with no dispatched session reads as it does today. MODE shows the mode value, with `(not recorded)` after it for a session whose launch record holds no dispatch mode, and `unreadable` when the state record can't be read. ACTIVE shows the RFC 3339 time a person was last active, `none`, or `unknown`. A row with no value shows `-`. The text never prints a wait reason.
- [ ] The listing stays read-only and takes no lock. A state file that can't be read, or a transcript that can't, affects only its own row; the other rows and workspaces still list.
- [ ] A main-chain transcript entry whose `permissionDecision.source` begins with `user_` (`user_temporary` for an approval, `user_reject` for a refusal) counts as a person's activity at its `timestamp`, for the facts and the list alike. `config`, `hook`, any other source, or no `permissionDecision`, doesn't count. The scan decodes only `permissionDecision.source`, `timestamp` and `isSidechain` from such an entry, never message text or tool content. The ledger never claims these entries, the more-than-a-minute-ahead rule applies to them, and they never count as a person-typed turn for `niwa mode set interactive` (Step 4's check doesn't change).
- [ ] `internal/activity/testdata` gains a label-only `permission.jsonl` fixture holding `user_temporary`, `user_reject`, `config` and `hook` decisions, and the README records the labels and the Claude Code builds they were seen on (2.1.312 to 2.1.337).
- [ ] `niwa sessions --help` describes the list members and columns and no longer says activity reads unknown. `docs/guides/program-results.md` documents the list row's `mode` and `activity` and adds permission answers to what activity counts.
- [ ] The state-file section of `docs/guides/program-results.md`, and the matching passage of `docs/guides/session-watcher.md`, say that the file is created only when niwa first has something to write, that a missing file means the dispatched mode and an empty ledger, and that a missing directory, even a missing `.niwa-launch`, doesn't mean the path is stale: dispatch writes its launch record only after the session starts, and a failed write only warns. A `NIWA_SESSION_STATE_DIR` is stale only when the workspace root two levels above it no longer holds `.niwa/workspace.toml` (the workspace moved or is gone).
- [ ] `docs/guides/program-results.md` says once, where the facts document's `wait` is described, that the wait record is the hold `niwa wait set` writes: the facts call it `wait`, and the list, stop and resume documents call it `held_for_person`. It is one record, and this step adds no second one.

**Check**: In Go tests, list a workspace with a dispatched session at its dispatched mode, one switched to `auto` by a person, one whose launch record holds no mode, one with an unreadable state file, and a `niwa watch` review session. See each dispatched row's `mode` and `activity` equal its `niwa sessions <target> --json` values, the review row carry neither, and the text listing show MODE and ACTIVE with `-` on the review row. List a workspace with no dispatched session and see no MODE or ACTIVE column. Give a transcript a `user_temporary` decision after the last typed turn and see activity move to the decision's time. Give it a `config` or `hook` decision instead and see activity stay at the typed turn. Put a ledger entry 3 seconds before a `user_reject` decision and see the decision still count. See `niwa mode set interactive` inside the session still refused when the latest typed turn is claimed, whatever decisions follow it. Run `go test ./...` and `go vet ./...` under `umask 022`.

**Dependencies**: Step 2

**Files**: `internal/cli/sessions_cmd.go`, `internal/cli/session_facts.go`, `internal/cli/session_activity.go`, `internal/activity/activity.go`, `internal/activity/testdata`, `docs/guides/program-results.md`, `docs/guides/session-watcher.md`

**Notes from Step 4**: `activity.PersonTyped` shares Resolve's claiming pass. Keep permission decisions out of that pass: they are never claimed, so add them after claiming, as a separate latest-time candidate in Resolve, and leave PersonTyped reading prompt-bearing turns only.

### Step 6: the mode survives stop, resume and re-key and goes away on reap and destroy

**Goal**: A session's state file (its mode, ledger and checkpoint) and its hold follow the session through its lifecycle. `niwa stop` followed by `niwa resume`, and a resume that rebuilds a destroyed instance, leave both exactly as they were. When `niwa resume` captures a new session id, the state file and the hold move to the new id together, and nothing is left under the old one. Reap and destroy remove the state file and its lock file with the hold and the stop note, so a later resume of that session reads its dispatched mode with no hold. Today resume moves the mapping and the launch record on a re-key but leaves the hold under the old id; this step fixes that on the same path.

**Acceptance Criteria**:

- [ ] `internal/workspace` gains `MoveSessionState(ctx, root, fromID, toID, holder)` and `RemoveSessionState(root, sessionID)`. The move takes the per-session state lock of the old id (five seconds, then `ErrSessionStateBusy`), reads the old file strictly, writes it under the new id with its `session_id` changed and every other field (mode, `set_by`, `via`, `set_at`, ledger entries and checkpoint) unchanged, by temp file and rename, then removes the old file and its lock file. A missing old file is no error and writes nothing. A file already under the new id is not overwritten: the move refuses and leaves both files as they were. The removal deletes the file and its lock file, and a missing one is no error. Neither function follows a symlink.
- [ ] The hold moves with the state file through a `MoveHold(root, fromID, toID)` that keeps the hold's reason and set time and removes the old hold. A missing hold is no error.
- [ ] `niwa resume`, when its capture reports a new session id and the mapping under the new id is written, moves the state file and the hold to the new id beside the existing mapping and launch-record updates. A move that fails warns on standard error, naming the session and what wasn't moved, and doesn't fail the resume (the worker has started). The ledger entry a prompted resume appends before the launch is written under the recorded id and moves with the file, so after the move it sits under the new id and still claims the prompt's turn. `niwa resume --json` reports the hold read under the new id.
- [ ] After a re-key, `niwa sessions <new id> --json` shows the mode, `set_by`, `via` and `set_at` the old id had, and the same wait record. `niwa mode set` and `niwa sessions` naming the old id are refused with `unknown-target`, and no state file, lock file or hold is left under the old id.
- [ ] `niwa stop` doesn't touch the state file or the hold. After `niwa stop` and then `niwa resume` with the same session id, and after a resume that rebuilds a destroyed instance, `niwa sessions <id> --json` shows the same mode facts, set times and wait record as before, and activity reads the same.
- [ ] `removeLaunchNotes` in `internal/cli/on_reap.go` calls `RemoveSessionState` beside the hold and stop-note removals, with a warning line on failure in the same form. Reap and destroy both reach it. After either, `niwa mode set` naming the session is refused with `not-dispatched`: the launch record outlives reap and destroy so resume can find the session, the target still resolves to it, and the session mapping that marks it dispatched is gone. niwa keeps that existing word rather than adding a new one for the same case, so readers matching refusal words (an observer, a question guard) have one word per situation. A later `niwa resume` of its launch record reads the dispatched mode with no hold and an empty ledger. Reap and destroy read neither the mode, the hold nor the activity to decide anything.
- [ ] A resumed session whose workspace moved keeps the old `NIWA_SESSION_STATE_DIR` in its saved settings; niwa never reads or writes through that variable, only through the store at the current root, and a resume doesn't fail because the variable names a directory that is gone.
- [ ] `docs/guides/program-results.md` (state-file section) and `docs/guides/ephemeral-session-instances.md` (resume and reap) say that the state file and the hold move together on a re-key and are removed on reap and destroy.

**Check**: In Go tests, switch a dispatched fixture session to `auto` with `niwa mode set`, set a hold with `niwa wait set`, and run resume with a capture that reports a new session id. See `niwa sessions <new id> --json` print the same mode facts, set times and wait, and see no state file, lock file or hold under the old id. Run `niwa mode set` naming the old id and see `unknown-target`. Resume with a prompt and a re-key, and see the resume ledger entry under the new id claim its turn. Put a file under the new id first and see the move refused, a warning printed and both files kept. Run stop and then resume with no re-key and see the facts unchanged. Run the on-reap removal for the session and see the state file, its lock file, the hold and the stop note gone, `niwa mode set` refused with `not-dispatched`, and a later resume read the dispatched mode. Run `go test ./...`, `go vet ./...` and the functional suite under `umask 022`.

**Dependencies**: Step 5

**Files**: `internal/workspace/session_state.go`, `internal/workspace/hold.go`, `internal/cli/resume.go`, `internal/cli/on_reap.go`, `docs/guides/program-results.md`, `docs/guides/ephemeral-session-instances.md`

### Step 7: long transcripts keep a known activity after a writing command

**Goal**: A transcript longer than the 8 MiB read still shows when a person was last active, as long as a writing command looked at it recently. `niwa mode set`, `niwa retask`, `niwa resume`, `niwa stop`, `niwa wait set` and `niwa wait clear` each save an activity checkpoint in the session's state file: the latest person activity they could resolve (a time, or none) and the transcript size they scanned. A later read whose tail holds no person's turn or answer uses the checkpoint when the tail reaches back to the checkpoint's size, and reads `unknown` with `beyond-read` only when it doesn't. The step also settles the refusal words step 6 left in the guide.

**Acceptance Criteria**:

- [ ] `workspace.SessionState` gains `Checkpoint *Checkpoint` (JSON `checkpoint`, left out when unset) with `LastPersonAt *time.Time` (`last_person_at`, left out for none), `ScannedSize int64` (`scanned_size`) and `At time.Time` (`at`, when it was saved). The strict read refuses a checkpoint with a negative size or a zero `at`. A file without the member still reads, and `MoveSessionState` carries the checkpoint with the rest.
- [ ] `activity.Result` records where the scan started (`Start`, 0 for a whole read). The resolution order is the design's: a person's turn or answer found in the tail; otherwise the checkpoint, when `Start <= ScannedSize <= Size` (the tail reaches back to it and the transcript didn't shrink), giving its time or none; otherwise none when the whole transcript was read; otherwise `unknown`/`beyond-read`. A checkpoint never overrides a person found in the tail, an `ambiguous-claim`, `no-transcript` or `agent-unsupported`, and a checkpoint whose size is past the transcript's (a replaced transcript) is ignored.
- [ ] Each writing command, after its own change and before it exits, refreshes the checkpoint under the session's state lock: it scans the transcript, resolves the activity with the ledger and the current checkpoint, and writes `{last_person_at, scanned_size, at}` only when the result is a time or none. An unknown result leaves the old checkpoint as it was. A command never fails, and never changes its exit or its output document, because of the refresh: a busy lock, an unreadable state file or a failed write warns on standard error at most. A session that isn't a Claude session, or has no transcript, gets no checkpoint. `niwa sessions` and the facts read never write.
- [ ] `niwa sessions <target> --json` and the session list read the checkpoint, so a fixture transcript over 8 MiB whose last person turn sits before the tail reads that turn's time after a writing command ran, `none` when the checkpoint says none, and `beyond-read` when the transcript grew past the checkpoint by more than the read.
- [ ] The step-6 lifecycle test pins the old id's refusal after a re-key to `unknown-target`, and the reap test keeps `not-dispatched`.
- [ ] `docs/guides/program-results.md` documents the `checkpoint` member in the state-file schema, which commands refresh it, and the resolution order in the activity row. Its state-file paragraph says the state-file move and the hold move are independent, so a refused state move can leave the hold moved. Its reason-word table says that a target named after a re-key by its old id is `unknown-target`, and a reaped or destroyed session is `not-dispatched`.

**Check**: In Go tests under `internal/activity`, resolve a scan whose tail has no person turn against checkpoints at, inside and past the tail and see the time, none, and `beyond-read`. In `internal/cli`, write a transcript fixture over 8 MiB with one person turn near its start, run `niwa mode set` (and each other writing command where its test fixture allows), and see `niwa sessions <id> --json` read that turn's time; append more than 8 MiB of non-person lines and see `beyond-read`. Hold the state lock from the test and see the writing command still succeed with a warning. Run `go test ./...`, `go vet ./...` and the functional suite under `umask 022`.

**Dependencies**: Step 6

**Files**: `internal/workspace/session_state.go`, `internal/activity/activity.go`, `internal/cli/session_activity.go`, `internal/cli/mode.go`, `internal/cli/retask.go`, `internal/cli/resume.go`, `internal/cli/stop.go`, `internal/cli/wait.go`, `internal/cli/session_state_lifecycle_test.go`, `docs/guides/program-results.md`

## Implementation Sequence

The steps run in order. Step 6 needs only step 1 and can run beside steps 2 to 5; step 5 needs only step 2 and can run beside steps 3 and 4; step 7 needs step 3. Step 2 stops the plan if a keep-alive self-wake cannot be told apart from typing, which holds steps 3 to 5 and 7.
