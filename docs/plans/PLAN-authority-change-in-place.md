---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-authority-change-in-place.md
milestone: "Changing a running session's authority in place"
step_count: 7
---

# PLAN: Changing a running session's authority in place

## Status

Active

## Scope Summary

A `niwa authority change` command that changes a running session's named
grants and level in place. The change is recorded with its history in the v1
authority record, the session is told through retask's core, and resume and
reset restore the record. The build adds `RewriteAuthorityRecord` exactly as
the peer dispatch design (tsukumogami/niwa#1007) specifies it, and builds on
the authority check and gate agreement work (tsukumogami/niwa#1004). The
peer rule lands later with the peer dispatch build.

## Decomposition Strategy

Walking skeleton. Step 1 has a person at a terminal add one authority to a
running session: the command places the caller, writes the record through the
rewrite helper with a `change` member and a re-projected top level,
`niwa authority check` reads the new grant, and retask's core wakes the same
session with a notice. That crosses every join the feature needs, and the
riskiest one, a record write followed by a wake, runs first on a real input.
Later steps add removal and level moves, the dispatcher as a caller and its
bounds, a pending notice for a busy session, restore across destroy, and the
older-reader guarantee, each carrying the guide text for the behaviour it
adds.

## Steps

### Step 1: A person adds an authority to a running session and the session is told

**Goal**: A person at a terminal runs `niwa authority change --session <id> --add close-issue` against an idle dispatched session that holds merge-pr. The command crosses caller placement, the rewrite helper, the record's new `change` member and projection, the live grant read, and retask's core, and the same session wakes with a notice naming its new authority.

**Acceptance Criteria**:

- [ ] The command exits 0 and prints `added close-issue` and `notice delivered`.
- [ ] `niwa authority check --session <id> --point close-issue` reports close-issue held afterwards, and `--point merge-pr` still reports merge-pr held.
- [ ] The session's next prompt names its roles, the authorities it now holds (merge-pr and close-issue) and its level, and the session id is unchanged.
- [ ] The record holds one history entry with `by` person, the time, and `added: [close-issue]`, and `niwa authority show --json` prints it.
- [ ] The notice is delivered once: a following `niwa retask` of the same session with no new change carries no notice, and the record's `change.noticed` equals the history length.
- [ ] A record nobody changed marshals byte-identical to its existing golden fixture.
- [ ] `workspace.RewriteAuthorityRecord` is the only writer of an authority record: dispatch's instance record and root copy and `niwa watch`'s review record go through its write path, and a guard test fails when any other code writes the record. A record carrying an unknown top-level member and an unknown member inside `change` keeps both byte for byte across two rewrites, a record of a later schema version is refused with nothing written, and the root copy is written before the instance copy.
- [ ] Run from inside an agent session with no caller key, the command exits 1 with reason `caller-unplaced`, the record is unchanged and no retask happens.

**Check**: A functional scenario dispatches a stub session with `--grant merge-pr`, runs the change as a person, then runs `niwa authority check --point close-issue`, retasks the stub once more with no change, and reads the stub's received prompt and the session id; the record golden test passes unchanged.

**Dependencies**: None

**Files**: `internal/workspace/authority_rewrite.go`, `internal/cli/dispatch.go`, `internal/cli/watch_authority.go`, `internal/authority/change.go`, `internal/authority/record.go`, `internal/authority/current.go`, `internal/cli/authority_change.go`, `internal/cli/retask.go`, `internal/clidoc/`, `docs/guides/program-results.md`, `test/functional/features/authority-change.feature`

### Step 2: Removing an authority and moving the level take effect and are listed

**Goal**: A person can remove an authority and raise or lower a session's level. A removal holds against every source, roles included, `niwa authority show` lists what the session holds now and every change with who made it and when, and the guide tells operators what a removal does and doesn't stop.

**Acceptance Criteria**:

- [ ] `--level autonomous` on a strict session exits 0 and `niwa authority check` then reports the session as the decider; `--level strict` changes it back to the person.
- [ ] `--remove merge-pr` exits 0, prints a line containing "doesn't cancel an action the session already started", and the next `niwa authority check` for merge-pr answers not held.
- [ ] An authority granted through a role and then removed stays not held after the workspace config gives it to another role the session holds.
- [ ] `niwa authority show` lists the held set and each change in order with who and when; `--json` carries the same entries.
- [ ] A request that changes nothing exits 0 with `no change`, appends no history entry and retasks nothing.
- [ ] The authority-grants guide's section on changing a running session says a removal doesn't recall an action the session already queued or started.

**Check**: A functional scenario on one dispatched stub session raises and lowers the level and reads the check's decider each time, removes merge-pr and sees the next merge-pr check refused, edits the config to move the authority to a second role, and reads `niwa authority show` listing both changes; the guide section is read for the removal statement.

**Dependencies**: Step 1

**Files**: `internal/authority/change.go`, `internal/authority/current.go`, `internal/cli/grant_resolve.go`, `internal/cli/authority.go`, `docs/guides/authority-grants.md`

### Step 3: A dispatcher changes its own child within what it holds, and every other caller is refused

**Goal**: An identified dispatcher session can add an authority it holds to its own direct child and narrow it, while a session changing itself, a session changing a target it didn't dispatch, and any change past the workspace ceiling, past what the changer holds or past what the target's dispatcher holds are refused in a fixed order, with nothing written and no retask. A person's change gains the ceiling and target's-dispatcher bounds too.

**Acceptance Criteria**:

- [ ] A session dispatched with `--grant merge-pr,close-issue` (or holding them by role) runs `niwa authority change --session <child> --add close-issue` against a direct child holding merge-pr only; it exits 0, the child's `niwa authority check --point close-issue` reports it held, and the history entry's `by` is a session naming the dispatcher's session id and dispatch id.
- [ ] A grantless child's `niwa dispatch --grant merge-pr` is refused before the change and succeeds after its dispatcher (or a person) adds merge-pr to it, with no other step in between.
- [ ] A session targeting itself is refused `self-change` (adding and removing alike); a session targeting a grandchild or a session another dispatcher started is refused `not-dispatcher`. The target's parent dispatch id is read from its launch record under the workspace root, not from the target's instance copy.
- [ ] An addition outside the effective grant ceiling, or a level wider than the level ceiling, is refused `past-ceiling` for a person and a dispatcher alike; the detail names the authority or level and the ceiling's source.
- [ ] A dispatcher adding an authority it doesn't hold, or setting a level wider than its own, is refused `past-changer`; removing and narrowing are never refused by this bound.
- [ ] A person adding an authority the target's dispatcher doesn't hold, or a level wider than that dispatcher's, is refused `past-dispatcher` with the dispatcher's session id in the detail; a parentless target is bounded by its root share instead.
- [ ] A request failing several checks reports the first in the order usage, target, caller (self-change, not-dispatcher), ceiling, changer, target's dispatcher: a dispatcher adding past what it and the target's dispatcher hold gets `past-changer`. A no-op request runs after the caller checks and before the bounds, so it exits 0 `no change` and is never refused by a bound.
- [ ] Every refusal exits 1 (usage still exits 2), writes neither record copy (byte-identical before and after), adds no history entry and retasks nothing; `--json` prints a `niwa.refusal/v1` document with the reason word, and `internal/clidoc` and `docs/guides/program-results.md` list the new words.
- [ ] Removing an authority the session doesn't hold, one the ceiling excludes included, exits 0 `no change` and appends no history entry; adding one the ceiling excludes is refused `past-ceiling`, never recorded.
- [ ] An unidentified agent or undecided caller is still refused `caller-unplaced`.

**Check**: A functional scenario dispatches a parent session with merge-pr and close-issue and a child with merge-pr, has the parent add close-issue to the child and reads the child's check; then runs the self-change, not-dispatcher (a sibling's child), past-ceiling, past-changer and past-dispatcher cases, comparing both record copies byte for byte and confirming no wake after each; and has a grantless child's `dispatch --grant merge-pr` refused, then accepted after the add. Unit tests cover the refusal order and the no-op-before-bounds rule.

**Dependencies**: Step 2

**Files**: `internal/cli/authority_change.go`, `internal/cli/grant_resolve.go`, `internal/authority/change.go`, `internal/clidoc/reasons.go`, `docs/guides/authority-grants.md`, `docs/guides/program-results.md`, `test/functional/features/authority-change-dispatcher.feature`

**Notes from step 2**: `authority.Apply` doesn't bound anything; its comment says the caller bounds additions and level moves, so the bounds belong in the CLI's rewrite function, against the record read under the lock, before `Apply`. The CLI already loads the policy and computes the live held set with `grantResolver` before calling `Apply` (passed as `ChangeRequest.Held`); the changer's and the target's dispatcher's grants can be read the same way (`grantResolver.held`). Two advisories left for this step: an add or remove of an authority the ceiling already excludes is recorded rather than refused or treated as no change, and `authority_change.go` refuses every non-person caller with `caller-unplaced` today (the guard comment around line 221 names this step as the one that lifts it). A removal is never bounded, so a removal of an authority outside the ceiling should not become `past-ceiling`.

### Step 4: A busy or held session keeps its notice pending until the next niwa wake

**Goal**: A change to a session that can't be told now (busy mid-turn, held for a person, or any other retask refusal) exits 0 with `notice pending: <word>`, and the next niwa wake of that session delivers one folded notice of every pending change, in order, exactly once. That wake can be `niwa retask`, a `niwa watch` or observer wake, or `niwa resume`. A worker whose model was switched after launch is told like any other.

**Acceptance Criteria**:

- [ ] A change to a busy session (a worker mid-turn, refused by retask as busy) exits 0 and prints `notice pending:` with retask's busy word; `--json` carries notice state `pending` with that word. `niwa authority check` answers from the new authority at once. The record's `change.noticed` is unchanged.
- [ ] A second change while the session stays busy is also `pending`. The next wake's message carries one notice that lists both changes in order and names the authority held after the second.
- [ ] A change to a session held for a person (an open question, a block record or another retask refusal word) is `pending` with that word, and stops nothing it would otherwise not stop.
- [ ] `niwa resume` of a session with a pending notice puts that notice ahead of its resume prompt, advances `change.noticed` in both record copies, and a later retask or resume doesn't repeat it. Today only the retask core (retask, watch, observer and authority change's own wake) takes a notice, through `takeNotice` in `internal/cli/retask_notice.go`; resume must take it the same way, under the record lock, and roll it back if the launch fails.
- [ ] A plain `niwa retask` of a session with a pending notice carries the notice ahead of its prompt, and one with nothing pending reads no config and carries none, as it does today.
- [ ] A worker whose model was switched after launch (its saved options carry another `--model`) is woken by the change, and the notice is `delivered`; nothing in the authority change path refuses it as options drift.
- [ ] A wake that doesn't deliver (a failed launch, a refused wake) leaves the notice pending; a delivered notice is never delivered again.

**Check**: A functional scenario changes a busy worker's authority twice. It sees both changes reported `pending` with the busy word and `check` answering from the new authority, then releases and resumes the worker and finds one notice listing both changes in order. A retask after that carries no notice. A second scenario switches a worker's model after launch, changes its authority and sees `notice delivered`. A third holds a session for a person and sees `pending` with that word, and the next retask delivers it. Unit tests cover resume's notice step, including the rollback on a failed launch.

**Dependencies**: Step 3

**Files**: `internal/cli/resume.go`, `internal/cli/retask_notice.go`, `internal/cli/retask.go`, `internal/cli/authority_change.go`, `docs/guides/authority-grants.md`, `docs/guides/ephemeral-session-instances.md`, `test/functional/features/authority-change-notice.feature`

**Notes from step 3**: A dispatcher session can now change its own child (caller key, parent read from the workspace root's copy), so a scenario here can change a session either as a person at a terminal or as its dispatcher. The functional steps in `test/functional/authority_change_dispatcher_steps_test.go` bind a caller key to a kept dispatch and run a change as that session. Every refusal of the change itself still wakes nothing, so the notice paths here start only after a change is recorded. The dispatch fake claude is now installed by rename, which fixes the intermittent "text file busy" a scenario hit when it installed the fake claude twice.

### Step 5: Destroy and resume keep the authority and its history

**Goal**: An instance's authority record survives destroy, resume and reset. When `niwa resume` restores a destroyed instance, or `niwa reset` recreates one, the instance's record is written back from the root copy under `.niwa` with every change and its history kept, a pending notice included. A malformed root copy restores nothing and prints a warning, and the session runs without a record rather than with a guessed one. The guide's statements that a record is never rewritten name this restore and the change as the only exceptions.

**Acceptance Criteria**:

- [ ] `niwa resume` of a destroyed instance writes the instance's authority record from the root copy before the launch. The restored record carries the widened authority, every `change` entry in order and the same `change.noticed`. `niwa authority check` inside the restored instance answers from the changed authority.
- [ ] The restore runs before resume's notice step (added in step 4, `takeAuthorityNotice` in `internal/cli/retask_notice.go`), so a notice pending at destroy goes ahead of the resume prompt once, and `change.noticed` advances in both copies. The rollback of a failed launch leaves the notice pending in the root copy.
- [ ] The restored instance copy is byte-identical to the root copy, including a top-level member and a member inside `change` that this niwa doesn't know.
- [ ] `niwa reset` of an instance with an authority record writes the record back from the root copy after the recreate, with the same history.
- [ ] A malformed or unreadable root copy restores nothing: resume and reset print one warning naming the dispatch, write no instance record and don't refuse. A dispatch with no root copy (dispatched before records existed) gets no record and no warning.
- [ ] The restore writes through the record lock (`workspace.RewriteAuthorityRecord` or a write under `AuthorityLockPath`). It never refuses a record of a later schema version silently: that case warns like a malformed copy.
- [ ] `docs/guides/authority-grants.md` and `docs/guides/ephemeral-session-instances.md`: every statement that the record is never rewritten names `niwa authority change` and the restore as the exceptions, and the resume and reset sections say the record and its history come back from the root copy.

**Check**: A `@critical` functional scenario dispatches a worker, widens its authority with `niwa authority change` while it is busy (so the notice is pending), destroys the instance and resumes it with a prompt. It finds the restored record holding the change and its history, `niwa authority check` answering from the widened authority, and the resume prompt carrying one notice ahead of the prompt, with nothing owed after. A second scenario resets an instance after a change and finds the history kept. A third corrupts the root copy, resumes, and sees the warning and no instance record. Unit tests cover the restore order relative to the notice step and the malformed-copy warning.

**Dependencies**: Step 4

**Files**: `internal/cli/resume.go`, `internal/cli/reset.go`, `internal/workspace/authority_record.go`, `internal/workspace/authority_rewrite.go`, `docs/guides/authority-grants.md`, `docs/guides/ephemeral-session-instances.md`, `test/functional/features/authority-change-restore.feature`

**Notes from step 4**: Resume now takes a pending notice right after its `rollback` closure (the restore block calls `provisionInstanceNamedFunc` just before it), gated on `authorityNoticePending`, a lock-free read of the root copy, so a dispatch with no record warns nothing. Every later failure calls `undoLaunch`, which puts `noticed` back before `rollback` destroys a restored instance. Neither resume nor reset writes the instance record from the root copy today, so the restore has to be placed between provisioning and that notice step. `RewriteAuthorityRecord` reads only the root copy and writes the instance copy when an instance path is given, so it can serve as the restore write. The functional steps in `test/functional/authority_change_notice_steps_test.go` already make a worker busy, release it, and resume it by instance name with a prompt; a destroy step has to be added.

### Step 6: An older niwa reads a changed record as no wider, and the record stays within its size limit

**Goal**: A niwa from the release before this feature reads any record this niwa changed as valid and as holding no more than the new niwa at the same level, and its rewrite of such a record keeps the change state and history. A change that would take the record past the 65,536-byte limit every reader enforces is refused before anything is written. The guide states how a host running both builds behaves. (PRD criteria R15, R16, R17a, R30.)

**Acceptance Criteria**:

- [ ] A reader frozen at the release before this feature (its `ParseRecord` and `CurrentGrant` copied into a test package, with the commit or tag it was copied from named in a comment) reads records the new `Apply` and projection produce, under random sequences of additions, removals and level moves and under later policies, as valid (never malformed), holding a subset of what the new reader holds, at the same level.
- [ ] The frozen reader's case set includes removing one authority granted at dispatch (`--grant`) and one granted by the root share; after either removal the older reader holds neither. It also includes an authority removed and then added back, which the older reader holds again only as a `dispatch` source, never wider than the new reader.
- [ ] An older-build rewrite of a changed record (the frozen code's parse and re-marshal path, run twice) keeps the `change` member, its history, `dropped` and `noticed` byte for byte.
- [ ] A record holding 32 history entries, each with a 200-character reason and the widest who/what an entry can carry, encodes under `authority.MaxRecordBytes`; `check` and `show --json` read it without error.
- [ ] A change whose merged record would exceed `authority.MaxRecordBytes` (for example a hand-padded unknown member near the limit) is refused with `target-unusable`, exits 1, writes neither copy, adds no history entry and wakes nothing.
- [ ] Golden record fixtures for a dispatch nobody changes pass unchanged, and an unchanged session's record carries no `change` member.
- [ ] Restored records (step 5's `RestoreAuthorityRecord`) are covered by the same frozen-reader check, since the restore copies the root copy's bytes unchanged.
- [ ] `docs/guides/authority-grants.md` has a mixed-version note: an older niwa on the same host reads a changed session as holding the same or less (after any removal, no role authority until every niwa is updated), sees additions as `dispatch` sources and the level as from `change`, shows no history, and keeps the record intact when it rewrites it; and the size limit and its refusal word.

**Check**: Unit tests in `internal/authority` run the frozen reader against generated change sequences, including the removals and the re-add above, and pass; a size test builds the 32-entry worst case and a padded record and shows the first fits and the change against the second is refused with `target-unusable` and nothing written. The golden fixtures pass unchanged. The guide's mixed-version note is present.

**Dependencies**: Step 5

**Files**: `internal/authority/compat_test.go`, `internal/authority/testdata/` (the frozen reader), `internal/authority/change.go`, `internal/workspace/authority_rewrite.go`, `internal/workspace/authority_rewrite_test.go`, `internal/cli/authority_change.go`, `internal/cli/authority_change_test.go`, `docs/guides/authority-grants.md`

**Notes from step 5**: `workspace.RestoreAuthorityRecord` (in `internal/workspace/authority_rewrite.go`) copies the root copy's bytes unchanged into the instance under the record lock, so any record the frozen reader accepts at the root it also accepts in a restored instance; it is on the writer-guard allow list. `RewriteAuthorityRecord` already refuses a merged record past `authority.MaxRecordBytes`; this step pins that with a test through the change command and the refusal word. The restore re-implements the rewrite's root-copy checks (parse, later-version, dispatch match) inline; a shared validator was suggested as advisory in review and left for a later change.

### Step 7: `niwa authority check` says since when each authority is held and names the gate table's fixed denies

**Goal**: `check --json` carries the time each held authority and the level last changed, and lists under each point the gate operations it covers, reporting one the `[gate]` table maps to `deny` as refused in the gate's own words. The whole point reads as refused only when every one of its operations is denied. The only change allowed in `internal/gate` is exporting its fixed-reason function (`fixedReason` in `internal/gate/reasons.go`); anything else in the gate's decision path is out of the step. The guide says how a partly denied point reads. (PRD criteria R25a, R25b, R26; tsukumogami/niwa#1046.)

**Acceptance Criteria**:

- [ ] Each held authority in a bound `check --json` answer carries a since-when time: the time of the newest history entry that added it, or the record's dispatch time when no history entry did. The level carries the time of the newest history entry that moved it, else the dispatch time. An authority removed and then added back reads from the re-add's time.
- [ ] Once the history has been trimmed (the `change` member's `dropped` above zero) and no kept entry names an authority, its time reads as at or before the oldest kept entry rather than as the dispatch time, and the document says so in a field a program can read.
- [ ] A record with no `change` member (a session nobody changed, and every record v0.56.0 wrote) gives the dispatch time for every held authority and the level, and its answer is otherwise unchanged from before this step.
- [ ] Under each point, `check --json` lists the gate operations the point covers. An operation the `[gate]` table maps to `deny` is reported as refused, with the reason text the gate itself prints (the exported fixed-reason function), never a re-worded copy.
- [ ] A point with some operations denied and some not keeps its held answer and lists the denied ones. A point whose every operation is denied reads as refused.
- [ ] The text form of `check` shows the same facts in one line per point.
- [ ] `internal/gate`'s only change is the export of the fixed-reason function; its decision code and every gate test are unchanged. A test compares the reason `check` prints for a denied operation with the reason `niwa gate hook` prints for the same operation under the same table.
- [ ] `check` reads the `[gate]` table through the same loader the gate uses. When the table is missing it lists no denies. When the table is invalid, `check` answers as before and says the gate table couldn't be read, rather than failing.
- [ ] Records changed through step 6's tests (the widest 32-entry history, and a restored record) give since-when times for every held authority, and the frozen v0.56.0 reader under `internal/authority/testdata/v0560` still reads them, unchanged by this step.
- [ ] `docs/guides/authority-grants.md` describes the since-when fields and how a partly denied point reads, and the `niwa.authority.check` document's versioning note covers the new fields.

**Check**: Unit tests in `internal/authority` and `internal/cli` cover the since-when times (no change, an addition, a level move, a removal and re-add, and a trimmed history), a point with one operation denied and one with every operation denied, and the reason match against `niwa gate hook`. `git diff` on `internal/gate` shows only the export and its callers. The frozen-reader tests from step 6 pass unchanged. The guide's notes are present. Unit tests only.

**Dependencies**: Step 6

**Files**: `internal/authority/check.go` (since-when fields on the check document), `internal/cli/authority_check.go` (composing the gate table's denies per point: `internal/gate` imports `internal/authority`, so the join happens in `cli`, not in `authority`), `internal/gate/reasons.go` (export only), tests beside each, `docs/guides/authority-grants.md`.

## Implementation Sequence

The steps run in order in one pull request. Step 6's older-reader tests can
be written beside step 3 or 4 once step 1's record shape is fixed, since they
read the record and touch no command code. Step 7's gate-deny half reads only
the gate table, so it can be written beside any step after step 1; its
since-when half needs step 1's history.
