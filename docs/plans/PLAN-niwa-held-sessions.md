---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: intent
split_rationale: |
  Incremental Value. After step 1 a session open in another program can no
  longer lose its folder or gain a second conversation through anything niwa
  does by itself, apart from one watch pass (tsukumogami/niwa#1713) and the
  session-start hook (tsukumogami/niwa#1715), and the listing says who has it. That is worth having before
  the removals a person asks for change (step 2) and before stop tells the
  truth about such a session (step 3). Steps 2 and 3 are each useful without
  the other.
tracking_level: none
upstream: docs/designs/DESIGN-niwa-held-sessions.md
milestone: "held sessions"
step_count: 3
---

# PLAN: niwa-held-sessions

## Status

Active

## Scope Summary

This plan builds `docs/designs/DESIGN-niwa-held-sessions.md`. A stopped niwa
session can be open in Claude Desktop, in another program that hosts Claude Code,
or in a plain terminal. niwa reads the record Claude Code keeps for each of its
processes and answers held, not held or can't tell for each session. The listing
shows that answer, and every command and pass that could remove, wake or stop the
session asks for it first.

Nothing here changes the bring-back proposed in tsukumogami/niwa#740, which gets
the read and wires it itself, and nothing here moves a session between programs.

`niwa watch decide` and `niwa watch open` are changed separately, outside these steps, in
tsukumogami/niwa#1713. So is the place where a `niwa watch` pass removes the live store of
a document session whose decision isn't on its record yet. The session-start hook that can
delete a folder it already made is fixed in tsukumogami/niwa#1715. The design says what each has
to do. The three watch paths get step 1's read through the function they share with
retask. No step's acceptance waits on them, and until they change they act without
asking.

## Decomposition Strategy

Walking skeleton. Step 1 takes one held session, one undecided session and a free
twin through the whole path: Claude Code's records, the new read, the listing, the
removal pass and the wake path. It's larger than a skeleton usually is, on
purpose. Until every pass nobody asked for respects a hold, someone can still lose
a folder without having typed anything, so stopping short of that would ship a
listing that names a danger niwa then walks into. `niwa resume` and `niwa watch
discard` are in it because they share retask's check, and a grant change because
it goes through retask.

Step 2 adds the removals a person asks for and the rule for `--force`. Step 3 adds
`niwa stop`. Tests and guide text go in the step whose behavior they cover.

Every removal is tested in a pair: the held or undecided session, and a session
that differs only in having no holder. The second one has to be removed, or the test
hasn't shown that the hold is what kept the first. The holder works outside the instance,
because niwa already keeps a folder a process works in. One helper builds the pair, and
step 1 brings it, so step 2 uses the same one.

Today's stand-ins for Claude Code create a job folder and no records folder, which
the new read answers with can't tell. In step 1 every stand-in or fixture that
creates the job folder also creates the records folder, except in a test of a missing
one. They include `internal/testutil/claudestub` and, in `test/functional`,
`dispatch_steps_test.go` and `ephemeral_session_steps_test.go`. Step 1 also teaches
`claudestub` to list a second row for a session, in either order. No test needs an Anthropic API key.

## Steps

### Step 1: a session another program has open survives the passes niwa runs by itself, and the listing says who has it

**Goal**: A stopped session that another program or a plain terminal has open keeps its folder, its worktrees and its conversation through every niwa pass nobody asked for, except the unfinished decision in tsukumogami/niwa#1713 and the session-start hook in tsukumogami/niwa#1715, and `niwa sessions` shows it as `open-elsewhere`. This crosses Claude Code's process records, the new read, the listing, the removal pass and the wake path, on one held session, one undecided session and a free twin of each. Its wiring starts after tsukumogami/niwa#1653 is merged and a person has done Check A from the design.

**Acceptance Criteria**:

- [ ] `niwa sessions --json` and the Go library give a held session `open_elsewhere.state` `yes` with the holder's process id, kind, entry point, start time and starting program, and a free one `no`. A part that can't be read is left out and the rest stay. This holds with the holder outside the instance, and with the job entry deleted (AC1, AC2, AC3, AC12).
- [ ] The state is `unknown` with its cause for each failed read the requirements name, and one unusable record makes only the sessions it could belong to `unknown`. A `.json` file whose name isn't a process id makes the session it names `unknown`, or every Claude Code session when it names none, until the file is gone. One job entry that gives no session id niwa can use makes every session with no holder found `unknown`, whatever its instance, and the answer names the entry's folder unless an unusable process record is the cause. In the listing, a session niwa's own worker runs still reads `no`. A missing records folder beside an empty job folder still reads `no`, and `niwa reap` removes a finished session there (AC4, AC5, AC6, AC7).
- [ ] The text listing prints an `open-elsewhere` line for a held session with the holder's process id and kind, an `open-elsewhere-unknown` line with the cause for an undecided session, and nothing new for any other. No listing or refusal shows the holder's command line, or anything in the record outside the fields the requirements name. Every other command's text for a session nobody holds is unchanged, and so are the word lists for `exists`, the wake state and the removal answer (AC8, AC9, AC10).
- [ ] A Codex session gets no such answer, and a second source added in a test is named in the listing without changing a member that was there (AC11, AC13).
- [ ] `niwa reap`, the pass before a launch, `--verdict-only`, the `niwa watch` pass, `niwa watch discard` and the sweep of hook-made worktrees each leave the held and the undecided session's instance, worktree, build tree and job entry in place. The holder works outside the instance, the session's listing rows come in either order, and the output gives `open-elsewhere` or `open-elsewhere-unknown` as the reason. Each command removes the free twin in the same test, or judges it removable. Reap and the pass before a launch do so with the job entry deleted as well (AC14, AC15).
- [ ] When a holder appears between the first read of a pass or of `niwa watch discard` and its delete, the instance remains. In a reap this includes a holder that appears while the workspace's pre-removal command runs. In a watch pass the review's mapping and staged record remain too (AC16).
- [ ] A dispatch that fails still has its folder removed, as today.
- [ ] `niwa reap` keeps an instance that only a damaged staged record could name, and is unchanged for one a mapping or a good record names. A document staging cut short before its session started is still cleared by the next `niwa watch` pass. `niwa watch discard` still removes a review whose record has no session id once no session is listed in its folder and no process works there, and says before it removes anything, with `--yes` and `--json` too, that it can't tell whether it's open elsewhere. With `--json`, that review's entry in the document has `open_elsewhere` with the state `unknown` and the cause `niwa-record-unusable`, and neither `session_id` nor `force_overrides`. Discard keeps such a review when a session mapping names a session for the folder that Claude Code still lists, running or stopped. It keeps any review, with a session id in its record or without, when another session recorded for the folder is held or undecided, listed or not, and also when that session's holder appears between discard's first read and its delete (AC36, for the passes and discard).
- [ ] While niwa's own worker runs a review's session and a program working outside its folder has it open too, `niwa sessions --json` says `no` for a session in that state, and `niwa watch discard` refuses the review with `open-elsewhere` before it stops anything. A `claude attach` terminal outside the folder, with a record or without, doesn't make discard refuse, before or after it stops the session. A program whose command line only contains those words, as in a prompt, still does (AC37, for the listing and discard).
- [ ] The wake pass and the watcher still don't stop a running job when the listing shows another running row for its session, as the fix for tsukumogami/niwa#1696 has it.
- [ ] `niwa retask`, with and without `--interrupt`, and `niwa resume` refuse both sessions, whichever listing row comes first, give the reason word and record no launch. Each succeeds on the free twin (AC22).
- [ ] Nothing is launched when the holder appears between retask's stop and its wake, after a resume's first check, or after a wake pass's first check, including while the workspace's wait command runs. In the wake pass the wait stays unspent (AC23).
- [ ] A wake pass and a watcher pass start, stop, wake and discard nothing for either session, say nowhere that it is gone, and act on the free twin. A wait that comes true meanwhile is unspent and wakes the session once after release, even when the conversation has newer turns than niwa's stop (AC25, AC27).
- [ ] A watcher's decision for a worker whose parent is held or undecided goes to nobody else, is recorded with the parent's reason word, and still waits for that parent after release. This holds when the parent's job entry was deleted (AC28).
- [ ] A grant change on either session is in force at once, reports its notice as pending with the reason word, and starts nothing. The next retask after release delivers the notice (AC24).
- [ ] A test caller asking the way tsukumogami/niwa#740 describes gets held, not held or can't tell (AC26).
- [ ] Every refusal and kept line from these commands names the process to quit, or the cause, and says that no option overrides it. A process that doesn't run Claude Code isn't called Claude Code, and the text says to check what it is first. JSON refusals, and the entry of a review that `niwa watch discard --json` kept for this reason, carry `open_elsewhere`, with the session's id in it, and `force_overrides: false` (AC29).
- [ ] After the holder ends, each of these commands gives the result it gives a session that was never held (AC30).
- [ ] The benchmark of one read with 50 live and 500 ended records reports a median under 50 ms, a reap over 50 finished sessions makes one read plus one for each removal, a wake pass makes one read plus at most four for each attempt to wake a session, and `niwa sessions` starts no program when every live record can be used (AC31, AC32).
- [ ] The tests of the read pass on macOS and Linux in CI with no API key set, and the build for other systems answers `unknown` when job entries exist (AC33).
- [ ] The new guide `docs/guides/held-sessions.md` tells a reader what each of these commands does with such a session and which holders niwa can't see. For someone writing a program, it says that a missing `open_elsewhere` isn't "no", that `holder` can be missing on a `yes`, which holder is named when there are two, and that a `no` on a running session doesn't rule out another program, so a removal can still refuse with `open-elsewhere`. It says that one unusable record can stop every cleanup and wake on the machine, and how to clear it. It also says that until step 2 `niwa retire` on a held session leaves its mark and runs the on-reap command, so a cleanup after release removes the session unless it had a turn after the mark.

**Check**: Run `make test-functional-critical` with a new `@critical` scenario. It stops two sessions, and a stand-in holder that works outside both instances opens the first. `niwa sessions` prints an `open-elsewhere` line with the stand-in's process id for the first session only. `niwa retask` on the first refuses with `open-elsewhere` and that process id, and the stand-in for Claude Code records no launch. The same retask on the second is delivered. The scenario then stops the second again and deletes both job entries. `niwa reap` removes the second session's folder and leaves the first one's, with `open-elsewhere` as the reason. End the holder, and the next `niwa reap` removes the first folder too. Before the release, a person does Check C from the design on a Mac.

**Dependencies**: None

**Files**: `internal/procinfo`, `internal/sessionhold`, `internal/callerplace/procstart.go`, `internal/sessionlist/rows.go`, `sessions.go`, `internal/clidoc/clidoc.go`, `internal/clidoc/reasons.go`, `internal/removal/rule.go`, `internal/removal/proccommand.go`, `internal/removalpass/pass.go`, `internal/removalpass/pass_act.go`, `internal/removalpass/pass_trim.go`, `internal/removalpass/removal_facts.go`, `internal/removalpass/review_keep.go`, `internal/removalpass/destroy_preflight.go`, `internal/removalpass/resumed_session.go`, `internal/cli/open_elsewhere.go`, `internal/cli/retask.go`, `internal/cli/resume.go`, `internal/cli/watch.go`, `internal/cli/watch_discard.go`, `internal/cli/watch_discard_sessions.go`, `internal/cli/watch_open.go` (only the discard it makes, not the attach), `internal/cli/watch_documents.go`, `internal/cli/watch_continue.go`, `internal/cli/rollback_rule.go`, `internal/cli/observe.go`, `internal/cli/observe_orphan.go`, `internal/cli/review_followup.go`, `internal/cli/reap_worktrees.go`, `internal/cli/wake_hooks.go`, `internal/cli/authority_change.go`, `internal/observe/orphan.go`, `internal/testutil/claudestub`, `docs/guides/program-results.md`, `docs/guides/held-sessions.md`, `docs/prds/PRD-niwa-session-export.md`

### Step 2: a removal a person asks for leaves a session open elsewhere alone, and force never deletes under its holder

**Goal**: `niwa destroy`, `destroy --workspace`, `reset`, `cleanup` and `retire` refuse a session another program has open and say which program to quit. `--force` gets past "can't tell" only when niwa sees no worker of its own running one of the instance's sessions and nothing works in the folder, and says what it couldn't tell before it deletes.

**Acceptance Criteria**:

- [ ] Each of the five commands refuses a held and an undecided session, with the holder outside the instance and the listing's rows in either order. The instance, a worktree and a build tree in it, and the job entry remain. The same command on a free twin removes it, or makes its folder anew for reset. Each refusal has the reason word (AC14).
- [ ] One such session makes `niwa destroy --workspace` refuse the whole workspace, and a second workspace without one is removed (AC14).
- [ ] When a holder appears after the command's first check and before its first delete, the instance remains (AC16).
- [ ] After `niwa retire` refuses a held or an undecided session, the hold ends and `niwa reap` runs: the instance is still there, and a free session retired earlier is removed by that reap. The same holds when the holder appears after retire wrote its mark, and no on-reap command runs then (AC17).
- [ ] With the holder working outside the instance, `niwa destroy --force` and `niwa reset --force` each refuse a held session, its folder remains and the holder's process is still running afterwards. Both go ahead on a free twin. The same is shown for a document session that only a staged record names (AC18).
- [ ] On an undecided session, the two forced commands go ahead when niwa's own worker runs none of the instance's sessions and no process works in the folder. They refuse when one does, and when processes can't be listed. Forced reset still refuses when a damaged session mapping could name the instance. Both refuse a running session that an unusable record names too, and say to run `niwa stop` first. Two tests have the worker working outside the instance's folder and no process in it, once running the undecided session itself and once running another session of the instance. In each, both commands refuse, the folder remains and the worker is still running (AC19).
- [ ] On a session answered not held, the two forced commands refuse while a live Claude Code process with another conversation works in the folder, and that process is still running afterwards. Both go ahead once nothing works there. When processes can't be listed and the session is free, destroy warns and goes ahead, and reset refuses as today. Both refuse when a background session that isn't this instance's own, or a terminal attached to this instance's own session, works in the folder, and when a process there has no record and can't be read, and both go ahead when only a registered helper or another program that isn't Claude Code works there. A forced destroy of niwa's own running session with no holder goes ahead as today, for a dispatched session and for a document session only a staged record names (AC20).
- [ ] `niwa destroy` refuses an instance that only a damaged staged record or session mapping could name. `--force` refuses while any process works there, and otherwise says what it can't tell and goes ahead. In an instance with one running session, and one held by a process working outside it, `niwa destroy --force` and `niwa reset --force` refuse with `open-elsewhere` and the running session isn't stopped. With a free session in place of the running one, `niwa cleanup` on the free one refuses with `open-elsewhere` and the held session's id, and the folder and both job entries remain (AC36, for destroy, reset and cleanup).
- [ ] While niwa's own worker runs a session, and a program working outside the instance has it open too, `niwa destroy` and `niwa reset`, with and without `--force`, refuse with `open-elsewhere` and that program's process id. The folder remains and both processes still run. The same holds for a forced destroy when the program appears after its first check. A terminal running `claude attach` on the session from outside the folder, with a record or without, blocks neither forced command, and doesn't make reset refuse when it outlives the stopped session. A program whose command line only contains those words, as in a prompt, still makes both refuse (AC20, AC37).
- [ ] When a forced command goes ahead on an undecided session, standard error names the session, the cause and the remaining risk before anything is deleted, even when the first delete then fails. A free session prints nothing of the kind (AC34).
- [ ] Each refusal says in its text whether force gets past it. In JSON, `force_overrides` is true only when the same command with `--force` would then go ahead (AC29).
- [ ] After the holder ends, each command gives the result it gives a session that was never held (AC30).
- [ ] The guide says what force does in each state, shows the message above, and warns that a holder working outside the folder can still lose it.

**Check**: Run `make test-functional-critical` with a new `@critical` scenario. A stand-in holder has a stopped session open from outside its instance. `niwa destroy --force` exits with a refusal naming the holder's process id, the folder is there, and the stand-in is still running. The stand-in then rewrites its record without a `kind`. `niwa destroy` refuses with `open-elsewhere-unknown`, and `niwa destroy --force` prints what it couldn't tell and removes the folder. Before the release, a person does Check D from the design. If its fifth part passes, this step also makes `niwa retask` pass the short id in the reads after its own stop. It does the same for `niwa watch decide` if tsukumogami/niwa#1713 has merged, and otherwise that change does it. Each gets a test that a terminal with a record, still attached from outside the folder, doesn't make it refuse. If the part fails, both keep refusing.

**Dependencies**: Step 1

**Files**: `internal/cli/destroy.go`, `internal/cli/destroy_root.go`, `internal/cli/reset.go`, `internal/cli/reset_check.go`, `internal/cli/cleanup.go`, `internal/cli/retire.go`, `internal/removal/mark.go`, `internal/cli/hand_refusal.go`, `internal/cli/hand_jobdir.go`, `internal/removalpass/destroy_preflight.go`, `internal/cli/retask.go` and `internal/cli/watch_decide.go` (only the short id, once Check D passes), `docs/guides/held-sessions.md`

### Step 3: niwa stop says a session is open in another program instead of already stopped

`niwa stop` refuses a held session, names the program to quit and records no stop, while an undecided stopped session still succeeds and says niwa can't tell, in its text and in `open_elsewhere` in its JSON document (AC21, and AC29 and AC30 for stop).

## Implementation Sequence

Before step 1 is built, a person does Check A from the design, with Claude Desktop
on a Mac. If Claude Desktop writes no usable record, the design needs another source
and this plan changes. Check B, a plain terminal on a Mac and on Linux, can run at any
time before step 1 is released.

Step 1 comes first. Steps 2 and 3 each need step 1 and not each other.

None of the three steps can start its wiring before tsukumogami/niwa#1653 merges,
because it moves or edits these files:

| Step | Files that tie it to tsukumogami/niwa#1653 |
|---|---|
| 1 | `internal/sessionlist/rows.go`, `sessions.go`, `sessions_test.go`, `outside_test.go`, `source_test.go`, `docs/prds/PRD-niwa-session-export.md`; in `internal/removalpass`: `pass.go`, `pass_act.go`, `pass_trim.go`, `removal_facts.go`, `review_keep.go`, `destroy_preflight.go`, `resumed_session.go`; in `internal/cli`: `retask.go`, `resume.go`, `watch.go`, `watch_discard.go`, `watch_discard_sessions.go`, `watch_open.go`, `watch_documents.go`, `watch_continue.go`, `review_followup.go`, `rollback_rule.go`, `observe.go`, `observe_orphan.go`, `wake_hooks.go`, `reap_worktrees.go`, `authority_change.go` |
| 2 | in `internal/cli`: `destroy.go`, `destroy_root.go`, `reset.go`, `reset_check.go`, `cleanup.go`, `hand_refusal.go`, `hand_jobdir.go`, `retire.go`; `internal/removalpass/destroy_preflight.go` |
| 3 | `internal/cli/stop.go` |

The fix for tsukumogami/niwa#1696 is on main. Step 1 keeps that fix's function
in `internal/cli/open_elsewhere.go` and its callers, and replaces what the function
reads. It doesn't add a second check beside it.

If tsukumogami/niwa#1713 merges before step 1, step 1 also makes its calls handle the
function's third answer, can't tell, and keeps decide from ending a process that is a
holder. Those are the only edits it makes there. Step 2 may add the short id to decide's
reads, as its check says.

One part of step 1 can be written and merged before that: `internal/sessionhold` and the
stand-in for a holder touch nothing that branch changes. `internal/procinfo` comes with the
rest, since moving code there would.
Nobody would notice them alone, so they're part of step 1 and not a step.

Each result the work is for, and where it's met:

| Result | Requirement | Criteria | Step |
|---|---|---|---|
| The listing shows the hold and the holder | R1, R2, R3, R6, R7, R8 | AC1, AC2, AC3, AC8 to AC13, AC20, AC37 | 1, and 2 for AC20 and for destroy and reset in AC37 |
| A failed read is "can't tell" and removes nothing | R4, R5 | AC4 to AC7, AC36 | 1, and 2 for destroy, reset and cleanup |
| The passes and `niwa watch discard` keep the folder and worktrees | R10 | AC14, AC15, AC16, AC37 | 1 |
| Retask and resume start no copy | R14 | AC22, AC23 | 1 |
| A grant change applies and its notice waits | R15 | AC24 | 1 |
| Nothing else niwa does by itself touches the session, apart from tsukumogami/niwa#1713 and tsukumogami/niwa#1715 | R16 | AC25, AC26 | 1 |
| A wait stays unspent, and a decision stays with its parent | R17, R18 | AC27, AC28 | 1 |
| The read is cheap, and tested on macOS and Linux without an API key | R20, R21, R23 | AC31, AC32, AC33 | 1 |
| Destroy, reset, cleanup and retire keep the folder | R10, R11 | AC14, AC16, AC17 | 2 |
| Force never deletes under a holder, and says what it can't tell | R12 | AC18, AC19, AC20, AC34, AC37 | 2 |
| Stop doesn't say "already stopped" | R13 | AC21 | 3 |
| Decide, open and an unfinished decision respect a hold | R24 | AC35 | changed separately |
| Each refusal says who has it and whether force helps | R9 | AC29 | 1, 2, 3 |
| After release it's an ordinary session | R19 | AC30 | 1, 2, 3 |
| Removals are tested against a free twin | R22 | AC14, AC18 | 1, 2 |
