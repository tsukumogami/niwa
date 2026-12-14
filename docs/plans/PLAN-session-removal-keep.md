---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. Step 5 judges units through niwa#549's marked removal (the
  over seam, the retire mark and `niwa retire`), which isn't on main. Steps 1
  to 4 land in one pull request; step 5 lands in niwa#845 after niwa#549.
tracking_level: none
upstream: docs/designs/DESIGN-session-removal-keep.md
milestone: "Removal keeps sessions in use or waiting"
step_count: 5
---

# PLAN: session-removal-keep

## Status

Active

## Scope Summary

Feed the session facts niwa#697 records (recorded mode, wait record, recent
person activity) into niwa's single removal rule. A unit holding such a fact
is kept by an ordinary hold that names its reason, carries a date to look
again and shows in the preview, the pass and the cleanups. The facts are read
in one place and only the hold check decides from them.

Steps 1 to 4 ship in the pull request that adds this plan. Step 5 ships in
niwa#845, once niwa#549's marked removal is on main.

## Decomposition Strategy

Walking skeleton. Step 1 crosses every integration the design adds on one
idle Codex unit whose session was made interactive at dispatch: the session
mapping and launch record read by `unitSessionFacts`, the new `Unit.Sessions`
field, the session keep inside `checkHold`, and the verdict and pass output.
Later steps add the other facts and their dates, the cleanups, the paths that
must ignore the facts with the guide, and the Claude-unit cases that wait on
niwa#549's marked removal.

## Steps

### Step 1: An idle Codex unit made interactive at dispatch is kept with a reason and a look-again date

**Goal**: A Codex unit idle past the 24-hour grace, whose launch record sets mode `interactive`, is kept by `niwa reap` instead of removed, and the keep names its session, its reason and the date niwa looks again. The step crosses the whole path from the recorded facts to the output: the session mapping and launch record feed `unitSessionFacts`, which fills `Unit.Sessions`, which `sessionKeeps` turns into a hold check inside `checkHold`, which shows up in the verdict text, the verdict JSON and the pass's kept-unit line. It runs on one Codex unit with one mapped session and no wait record or transcript, next to an identical unit with no facts.

Confirmed against the code before building: `removal.Evaluate` has exactly two non-test callers, `takeUnit` (`internal/cli/pass_act.go`) and `keptByRule` (`internal/cli/rollback_rule.go`). `unitSessionFacts` builds its candidates with the existing `joinSessionCandidates` in `session_target.go`, which joins each mapping to its launch record and calls `newSessionCandidate`, then keeps the candidates whose mapping's instance path, canonicalized, is the unit's. A mapping carries no watch-review marker, so a review session is told per mapping from the watch staged records: a mapping whose session id or handle a staged record names is skipped, read once per call through `watch.ListStagedHandles` and `watch.LoadStagedRecord` (the store `namesWatchReview` reads), with a store that can't be read skipping nothing. `keptUnit` holds one `Check`, so the pass appends one `keptUnit` per keeping session hold rather than widening the type. The activity reason words `no-transcript`, `agent-unsupported` (`clidoc`), `beyond-read` and `ambiguous-claim` (`internal/activity`) are the ones `sessionActivity` returns.

**Acceptance Criteria**:

- [x] `niwa reap --verdict-only` shows the interactive Codex unit as kept, with a reason that names its session id and reads "mode interactive, set by dispatch".
- [x] The kept reason carries a look-again date exactly 14 days after the launch record's write time, and does not say `due` while the clock is before that date.
- [x] `niwa reap --verdict-only --json` shows the same check with `review` as an RFC 3339 time (the launch record time plus 14 days) and a `due` field that is false, and the field names match what `docs/guides/program-results.md` describes for a check.
- [x] An otherwise identical Codex unit with no mode, wait record or transcript is shown removed by the preview, with no session keep in its verdict.
- [x] A real `niwa reap` at the same clock agrees with the preview: the interactive unit stays on disk and is reported on a kept-unit line carrying the session id, the reason and the look-again date, and the no-facts unit is removed from disk.
- [x] The preview writes nothing to the workspace, its instances or the jobs root: a hash of every file under the workspace's `.niwa-launch/` and `.niwa/` trees, the jobs root and each instance is the same before and after `niwa reap --verdict-only`. Under `~/.niwa/` the first preview makes only the empty instance lock files and the rule's scratch directory every reap makes, and a second preview leaves `~/.niwa/` as it found it. After a real pass, the kept unit's instance tree and the workspace's session records hash the same as before it; only the removed unit's tree is gone.
- [x] With the interactive unit's launch record changed so its mode is `auto`, the next preview shows that unit removed like the no-facts unit.

**Check**: In a functional scenario (a new `@critical` Gherkin scenario beside the existing reap features, using the offline `localGitServer` helper), create two Codex units idle past the 24-hour grace. Give the first a session mapping and a launch record with `dispatch_mode` set to `interactive` and a fixed write time, and give the second neither. Run `niwa reap --verdict-only --json` and look for the first unit kept with its session id, "mode interactive, set by dispatch", `review` equal to the write time plus 14 days and `due` false, and the second unit removed. Run `niwa reap` and look for the first unit's directory still on disk, a kept-unit line with the same reason and date, and the second unit's directory gone. Compare file hashes taken before and after the preview to show nothing was written, and hash `~/.niwa/` across a second preview. The scenario is `test/functional/features/reap-session-keep.feature`. Also run `go test ./internal/removal ./internal/cli` and `go vet ./...` and expect both to pass; `TestPrintVerdictsJSONCarriesReviewAndDue` checks a check's JSON keys against the field column of program-results.md's check table, both ways.

**Dependencies**: None

**Files**: `internal/removal/rule.go`, `internal/removal/hold.go`, `internal/removal/session_keep.go`, `internal/cli/removal_facts.go`, `internal/cli/pass_act.go`, `internal/cli/verdicts.go`, `internal/cli/pass.go`, `internal/clidoc/`, `docs/guides/program-results.md`, `test/functional/features/`

### Step 2: Wait records, recent person activity and unreadable facts keep too, each as its own dated reason

**Goal**: Removal also keeps a unit whose session holds a wait record, whose person typed in it within the last 72 hours, or whose mode or wait record can't be read or is dated untrustworthily, each as its own reason with a look-again date and a due flag. A deleted Claude Code session's facts are skipped, a mode set by `not-recorded` and activity of `none` or unknown never keep, and a unit with two sessions lists both reasons ordered by session id.

**Acceptance Criteria**:

- [x] A judged unit whose session holds a wait record is kept. The reason names the session id and the wait record's reason text, and the review date is the wait record's set time plus 14 days. With `Now` one minute before that date `due` is false, and with `Now` one minute after it the unit is still kept and `due` is true.
- [x] A judged unit whose last person-typed turn is one minute inside the 72-hour window is kept. The reason names the session id and the turn's time, and the review date is the turn time plus 72 hours. `due` is false.
- [x] A judged unit whose last person-typed turn is one minute outside the 72-hour window gets the same verdict as an otherwise identical unit with no mode record, no wait record and no transcript (removed where that unit is removed).
- [x] A unit whose mode is `interactive` set by `person`, and one set by `agent`, are each kept, and the reason reads "mode interactive, set by person" or "set by agent". With `Now` past the mode's set time plus 14 days, the interactive unit is still kept and `due` is true.
- [x] A unit whose activity reads `none`, `no-transcript`, `agent-unsupported`, `beyond-read` or `ambiguous-claim`, with no other fact, gets the baseline verdict (not kept for activity).
- [x] A unit whose mode is `interactive` set by `not-recorded`, with no other fact, gets the baseline verdict (not kept for its mode).
- [x] A unit whose mode record is a symlink, and one whose mode record holds malformed JSON, are each kept. The reason names the mode record, there is no review date, and `due` is true. A wait record that is a symlink, and one holding malformed JSON, do the same, with the reason naming the wait record.
- [x] A unit whose wait record, mode or activity time is more than five minutes after `Now` is kept with no review date and `due` true. A time four minutes after `Now` is not treated as future-dated.
- [x] A unit whose wait record or mode has a zero set time is kept with no review date and `due` true.
- [x] A verdict computed with a zero `Now` keeps for every fact that would keep at some time, and marks each of those keeps due.
- [x] A Claude unit whose only session is deleted (its job entry gone), with an interactive mode, a wait record and a person-typed turn inside the window, gets the baseline verdict. The same unit with a second, stopped session holding a wait record is kept, and the reason names only the second session.
- [x] A Codex unit whose rollout record is gone entirely, with a wait record, is kept for the wait record. Codex is never treated as deleted.
- [x] A unit with two sessions, one with no facts and one holding a wait record, is kept for the wait record only.
- [x] A unit with two sessions, one interactive and one holding a wait record, lists both reasons ordered by session id, each with its own review date. For one session holding a mode keep, a wait keep and an activity keep, the reasons come in the order mode, wait, activity, then unreadable records.
- [x] A functional scenario with a Codex unit idle past the 24-hour grace and a wait record shows `niwa reap --verdict-only` keeping it with the reason text and a review date. With the clock moved past 14 days from the wait record's set time, the preview shows the unit still kept with `due: true` in JSON and the word `due` in text, and exits 0. After the wait record is cleared, the next preview removes the unit.
- [x] The unit with a wait record, run through a real pass at the same clock as the preview, is kept with the same reason and review date the preview showed.

**Check**: Run `go test ./internal/removal/ ./internal/cli/`. It passes the table tests, each with a fixed `Now`, covering every case above: wait record kept with its date and due flip, a mode set by `person` and by `agent` and its due flip (`TestSessionModeSetByAPersonOrAnAgentKeeps`), activity one minute inside and outside the window, none and unknown activity, `not-recorded`, symlinked and malformed records, set times four and six minutes after `Now`, zero set time, zero `Now`, deleted and Codex sessions, and two sessions in id order. The cases that depend on how a record is read run the real readers on records written to disk, not hand-built facts: a symlinked and a malformed wait record and mode record read as unreadable (`TestRemovalWaitReadsTheRecord`, `TestRemovalModeReadsAnUnreadableRecord`); a Claude session with no job entry under a readable jobs root reads as deleted, and one under an unreadable root or with an entry that can't be decoded doesn't (`TestSessionDeletedNeedsAPlainlyAbsentEntry`); a Codex session is never deleted (`TestSessionDeletedNeverForCodex`); and a Codex session with no rollout and a wait record on disk is kept through `removal.Evaluate` (`TestCodexSessionWithNoRolloutKeepsForItsWait`). Then run the functional scenario for the Codex unit with a wait record (`make test-functional-critical`, or the new scenario by name) and see the preview print the kept unit with the reason text, then `due: true` once the review date is past.

**Dependencies**: Step 1

**Files**: `internal/removal/session_keep.go`, `internal/removal/session_keep_test.go`, `internal/cli/removal_facts.go`, `internal/cli/removal_facts_test.go`, `test/functional/features/`

### Step 3: Dispatch rollback and watch cleanups keep a unit for its session facts and report every hold

**Goal**: The cleanups after a failed dispatch and a failed or discarded watch stage judge a unit with the same session facts and clock the pass uses, so a session that is in use keeps its instance there too. A cleanup whose facts can't be read in time keeps its unit and says why, and every session hold it keeps for gets its own line. A pass whose time budget runs out during the facts read leaves the unreached unit in place, and the backstop's verdict on an unmapped instance doesn't change.

**Acceptance Criteria**:

- [x] `keptByRule` reads the unit's facts with `unitSessionFacts`, passing the workspace root, the instance path, the jobs root and one clock reading, and sets `Policy.Now` to that same reading. It ignores the session id its caller holds when finding sessions: a unit's sessions are every dispatch mapping naming its instance.
- [x] A failed dispatch's rollback on an instance whose mapped session holds a wait record keeps the instance, destroys nothing, and prints `niwa: kept <name>: hold check: held by session <id>: waiting on a person: "<reason>"; look again <date>`. The dispatch's error never says the instance was removed: an error that would have said so says it was kept.
- [x] A watch discard and a watch failed-stage rollback read facts through the same `keptByRule`. A review instance's own review-session mapping is skipped, so a wait record under the review session's id doesn't keep the review instance: the discard removes it as before. A dispatch mapping naming the same instance, whose session holds a wait record, keeps it with the hold line.
- [x] A cleanup that keeps a unit for two session holds (one session interactive, another holding a wait record) prints one kept line per hold, in session id order. A cleanup kept first for another check (the retain marker a dispatch leaves) still prints that line first, followed by a line for each session hold.
- [x] For the same unit, facts and clock, `keptByRule` and the pass's `takeUnit` give the same hold checks: the same evidence, review date and due flag.
- [x] When `unitSessionFacts` reports that its read was cut short, `keptByRule` keeps the unit with the reason `its sessions' facts could not be read` and destroys nothing.
- [x] When the jobs root can't be resolved for a cleanup that names no session, the facts are still read and no session is read as deleted; a cleanup that names a session keeps its existing jobs-root refusal.
- [x] A pass whose deadline ends during the facts read leaves the unit in place: the pass removes nothing for it, prints no kept line, counts it as not reached in an acting pass, and `niwa reap --verdict-only --json` lists it with `reached: false`.
- [x] An acting pass reads the unit's facts again after the gate, in the re-read before removal. A wait record or an interactive mode set after the rule's read, while the gate ran, keeps the unit with its hold evidence and removes nothing. A re-read that doesn't finish keeps it with `its sessions' facts could not be read`. A unit with no fact at either read is removed, and its facts were read twice. The backstop sets `Policy.Now` from the pass's clock as the mapped units do.
- [x] The backstop's verdict on an unmapped instance is unchanged: an unmapped instance with a wait record for a session no mapping names is judged as before, since it has no sessions.

**Check**: Run `go test ./internal/cli/ ./internal/removal/`. Rollback-rule tests in `internal/cli/rollback_rule_facts_test.go` cover the facts read's arguments and its one clock (`TestCleanupRule_ReadsTheFactsWithOneClock`) and the caller's session ignored (`TestCleanupRule_IgnoresTheCallersSession`); the failed dispatch with its exact line (`TestFailedDispatchRule_KeepsForAWaitRecord`) and its error's wording (`TestFailedDispatchRule_TheErrorSaysTheInstanceWasKept`); the watch discard and the watch failed-stage rollback run through `discardStagedRecord` and `stageReview` with a dispatched session's wait (`TestWatchDiscardRule_KeepsForADispatchedSessionsWait`, `TestWatchRollbackRule_KeepsForADispatchedSessionsWait`) and the review session skipped (`TestCleanupRule_SkipsTheReviewSessionButNotADispatchedOne`); the mode-and-wait line order and the retain-marker-then-hold order (`TestCleanupRule_EveryHoldGetsALineInIDOrder`, `TestCleanupRule_TheFirstKeepingCheckThenEachSessionHold`); the cut-short read; the jobs-root case with and without a named session (`TestCleanupRule_AnUnresolvedJobsRootStillReadsTheFacts`); and a comparison of `keptByRule` against the pass for one unit (`TestCleanupRule_GivesThePassesHoldChecks`). Pass tests cover the deadline during the facts read, counted as not reached in an acting pass (`TestPassAct_AFactsReadCutShortCountsAsUnreached`, `TestPass_AFactsReadCutShortLeavesTheUnitUnreached`), the backstop's clock (`TestPassAct_BackstopJudgesWithThePassesClock`) and its verdict beside an unmapped session's wait (`TestPassAct_BackstopVerdictIgnoresAnotherSessionsWait`), and the facts re-read before removal (`TestPassAct_AWaitSetBeforeTheReReadKeepsTheUnit`, `TestPassAct_AModeSetBeforeTheReReadKeepsTheUnit`, `TestPassAct_AFactsReReadCutShortKeepsTheUnit`, `TestPassAct_ReReadsFactsAndRemovesAUnitStillWithoutThem`).

**Dependencies**: Step 2

**Files**: `internal/cli/rollback_rule.go`, `internal/cli/rollback_rule_facts_test.go`, `internal/cli/pass_act.go`, `internal/cli/pass_act_facts_test.go`, `internal/cli/pass.go`, `internal/cli/reap.go`, `internal/removal/session_keep.go`

### Step 4: Destroy, cleanup and reset still remove a kept unit, and the guide explains the keeps

**Goal**: Only the reap pass and the cleanups read a session's facts to keep a unit. A person's own `niwa destroy`, `niwa cleanup` and `niwa reset` remove an instance whatever its sessions' facts say. Which commands read the facts is fixed by a test, so a new caller has to be added on purpose. The transcript read stays bounded: a person's turn that lies beyond the read doesn't keep, and nothing a person typed reaches the keep's output. The ephemeral-session-instances guide says which facts keep a unit and how each keep reads.

**Acceptance Criteria**:
- [x] `niwa destroy` removes an instance whose dispatched session has a wait record, an interactive mode record, and a person's turn an hour old. `niwa cleanup` removes a stopped session's instance whose session has a wait record and an interactive mode record that `unitSessionFacts` reads as keeping. `niwa reset`'s check of the same instance passes with nothing to say, so the reset goes on to its next step. None of them prints a kept line.
- [x] A guard test in `internal/cli/removal_facts_test.go` lists every non-test use of `sessionModeFact`, `sessionHold`, `sessionActivity`, `buildSessionFacts`, `unitSessionFacts`, `unitSessionFactsFunc` or `keptByRule`, or of the pass's entry points `runPass`, `reapWorkspaceResolved`, `reapOpportunistically` and `reapBackstop` (so nothing reaches the facts by running a pass), in a function body or a package-level value. It fails naming the file, function and reader when a use outside its allowlist appears, and fails naming the entry when an allowlist entry no longer has a use. The allowlist names each use as file, function and reader, with a one-line reason: the removal facts read and its pass and cleanup callers, plus the existing `niwa sessions`, `niwa session facts`, observer record, `niwa stop` and `niwa resume` readers. The test also fails on any allowlist entry whose file starts with, or whose function name contains, `destroy`, `reset` or `cleanup` in any case, and a case on a made-up allowlist shows `instance_remove.go:runDestroy` and `apply.go:resetStale` entries are both caught, so letting one of them read the facts means changing the test's own rule, not adding an entry.
- [x] The same scan, run over a fixture source file under `internal/cli/testdata/` that calls each reader from a plain function, a method, a closure and a package-level value, reports every one of those uses, and none of them is on the allowlist.
- [x] A Claude session whose transcript is longer than the activity read, with its only person's turn at the start (an hour old, before the read's window), gives no activity keep, and its unit is judged on its other checks.
- [x] A person's turn carrying a distinct marker string, recent enough to keep, keeps the unit in both the text preview and the JSON verdicts, and the marker appears in neither. The keep's reason carries only the turn's time.
- [x] Each example kept line inside the guide's "What a session in use keeps" section (up to the next heading, not anywhere in the file) is, character for character, the line `reportKeptUnit` prints for the verdict `removal.Evaluate` gives on the facts the line describes (a dispatch-set mode, a wait record, a person's turn, an unreadable wait record, and the same wait record past its review date), and the guide's command for letting a waiting unit go is `niwa wait clear --session <id>`, a flag the `niwa wait clear` command defines. A test fails naming the line when they differ.
- [x] `docs/guides/ephemeral-session-instances.md`'s "What a session in use keeps" section states each point below in a fixed sentence, and a test fails naming the sentence when one is missing from that section. It covers:
  - the three facts and the unreadable-record keeps;
  - the reason, look-again date and due wording, with an example line for each;
  - that a deleted Claude session's facts don't keep;
  - that a session with no recorded mode isn't kept for its mode;
  - that destroy, cleanup and reset ignore the keeps;
  - that the session watcher's `waiting_on_person` flag and its marker don't keep a unit;
  - how a person lets a waiting unit go (`niwa wait clear`).

**Check**: Run `go test ./internal/cli/`. Tests cover an unforced destroy, a cleanup and a reset check of an instance whose session has every keeping fact (`removal_keep_bypass_test.go`), the guard over the fact readers' uses and its fixture run over all eleven readers (`TestSessionFactReadersHaveOnlyKnownCallers`, `TestSessionFactReadersGuardFindsAStrayCaller`), a transcript longer than the read with its only person's turn at the start, a marker string kept out of the text and JSON previews, the guide's example lines against the pass's output, both ways (`TestGuideKeptLinesMatchThePass`), and the section's fixed sentences, compared with white space collapsed and the `--session` flag (`TestGuideKeepsSectionStatesWhatDoesNotKeep`), and the allowlist's bypass rule (`TestBypassReaderEntriesNamesTheFunctionNotOnlyTheFile`).

**Dependencies**: Step 3

**Files**: `internal/cli/removal_facts_test.go`, `internal/cli/testdata/fact_reader_guard/`, `internal/cli/removal_keep_bypass_test.go`, `internal/cli/removal_keep_guide_test.go`, `docs/guides/ephemeral-session-instances.md`, `test/functional/features/` if a scenario is needed

### Step 5: The four stopped Claude units are judged as the PRD evidence describes

This step ships in niwa#845, not in the pull request that ships steps 1 to 4.

**Goal**: Once niwa#549's marked removal is on main, a stopped Claude unit carrying a valid retire mark is judged by the rule past its liveness, so this plan's hold check is what keeps a marked unit whose session is in use. Four such units, one interactive, one waiting, one recently typed in and one with no facts, give three keeps and one removal, the same in the preview, the pass and niwa#549's listing. Nothing in this step changes the keep rule; it checks that niwa#549's path reaches it.

<!-- decision:start id="step5-fact-order" status="confirmed" -->
**Decision: Facts before the retire mark**

**Question:** niwa#549 voids a retire mark when a session in the unit is active after the mark's `marked_at`. Should step 5 set each unit's facts before or after its mark?

**Evidence:** niwa#549's Decision 2 reads activity as the later of the transcript's modification time and Claude Code's `updatedAt`, and a voided mark leaves the unit unmarked, which isn't a removal candidate. A wait record the session sets and a person's turn both touch the transcript, so marking first would void two of the four marks, and the test would show "mark voided" rather than the hold check's keep. This design keeps its facts inside the hold check and doesn't ask niwa#549 to change its over answer or its void rule.

**Choice:** Each unit's facts are set first and its retire mark is written last, with `marked_at` after every fact's time. Every mark is valid, so the rule runs and the hold check decides.

**Alternatives considered:**
- Ask niwa#549 to judge a mark-voided unit through the rule: changes niwa#549's design for a test's sake, and a voided unit isn't removed either way.
- Accept "mark voided" for the waiting and typed units: tests niwa#549's void rule, not this plan's keeps, and the PRD's three keeps wouldn't show.

**Assumptions:**
- niwa#549 keeps the void rule as its Decision 2 describes; if it drops it, this order still works.
- A mode a person sets with `niwa mode set` doesn't touch the transcript; the step sets it before the mark anyway.

**Consequences:** In real use, a session that becomes busy after its unit is retired keeps its unit through niwa#549's void rule, and this plan's keep shows once the unit is marked again. Either way the unit stays. The PRD's four-unit criterion is read with this order.
<!-- decision:end -->

<!-- decision:start id="step5-mark-without-removal" status="confirmed" -->
**Decision: The removal gate refuses the retire step, so a marked unit waits for the preview**

**Question:** `niwa retire` writes the mark and then takes the unit through the removal at once, so a unit nothing keeps is gone before any preview runs. How does the scenario give the fourth unit, and the control run's four units, a valid mark that the preview can judge?

**Evidence:** niwa#549 offers two ways to write a mark without a terminal. A `[session.over]` command marks a unit only inside an acting pass, which removes it in the same pass, and the preview never asks it. `niwa retire` removes a unit nothing keeps (`reapOneUnit`). Its removal asks the workspace's `[session.before_remove]` command with `NIWA_REMOVE_STEP=retire`, and a refusal keeps the unit with its mark still valid, recorded as a disagreement; the next pass asks the gate again under step `reap` (`pass_marked.go`, `TestPassMarked_AGateRefusalHoldsThenTheNextPassReaps`).

**Choice:** The scenario's workspace sets `[session.before_remove] command = 'test "$NIWA_REMOVE_STEP" != retire'`. Every unit gets its mark through `niwa retire`; the three held units are kept by the hold check before the gate is asked, and the fourth is kept by the gate with its mark. The preview judges all four, and the pass, asked under step `reap`, removes the fourth.

**Alternatives considered:**
- Write the mark and its ledger entry from the test's own code: it skips the command a person runs, and the ledger match is what the scenario has to show.
- Mark the units with `[session.over]` in a first acting pass: the fourth is removed in that pass, so the preview never sees it marked.
- Add a mark-only flag to `niwa retire`: a new user-facing option for a test's sake.

**Consequences:** The fourth unit's listing shows the gate's refusal until the pass removes it; the kept three don't reach the gate. Nothing in niwa changes. There is no clock override, so "a fixed clock" is read as the scenarios before it read it: each fact is dated relative to the run's clock, and moving the clock forward means dating the facts back.
<!-- decision:end -->

**Acceptance Criteria**:

- [x] Four stopped Claude units, each with one dispatch-mapped session whose job entry is still listed, are set up in this order: the first gets mode `interactive` set by `person`, the second a wait record, the third a person-typed turn one hour before the clock, the fourth nothing; then each gets a retire mark through `niwa retire <instance>`, which niwa#549 records in its ledger. A control run with the same four units and no session facts shows all four removed by the preview.
- [x] With the facts in place, `niwa reap --verdict-only --json` at a fixed clock shows the first three kept and the fourth removed. Each kept unit has exactly one `hold` check from its session, naming the session id and, in turn, "mode interactive, set by person", the wait record's reason text, and the turn's time. `review` is the mode's set time plus 14 days, the wait record's set time plus 14 days, and the turn time plus 72 hours; `due` is false for all three.
- [x] A real `niwa reap` at the same clock removes only the fourth unit from disk and prints one kept line per hold for the other three, with the same evidence and dates as the preview.
- [x] niwa#549's `niwa list --json` shows each of the three kept units kept by the hold check with the same evidence, review date and due flag, and `niwa list` prints the same in text.
- [x] With the clock moved past 14 days from the mode's and the wait record's set times, the preview still keeps the first two, each marked `due`. With the clock past the turn time plus 72 hours, the third is removed.

**Check**: A `@critical` functional scenario in `test/functional/features/reap-session-keep.feature` builds the four Claude units with the offline `localGitServer` helper and fake job entries, sets the facts, runs `niwa retire` on each, then runs the preview, the pass and `niwa list --json` at a fixed clock and compares the three. Run `go test ./...`, `go vet ./...` and `make test-functional-critical`.

As built: the scenario "of four stopped Claude units marked over, the three whose sessions are in use are kept" and its control, "four stopped Claude units marked over with no session facts are all removed", with the steps in `test/functional/reap_claude_keep_steps_test.go`. The workspace's removal gate refuses the retire step (Decision: The removal gate refuses the retire step). The first unit is dispatched in `auto` mode and switched with `niwa mode set interactive --session <id>`: a launch record with no mode already reads as interactive, set by not-recorded, so the switch would change nothing. `TestPassMarked_TheFourStoppedClaudeUnits` in `internal/cli/pass_marked_keep_test.go` runs the same four units through the real fact readers, the pass, the preview and `niwa list --json`. Nothing in `internal/cli/` outside the tests changed: every marked unit goes through `takeUnit`, so `TestSessionFactReadersHaveOnlyKnownCallers` passes with its allowlist as niwa#549 left it.

**Needs from niwa#549 on main**: the `[session.over]` seam (`overSeam`), the retire mark at `<instance>/.niwa/retired.json` with its ledger entry, `niwa retire <instance>`, the pass's stopped and marked unit candidates, and `niwa list`'s `unit` object. The pull request's step-5 comment holds the contract.

**Dependencies**: Step 4

**Files**: `test/functional/features/reap-session-keep.feature`, `test/functional/reap_session_keep_steps_test.go`, `test/functional/reap_claude_keep_steps_test.go`, `internal/cli/pass_marked_keep_test.go`

## Implementation Sequence

The steps run in order, each on the one before. Steps 1 to 4 merge
together. Step 5 waits on niwa#549's marked removal reaching main and ships
on its own in niwa#845.
