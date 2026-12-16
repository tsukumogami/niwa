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

An identified dispatcher session adds a grant it holds to its direct child; self-change, non-child, past-ceiling, past-changer and past-dispatcher are refused in order with nothing written and no retask, and a grantless child's `dispatch --grant merge-pr` succeeds only after merge-pr is added. (PRD criteria R7, R8, R9, R10, R11, R12, R13.)

### Step 4: A busy or held session keeps its notice pending until the next niwa wake

A change to a busy session exits 0 with `notice pending`, and the next retask, watch or resume delivers the folded notice exactly once, including after a model switch. (PRD criteria R21, R22, R23, R24.)

### Step 5: Destroy and resume keep the authority and its history

Resume and reset restore the record from the root copy, pending notice included, a malformed root copy restores nothing with a warning, and the guide's never-rewritten statements name the exception, with a `@critical` scenario for widen, destroy and resume. (PRD criteria R18, R22, R26.)

### Step 6: An older niwa reads a changed record as no wider, and the record stays within its size limit

A niwa from the release before this feature reads any changed record as holding no more than the new niwa at the same level, survives that release's rewrite unchanged, and a change that would push the record past its size limit is refused, with the guide's mixed-version note. The frozen-reader test removes one authority granted at dispatch and one granted by the root share. (PRD criteria R15, R16, R17a, R30.)

### Step 7: `niwa authority check` says since when each authority is held and names the gate table's fixed denies

`check --json` carries the time each held authority and the level last changed (the history, else the dispatch time), and lists under each point the gate operations it covers, reporting one the `[gate]` table maps to `deny` as refused in the gate's own words and the whole point refused only when every operation is denied; the only gate change exports its reason text, and the guide says how a partly denied point reads. (PRD criteria R25a, R25b, R26; tsukumogami/niwa#1046.)

## Implementation Sequence

The steps run in order in one pull request. Step 6's older-reader tests can
be written beside step 3 or 4 once step 1's record shape is fixed, since they
read the record and touch no command code. Step 7's gate-deny half reads only
the gate table, so it can be written beside any step after step 1; its
since-when half needs step 1's history.
