---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-registered-sessions.md
milestone: "registered sessions"
step_count: 6
---

# PLAN: registered-sessions

## Status

Active

## Scope Summary

This plan builds `docs/designs/DESIGN-registered-sessions.md`. A program that runs Claude
Code sessions itself registers each one with niwa. From then on niwa keeps the session's
folder and calls it held, whether or not anything runs, until `niwa sessions unregister`
clears the hold.

It starts after the three steps of `docs/plans/PLAN-niwa-held-sessions.md` are on main. It
extends the answer, the word list and the refusals they bring, and the removal pass they get
from tsukumogami/niwa#1653.

The caller rule of tsukumogami/niwa#1723 comes next, after tsukumogami/niwa#1653. It says that a
call is the person's unless niwa detects an agent's session behind it, and it makes the code that
finds the caller usable from the library. Steps 1, 3, 4 and 5 use both.

One thing is still open: the koto anchor a registration should open. No step waits for it. The
merge does wait for one check. The build is one pull request, and whatever is on main goes into
the next release. So it doesn't merge before someone has checked on a real Claude Code that
niwa's gate hook runs in a session a program starts.

## Decomposition Strategy

Walking skeleton. Step 1 takes one session through the whole path: the shell command writes
the hold and the four records, the listing shows the session as held, `niwa reap` keeps its
folder with nothing running, and a person's clear lets the next reap remove it. It crosses the
new marker file, held sessions' answer, the listing, the removal pass and the gate. It accepts
only the simplest call, a first registration on an instance niwa has no session for, so the
harder cases can't go wrong quietly while they aren't built.

Step 2 makes every other command and pass respect the hold. Step 3 is what happens when a call
is repeated, interrupted or mistaken. Step 4 guards the clear, step 5 gives programs the same two calls in Go and adds the mode report to both, and step 6 proves the promise for an older niwa and finishes the guide.

It's one pull request. A niwa that can write a hold and doesn't respect it everywhere would
break its promise, so nothing here is safe to release before step 4, and nothing is of use to a
program written in Go before step 5.

Each test that a folder is kept has a twin that differs only in having no hold, and the same
command has to remove or remake the twin. The twin is registered the same way, and the test
then deletes its hold file, so the two have the same records. Both instances have the pending
marker the prepare call leaves, written by the test, since a pass removes no other kind. A stand-in process that writes its own
process record plays the session. No test needs an Anthropic API key or a real Claude Code.
Tests and guide text go in the step whose behavior they cover.

## Steps

### Step 1: a session registered from the shell keeps its folder with nothing running, until a person clears it

**Goal**: After `niwa sessions register`, `niwa sessions` shows the session as held by its program and `niwa reap` keeps its folder though no process runs. After `niwa sessions unregister`, the next reap removes it. This crosses the hold's file, the session's records, held sessions' answer, the listing, the removal pass and the gate, on one new instance with pushed work and its unregistered twin.

**Acceptance Criteria**:

- [ ] `niwa sessions register` on an instance niwa has no session for succeeds, and its `--json` document gives the session, the dispatch id, the program, the copy, the time, and `running` as `no`. An instance that already has a session, a hold, or an authority record, lineage entry, launch record or session mapping is refused with `instance-in-use`; step 3 gives another program's hold its own word. A session id that is held in or mapped to another instance, or is on Claude Code's background list, is refused with `session-id-in-use`. Any id is refused with `state-unknown` when niwa can't read what would tell. A background list that isn't there is an empty one: a first registration succeeds without it, and without the process records too, where `running` is `unknown`. A name with a space is refused with `holder-name-invalid`. Nothing on disk changes. Step 3 handles repeats and the other refusals.
- [ ] The first line of `.niwa/dispatch-retain` reads as the design's sentence with the program and copy in it, and the file is mode 0600 and under 1,024 bytes with both names at 64 characters.
- [ ] A session registered in a `niwa create` instance and then cleared, resumed and finished keeps its folder through a reap, with its work pushed and past the age a reap removes at. The session has left Claude Code's list by then. The clear doesn't say that a pass may remove the folder, and the same reap removes a twin put through the same steps whose instance had the prepare call's marker (AC29). For this, `niwa resume` keeps the mapping's `Ephemeral` value, and it and `niwa retask` accept an instance name that isn't a dispatch's while the instance is there. When a person has deleted that folder instead, resume refuses under the lock before it restores anything, and retask's refusal doesn't say that resume restores it.
- [ ] With nothing running, `niwa sessions` prints the program, the copy, the start of the hold and the command that clears it. `--json` has state `yes`, reason `open-elsewhere`, source `registered` and the `registration` object, and the instance's `niwa list --json` record has the same `open_elsewhere` object. The same is true with the clock a year on, and the process id and its start are there too while a stand-in runs. Two copies of one program, each with a session in the workspace, are listed side by side with their own copy (AC8).
- [ ] With the clock a year on, `niwa reap`, `--verdict-only` and the pass before a dispatch keep the registered folder, giving `open-elsewhere` and the program as the reason, and remove its unregistered twin, or judge it removable (AC9, for the passes).
- [ ] When a registration finishes between the first check of a reap, or of the pass before a dispatch, and its delete, the folder stays (AC26, for the passes).
- [ ] A folder whose hold is damaged in any of the five ways is kept by reap, and `niwa sessions` says held and names the file. The five are a bad program line, a file cut off after its first line, one cut off after two, one over 1,024 bytes and one that can't be opened (AC15, for reap and the listing).
- [ ] The dispatch id in the answer is the one in `niwa list --json` and `niwa lineage list --json`, and after a clear and a `niwa resume` it's the same id with one lineage entry (AC20; step 3 adds the second registration).
- [ ] Inside the registered session `niwa authority check` answers bound with that id, no named grant and the level `strict`, where the workspace's level is `autonomous` and the call named no grant. The gate denies a guarded command and logs it with that id. The record withholds dispatching and holds no tool server, so `niwa dispatch` run in its instance is refused. In a session niwa has no record of, neither the check nor the gate gives the id (AC22, for a call that names no grant; step 3 adds the grant).
- [ ] Every answer says that no koto anchor was opened, with koto installed and without it, and koto's store shows none before the session starts. For an instance the prepare call didn't make, it also says that the launch record has no launch settings (AC7).
- [ ] A registration run from an agent's shell records that session as the parent, and one with no agent detected records none, with a terminal and without one. The launch record names the program and copy, and says when there was no terminal or a process above the caller couldn't be read. A call that names the session it's made for is refused with `on-behalf-of-unsupported` and writes nothing (AC31; step 3 adds the repeat).
- [ ] The launch record has the machine's permission mode, or else the workspace's, or none, narrowed to that of a dispatch the call runs under, with a warning. `auto` and `dontAsk` are refused with `permission-mode-unsupported` and write no hold (AC32).
- [ ] `niwa sessions unregister` with the printed command clears the hold, says whose it was, since when, which records stay, that the next pass may remove the folder if its work is pushed, and that a program that wants to keep the session registers it again at once, and changes no other file, logs aside. It refuses a running session with `open-elsewhere` and one niwa can't tell about with `open-elsewhere-unknown`, whose text names `--unverified` once step 4 adds it, and refuses every agent's session with `session-context`, until step 4 lets the launching one through. The next reap removes the folder when its work is pushed and keeps it, for the ordinary reason, when it isn't. For the kept one, `niwa resume` then starts the session from the launch record registering wrote: the stand-in for Claude Code records one launch, with that session's id, the permission mode on record, and every tool server the instance approves disabled. That session has a transcript, so no sweep takes its launch record first (AC18, for the shell command).
- [ ] `docs/guides/registered-sessions.md` tells a person who finds a held folder what holds it and how to clear it, and says that neither name may be a credential.

**Check**: Run `make test-functional-critical` with a new `@critical` scenario. It makes two instances with pushed work and the prepare call's pending marker, registers a session in each with `niwa sessions register`, then deletes the second's hold file. `niwa sessions` prints the program and the clearing command for the first only. With both past the age a reap removes at, `niwa reap` removes the second folder and keeps the first, giving `open-elsewhere`. The scenario runs the printed `niwa sessions unregister` command, and the next `niwa reap` removes the first folder.

**Dependencies**: None

**Files**: `internal/hold`, `internal/registration`, `internal/sessionhold`, `internal/sessionlist`, `internal/clidoc`, `internal/removal/hold.go`, `internal/removalpass`, `internal/workspace`, `internal/callerplace`, `internal/attribution`, `internal/modecap`, `internal/cli/sessions_register.go`, `internal/cli/sessions_cmd.go`, `internal/cli/list.go`, `internal/cli/resume.go`, `internal/cli/retask.go`, `internal/cli/dispatch.go`, `internal/cli/pass_trim.go`, `internal/cli/pass_over.go`, `internal/cli/verdict_over.go`, `docs/guides/registered-sessions.md`, `docs/guides/program-results.md`, `CLAUDE.md`

### Step 2: every command and pass leaves a registered session alone, force included, running or not

**Goal**: Whatever a person types or niwa does by itself, a registered session keeps its folder, its build trees, its hook-made worktrees and its launch record, and nothing starts, stops or wakes it. Each refusal says who holds it and how to clear the hold.

**Acceptance Criteria**:

- [ ] Unforced `niwa destroy`, `cleanup`, `reset` and `retire` refuse a registered session with nothing running, and remove or remake its twin. A refused `retire` leaves no mark. `destroy --workspace` refuses a workspace with one registered session and removes a second workspace without one (AC9).
- [ ] `destroy --force`, `reset --force` and `cleanup --discard-unpushed` refuse a registered folder while the session runs, while it doesn't, and when niwa can't tell. A running process is alive afterwards. Each goes ahead on a twin with nothing running. No twin is tested for the other two states, since held sessions' own rules apply there. Once the hold is cleared, `destroy`, `cleanup`, `reset` and `retire` without force go ahead (AC12).
- [ ] When a registration finishes between the first check of `destroy`, `destroy --workspace`, `cleanup`, `reset` or `retire` and its delete, the folder stays (AC26, for the commands).
- [ ] `stop`, `resume`, `retask` and `retask --interrupt` are refused, and start and signal no process, while the session runs, while it doesn't, and with the process records unreadable. `niwa workspace retry` is refused and changes no file while the session runs and with the records unreadable, and goes ahead when it doesn't run (AC10).
- [ ] A refused removal's text for a registration names `niwa sessions unregister` and doesn't tell a person to delete the file.
- [ ] Each of these refusals gives the program, the copy, the start of the hold, whether the session runs, the process when it does, and the clearing command. In JSON they carry the `registration` object and `force_overrides: false` (AC27).
- [ ] In a workspace whose limits allow both, one `niwa authority change` adds `close-issue` and moves the level to `autonomous`. It succeeds, starts and signals no process, and reports its notice as pending. The next `gh issue close` is allowed, and denied again once `close-issue` is removed. `niwa mode set` records the mode as it does today. `niwa apply` and `niwa discard` work as they do today, and `niwa destroy` still refuses afterwards (AC11).
- [ ] A reap leaves a registered session's idle build tree, its hook-made worktree and its launch record, though that record is over an hour old and there is no transcript. The twin has unpushed work, so reap keeps its folder and removes the build tree and the worktree inside it. The launch record of a twin with no transcript goes too. The build tree is tested both for a unit this reap just judged and kept and for one that was already stopped (AC13).
- [ ] The wake pass leaves a registered session's wait unspent and wakes the twin's. The watcher records the session as open elsewhere. A worker whose parent it is waits past the missing-parent time with its question still addressed to it, and the twin's worker is treated as orphaned. For the worker cases, both parents are sessions niwa dispatched. Each started its worker, then finished and left Claude Code's background list. The test then writes the first one's hold file itself, since registering an instance that already has a session comes with step 3 (AC14).
- [ ] Each of the five damaged holds refuses every removal above, forced ones included, and refuses `resume` and `retask`. A hold with an extra line niwa doesn't know reads as if the line weren't there (AC15).
- [ ] The one-line hold `niwa dispatch` writes keeps its folder as today and isn't shown as a registration (AC16, for removals and the listing).
- [ ] The guide has the table of what each command and pass does with a registered session.

**Check**: Run `make test-functional-critical` with a new `@critical` scenario. With a session registered and nothing running, `niwa destroy --force` exits with a refusal that names the program and `niwa sessions unregister`, and the folder is there. `niwa resume` refuses and the stand-in for Claude Code records no launch. The same `niwa destroy --force` on the twin removes it. After `niwa sessions unregister`, `niwa destroy` removes the first folder.

**Dependencies**: Step 1

**Files**: `internal/removal`, `internal/removalpass`, `internal/cli/destroy.go`, `internal/cli/destroy_root.go`, `internal/cli/hand_refusal.go`, `internal/cli/launch_records.go`, `internal/cli/reset.go`, `internal/cli/cleanup.go`, `internal/cli/retire.go`, `internal/cli/stop.go`, `internal/cli/resume.go`, `internal/cli/retask.go`, `internal/cli/reap_worktrees.go`, `internal/cli/authority_change.go`, `internal/cli/observe.go`, `internal/cli/observe_orphan.go`, `internal/cli/wake_hooks.go`, `internal/cli/workspace_retry.go`, `internal/observe/orphan.go`, `docs/guides/registered-sessions.md`, `docs/guides/held-sessions.md`

### Step 3: a registration that was cut short, repeated or mistaken never loses a folder or a grant

Repeating a call finishes one that stopped after any write and keeps the dispatch id and any changed grant. Each case in the design's word table is refused without changing a record. Of two calls that register one session in two instances at once, one is refused and writes nothing. A session that Claude Code's background worker runs answers yes. A session dispatched with `--no-dispatch` that lost its workspace record still can't dispatch, and one dispatched with `--no-mcp-server` that lost its launch record still resumes with its servers disabled. A registration that can't read the instance's approved servers is an error that writes no hold. A call can name a grant: with no agent detected it's held to a person's limits, those of a dispatched instance it's made in included, with an agent's session detected to what that session may give, and an agent niwa can't match is refused one. A repeat leaves a recorded grant as it is, and one that finishes a call cut short before the grant was written records the grant it names, held to the recorded parent's too. The caller key in the prepare call's file lets the session's workers get what it may give, and without the file the answer says they get nothing. A session that names a grant for itself, from its shell or a hook, is refused, and one that names none gains nothing. A dispatch id in the instance's own files, or in the records of an earlier session whose instance had the same name, is never used. Records of the session that disagree on the id, another session's mapping that has it, and a record with it that can't be read or is from a later version are each an error that writes no hold. The file the prepare call leaves becomes the launch record when the pending marker is beside it, and one that can't be read or has the wrong mode or owner is an error that writes no hold (AC1's file, AC2, AC3, AC4, AC5, AC7, AC16, AC19, AC20, AC22, AC23, AC25, AC26, AC30, AC31, AC32). The tests write that file and marker themselves, in the design's format, so this step doesn't wait for tsukumogami/niwa#1711, whose prepare call will write them.

### Step 4: a hold is cleared by its program, the session that launched it or a person, never by another session or under a running one

`niwa sessions unregister` lets the launching session clear a hold where `niwa destroy` would let it remove that instance. It refuses the held session, every other session, one further up the line included, and an agent niwa can't match, whether the environment or only a process above shows the agent. With no agent detected it goes on, with no terminal and with a process above the caller that can't be read. It also refuses another program, another copy, one name without the other and a session with no registration, and clears a damaged hold by instance name. It takes a person's word with `--unverified` only when niwa can't tell, and refuses that flag from a launching session (AC6, AC17, AC24, where the test writes the hold a crash would leave). After such a clear, registering again still answers can't tell (AC3).

### Step 5: a Go program registers its sessions, reports their permission mode and clears them, with the shell command's answers

`RegisterSession` and `UnregisterSession` leave the same records and give the same answers and reason words as the shell commands, the grant and the caller rule included. Clearing differs: it needs both names, has no `--unverified`, and works from any agent's shell but the held session's own and that of an agent niwa can't match. The library's session listing carries the program and copy (AC1, and AC6, AC17, AC18, AC25, AC30, AC31 and AC32 for the Go call). The comment on `Running` says what `no` doesn't cover. `ReportSessionMode` and `niwa sessions report-mode` record a mode the program is about to use, and change nothing but the launch record's mode. `niwa authority check`, the gate, the limit on the session's workers and `niwa resume` follow it. A report from the held session, from an agent niwa can't match, for another program or copy, for a session with no registration, of `auto` or `dontAsk`, or of a mode wider than a limiting dispatch allows is refused and leaves the record as it was. The session's own dispatch isn't a limiting one (AC33).

### Step 6: a niwa from v0.67.15 on keeps a registered folder and tells a person what to do about it

A test runs the released binaries of v0.67.15 and of the last release before this one, their checksums checked, over a registered folder and its twin for reap, the pass before a dispatch and the unforced removals. The guide says whose act a call is and where registering differs from `niwa dispatch`, what a program does on yes, no and can't tell, that no means only that no live record on this machine names the session now, that a program saves a note before each start, looks for its leftover process before every later one, has only one running program for each copy id and ends its own process before it clears a hold, when a first start needs no answer and until when, what fixes each cause, which facts about Claude Code nobody has checked, what to do about `/clear`, which variables a program drops, that a program opened from an agent's shell counts as that agent's for as long as it runs, that a program starts its session in the instance's top folder, without `--bare` and with project settings loaded, or niwa's gate hook doesn't run, that it reports a permission mode before it changes to it and what niwa's record means when it doesn't, what v0.67.15 can still remove and what earlier releases do (AC21, AC28). The whole feature's tests pass with no API key and no real Claude Code (AC34).

## Implementation Sequence

Before step 1, the three steps of held sessions are on main, tsukumogami/niwa#1653 with them, and
then the caller rule of tsukumogami/niwa#1723. The steps then run in order. Step 4
needs step 1, and step 3 for its last test, so most of it can be built beside steps 2 and 3. Step 5 needs steps 3 and 4. The
release test in step 6 needs step 1 only.

The release that carries this is the first niwa that can write a hold, so all six steps ship in
it together. The names of the Go calls, the flags and the reason words can still change until
that release, if the programs that build on them object.

The design lists eight facts about Claude Code that nobody has checked. No step waits for
them, and no test here can show them. One has to be checked before the pull request
merges: that niwa's gate hook runs in a session a program starts. The others have to be checked
before a program relies on them.

The prepare call in tsukumogami/niwa#1711 is the only thing that will write the file step 3
reads. Until it's there, every real registration is of an instance it didn't make, with the
warning that says so.

One part is still open, and its answer can arrive at any time:

| Open | Until it's settled | Where an answer lands |
|---|---|---|
| The koto anchor: who passes the launching session's own, and what closes a new one when the session's start fails | registering opens none and says so | step 1's records and its criterion on the anchor |

Each requirement's result, and where it's met. The requirements also list
[the results this doesn't deliver yet](../prds/PRD-registered-sessions.md#results-this-doesnt-deliver-yet).

| Result | Requirement | Criteria | Step |
|---|---|---|---|
| One call registers a session, from Go or the shell | R1, R2 | AC1, AC2, AC5 | 1, 3, 5 |
| A crash or a repeated call loses nothing | R3, R4 | AC2, AC3, AC19, AC23 | 3 |
| A program learns whether its session runs, and what that answer doesn't cover | R25 | AC3, AC28 | 1, 3, 4, 6 |
| A mistaken call is refused and changes nothing | R5, R6 | AC2, AC3, AC4, AC5, AC16 | 1, 3 |
| A registration carries a grant within what its caller may give, and a session can't widen its own | R7 | AC22, AC23, AC25, AC28, AC30 | 1, 3, 5, 6 |
| A call is the person's unless niwa detects an agent's session, which is then the parent | R29 | AC6, AC25, AC28, AC31 | 1, 3, 4, 5, 6 |
| niwa knows the session's permission mode, and only its program reports a change | R30 | AC18, AC28, AC32, AC33 | 1, 3, 5, 6 |
| The record says how a registration came about | R31 | AC31 | 1, 3, 5 |
| What a registration leaves out is said | R8 | AC1, AC7, AC30 | 1, 3, 5 |
| A person's own folder is never a pass's to remove | R28 | AC29 | 1 |
| Held with or without a process, and shown with its program | R9, R10 | AC8, AC27 | 1, 2 |
| Every command and pass keeps the folder | R11 | AC8, AC9, AC10, AC11, AC13, AC14 | 1, 2 |
| Force never deletes a registered folder | R12 | AC12 | 2 |
| A damaged hold still holds | R13 | AC5, AC15, AC16 | 1, 2, 3 |
| One command clears a hold, with its checks | R14, R15, R16 | AC6, AC17, AC18, AC24, AC29 | 1, 4, 5 |
| Nothing else clears it | R17 | AC8, AC9, AC19 | 1, 3 |
| One dispatch id for the session, across a resume too | R18 | AC2, AC20, AC22 | 1, 3 |
| An older niwa keeps the folder and says why | R19, R24 | AC21, AC28 | 1, 6 |
| A later niwa can find the program | R20 | AC8, AC15 | 1, 2 |
| A grant change applies and its notice waits | R26 | AC11 | 2 |
| Registering, clearing and removing never cross | R27 | AC26 | 1, 2, 3 |
| Tests are paired and need no key | R21, R22 | AC9, AC12, AC13, AC14, AC21, AC34 | every step |
| Neither name is a secret | R23 | AC28 | 1, 6 |
