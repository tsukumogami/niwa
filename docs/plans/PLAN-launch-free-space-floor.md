---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-launch-free-space-floor.md
milestone: "A launch under the free-space floor is refused"
step_count: 9
---

# PLAN: A launch under the free-space floor is refused

## Status

Active

## Scope Summary

This plan adds an admission check to the launch path of `niwa dispatch` and `niwa create`. The check reads free disk on the volume that holds the workspace root and refuses the launch, with a reason and a way out, when free space is under a per-machine floor (15 GiB by default). It also fixes what the other provisioning paths do under the floor: `niwa watch` staging defers, the SessionStart provisioner warns and still provisions, and resume, reset and init are never refused.

The check deletes nothing and leaves `niwa reap` unchanged. Every refusal, bypass under the floor, defer and warning leaves a line in one machine-local record. There's no ban on the bypass, and an automatic restore is never refused, held or deferred.

## Decomposition Strategy

Walking skeleton. Step 1 makes `niwa dispatch` refuse under a machine-set floor, end to end, on the real disk reading: the machine setting, the shared statfs reading, the admission check, the call after the opportunistic reap and the refusal on stderr, before anything is created. A functional scenario forces the refusal with a floor larger than any test disk (`disk_floor_gib = 1000000`), so no fake reading is needed.

Each later step adds one visible answer on top of that path. The refusal grows a way out and a bypass, the settings widen to the workspace level, the off switch and a failed read, and then each remaining entry point gets its answer: create refuses, watch staging defers, the SessionStart provisioner warns. The machine-local record comes once every event it records exists, and the plan closes with the paths that are never refused and the guide.

## Steps

### Step 1: niwa dispatch under a machine floor is refused before anything is created

**Goal**: Someone running `niwa dispatch` on a machine whose free disk is under the launch floor gets a refusal and no new instance, instead of a launch that may fail partway. The floor comes from the built-in 15 GiB default or from `[global.admission] disk_floor_gib` in the machine config. The reading is taken from the volume holding the workspace root, through a statfs helper that the mirror's free-space check also uses, and the check runs after the opportunistic reap.

**Acceptance Criteria**:

- [ ] With `[global.admission] disk_floor_gib = 1000000` in the machine config, `niwa dispatch "x"` exits non-zero and stderr opens with: `niwa: refused: free disk is under this machine's launch floor; nothing was created`
- [ ] The refusal's next lines name the resource (`disk, volume holding <workspace root>`), the reading (`N.N GiB available`, one decimal) and the floor with its level, `machine` here and `built-in default` when no floor is set
- [ ] The reading in the refusal is within 0.1 GiB of the `Available` column of `df -k <workspace root>` taken at the same time
- [ ] After a refused dispatch, `niwa list` shows no new instance and no new instance directory exists under the workspace root
- [ ] With no floor set and more than 15 GiB free, `niwa dispatch` behaves as before and prints no admission output on stderr or stdout
- [ ] The mirror's free-space check before seeding still passes and fails as it did, now reading free space through the shared helper
- [ ] A functional scenario sets `disk_floor_gib = 1000000` and asserts the non-zero exit, the opening refusal line and the absence of a new instance

**Check**: In a scratch workspace, with a niwa built from this branch, add `[global.admission]` and `disk_floor_gib = 1000000` to the machine config. Run `niwa dispatch "x"` and look for a non-zero exit and a stderr that opens with the refusal line, with `floor:` naming the machine level. Run `niwa list` and confirm no new instance. Run `df -k` on the workspace root and confirm the reading is within 0.1 GiB of Available. Then remove the floor setting, confirm more than 15 GiB is free, and run `niwa dispatch "x"` again: it proceeds as today with no admission output. Run the new functional scenario and the mirror space tests.

**Dependencies**: None

**Files**: `internal/cli/dispatch.go`, `internal/mirror/space.go`, `internal/config/registry.go`, `internal/admission/`, `test/functional/features/dispatch.feature`

### Step 2: The refusal names a way out and removes nothing

**Goal**: When niwa refuses a launch because free disk is under the floor, the refusal now ends with a way-out block: the verdicts `niwa reap --verdict-only` would print, plus the workspace's own `[session.admission] way_out` hint when it sets one. Nothing is removed, and a launch over the floor does no extra work. Step 1 left the refusal in `admitLaunch` (`internal/cli/admission_gate.go`), which returns `admission.RefusalText` as the dispatch error. The way-out block follows that text, and the verdict-only pass runs only on that refusing path.

**Acceptance Criteria**:

- [ ] A refused launch prints, after the floor line, a block headed `way out (the opportunistic reap has already run; nothing here is removed):` followed by a `reap would remove:` list and a `reap keeps N instances:` list.
- [ ] Each kept instance shows the check that kept it and its evidence, passed through the same scrub the reap verdicts use, and no line shows a size.
- [ ] The verdicts end with the fixed line `run 'niwa reap --verdict-only' for every check and path.`
- [ ] When the verdict pass cannot judge, the block says so and points at `niwa reap --verdict-only` instead of listing verdicts.
- [ ] When the workspace sets `[session.admission] way_out` (for example `For caches and session transcripts, see docs/cleanup.md`), its text prints as one line after the fixed line, with control characters stripped, cut to 200 characters and scrubbed like the verdicts; when it is unset, no line follows the fixed line.
- [ ] The refusal removes no instance, and `niwa list` is the same before and after.
- [ ] A launch over the floor prints no way-out block and no other admission output, and goes ahead as it does today.

**Check**: Set up one reapable instance and one kept instance (for example one with a live session), force the floor with `disk_floor_gib = 1000000` in the machine config, and set `way_out` in the workspace config to `For caches and session transcripts, see docs/cleanup.md` followed by a control character (such as an escape sequence) and enough text to pass 200 characters. Run `niwa list > before.txt`, then `niwa dispatch "x"`, then `niwa list > after.txt`. Look for: non-zero exit; a way-out block whose reap and keep entries match the output of `niwa reap --verdict-only`; the fixed `run 'niwa reap --verdict-only' ...` line, then a hint line with no control characters and at most 200 characters of the value; `before.txt` and `after.txt` identical. Remove `way_out` and dispatch again to see that the block ends at the fixed line. Lower the floor below free space and dispatch to see that no way-out block appears and the launch goes ahead. In a unit test, make the verdict pass report that it cannot judge and see the block say so and point at `niwa reap --verdict-only` with no verdict lists.

**Dependencies**: Step 1

**Files**: `internal/cli/admission_gate.go`, `internal/admission/`, `internal/cli/reap.go`, `internal/cli/verdicts.go`, `internal/cli/pass.go`, `internal/cli/scrub_writer.go`, `internal/removal/`, `internal/config/`, `internal/cli/dispatch.go`, `test/functional/features/launch-admission.feature`

### Step 3: --skip-admission launches past the floor and says so

**Goal**: Someone whose launch the floor would refuse can still launch on purpose, and the output says the floor was bypassed. `niwa dispatch` gains a `--skip-admission` flag. The check still reads: under the floor the launch prints one bypass line on stderr and goes ahead, and over the floor the flag changes nothing. The refusal names the flag as its way to launch anyway. Steps 1 and 2 left the check in `admitLaunch` (`internal/cli/admission_gate.go`), called from `internal/cli/dispatch.go`, which returns `admission.RefusalText` followed by the way-out block as the dispatch error. The flag is read there. `niwa create` gets the same flag in step 5, and the record of a bypass comes in step 8.

**Acceptance Criteria**:

- [ ] `niwa dispatch --help` lists `--skip-admission`
- [ ] With `[global.admission] disk_floor_gib = 1000000` in the machine config, `niwa dispatch --skip-admission "x"` exits 0, creates its instance as a dispatch over the floor does, and prints on stderr exactly one line `niwa: admission bypassed (--skip-admission): disk N.N GiB available, floor 1000000 GiB`, with the reading at one decimal as in the refusal
- [ ] The bypass line is the only admission output: no refusal, no way-out block, and the verdict-only pass doesn't run
- [ ] With no floor set and more than 15 GiB free, `niwa dispatch --skip-admission "x"` prints no admission output on stderr or stdout and behaves as `niwa dispatch "x"` does
- [ ] A refused dispatch (no flag, under the floor) ends with the line `launch anyway: add --skip-admission`, after the way-out block and after the workspace's `way_out` hint when one is set
- [ ] When the reading fails, `--skip-admission` changes nothing: the skip line prints once and the launch goes ahead
- [ ] No environment variable or config key turns the bypass on: it comes only from the flag on the command line
- [ ] A functional scenario forces the floor with `disk_floor_gib = 1000000`, runs `niwa dispatch --skip-admission x --detach` and asserts exit 0, the bypass line and the new instance; the refusal scenario asserts the `launch anyway: add --skip-admission` line

**Check**: In a scratch workspace, with a niwa built from this branch, set `[global.admission] disk_floor_gib = 1000000` in the machine config. Run `niwa dispatch "x"` and see the refusal end with `launch anyway: add --skip-admission`. Run `niwa dispatch --skip-admission "x"`: it exits 0, stderr has the one `admission bypassed` line naming the reading and the 1000000 GiB floor, there's no way-out block, and `niwa list` shows the new instance. Remove the floor setting, confirm more than 15 GiB is free, and run `niwa dispatch --skip-admission "x"`: no admission output. Run the new functional scenario and the admission unit tests.

**Dependencies**: Step 2

**Files**: `internal/cli/admission_gate.go`, `internal/cli/dispatch.go`, `internal/admission/`, `internal/cli/admission_wayout.go`, `test/functional/features/launch-admission.feature`

### Step 4: The floor resolves across levels, can be turned off, and fails open

**Goal**: The floor can be set per workspace as well as per machine, the machine can switch the check off, a bad value is caught when the config loads, and a failed reading never blocks a launch. A workspace `[session.admission] disk_floor_gib` applies when the machine sets none, and the machine's `[global.admission] disk_floor_gib` wins when both are set. `[global.admission] enabled = false` turns the check off: the disk isn't read and nothing is printed. A negative floor at either level is refused when the config loads, naming the key and the file. Steps 1 to 3 left `admission.Settings` holding only `MachineDiskFloorGiB`, with `Settings.DiskFloor()` returning the floor and its level (`machine` or `built-in default`); `GlobalConfig.AdmissionDiskFloorGiB()` in `internal/config/registry.go` treats a negative machine value as unset; `[session.admission]` in `internal/config/session.go` holds only `way_out`; and `admitLaunch(w, gc, workspaceRoot, skip)` in `internal/cli/admission_gate.go` builds the settings from the machine config alone. The refusal also gains its last line and matches the design's sample: the `launch anyway` line that step 3 left indented two spaces moves to column 0, and an empty `reap would remove` list prints on one line.

**Acceptance Criteria**:

- [ ] With `[session.admission] disk_floor_gib = 1000000` in the workspace config and no machine floor, `niwa dispatch "x"` is refused and the `floor:` line reads `1000000 GiB (workspace)`
- [ ] With both a machine and a workspace floor set, the machine value is used and the `floor:` line names `machine`; with neither, the floor is 15 GiB and the line names the built-in default as it does today
- [ ] `disk_floor_gib = 0` or absent at a level means unset at that level; a floor can't be turned off by setting it to 0
- [ ] With `[global.admission] enabled = false` in the machine config and a machine floor of 1000000, `niwa dispatch "x"` launches and prints no admission output on stderr or stdout (no refusal, no bypass line, no skip line), with or without `--skip-admission`
- [ ] `enabled` in a workspace's `[session.admission]` turns nothing off: a workspace can't disable the check
- [ ] A negative `disk_floor_gib` in the machine config or the workspace config is refused when the config loads, with a message naming `disk_floor_gib` and the file it came from; no launch proceeds on it
- [ ] When the reading fails, the one skip line prints and the launch goes ahead, whichever level set the floor
- [ ] A refused dispatch ends with these two lines, each at column 0, after the way-out block and the workspace hint: `launch anyway: add --skip-admission`, then `turn the check off on this machine: [global.admission] enabled = false`
- [ ] When the verdict pass would remove nothing, the way-out block prints `  reap would remove: none` on one line, as the design's sample does
- [ ] Under a workspace floor, `--skip-admission` prints the bypass line with that floor's value, in the form step 3 set: `niwa: admission bypassed (--skip-admission): disk N.N GiB available, floor N GiB`
- [ ] Unit tests cover the resolution order, 0 as unset, the off switch, the negative refusal at both levels and the failed reading, and one test pins the column and order of the last two refusal lines
- [ ] A functional scenario covers a refusal under a workspace floor (its `floor:` line and the last two lines) and the off switch letting a dispatch under a machine floor of 1000000 launch with no admission output

**Check**: In a scratch workspace, with a niwa built from this branch, set `[session.admission] disk_floor_gib = 1000000` in the workspace config and run `niwa dispatch "x"`: it is refused, `floor:` names the workspace level, the way-out block reads `reap would remove: none` on one line, and the refusal ends with the `launch anyway` and `turn the check off` lines at column 0. Add `[global.admission] disk_floor_gib = 1` to the machine config and dispatch again: it launches, because the machine value wins. Set the machine floor to 1000000 with `enabled = false` and dispatch: it launches with no admission output. Put `enabled = false` in the workspace's `[session.admission]` instead, with the machine floor at 1000000: it is still refused. Set `disk_floor_gib = -1` in each file in turn and run `niwa dispatch "x"`: the load error names the key and the file. Run the new functional scenario and the admission and config unit tests.

**Dependencies**: Step 3

**Files**: `internal/admission/admission.go`, `internal/cli/admission_gate.go`, `internal/cli/admission_wayout.go`, `internal/config/registry.go`, `internal/config/session.go`, `internal/config/`, `test/functional/features/launch-admission.feature`

### Step 5: niwa create refuses under the floor the same way

**Goal**: `niwa create` runs the same admission check as `niwa dispatch`, after its opportunistic reap and before anything is created, refuses with the same block, and takes `--skip-admission`. Every admission line goes to stderr, so `niwa create --json` prints no JSON document on a refusal and its JSON is unchanged on a bypass or a skipped check. Steps 1 to 4 left one gate, `admitLaunch(w, gc, workspaceRoot, skip)` in `internal/cli/admission_gate.go`. It resolves the floor (machine `[global.admission] disk_floor_gib`, else workspace `[session.admission] disk_floor_gib`, else 15 GiB), reads nothing and prints nothing when `[global.admission] enabled = false`, prints the one skip line and returns nil when the reading fails, prints the bypass line under `skip`, and otherwise returns an error built by `refusalMessage`, ending with the `launch anyway` and `turn the check off` lines at column 0. It reads the workspace config itself and treats one that fails to load as setting no floor, so a caller must refuse an unloadable workspace config before calling it, as `dispatch` does. `internal/cli/create.go` loads the workspace config (`config.Load`) and returns its error, then runs `reapOpportunistically(workspaceRoot)` and only later calls `applier.Create`. It loads the machine config with `config.LoadGlobalConfig()` and ignores a load error, which would let the check run without the machine's floor or off switch.

**Acceptance Criteria**:

- [ ] `niwa create --help` lists `--skip-admission`
- [ ] With `[global.admission] disk_floor_gib = 1000000`, `niwa create` exits non-zero and stderr carries the same refusal block as `niwa dispatch`: the opening line, the resource, reading and floor lines with the floor's level, the way-out block, then `launch anyway: add --skip-admission` and `turn the check off on this machine: [global.admission] enabled = false` at column 0
- [ ] After a refused create, no instance directory exists under the workspace root, and the workspace root entries are the same as before
- [ ] The check runs after the opportunistic reap and before the instance name is taken or anything is written
- [ ] `niwa create --skip-admission` under the floor creates the instance and prints exactly one line on stderr: `niwa: admission bypassed (--skip-admission): disk N.N GiB available, floor 1000000 GiB`
- [ ] With `[global.admission] enabled = false` and a machine floor of 1000000, `niwa create` creates the instance with no admission output, with or without `--skip-admission`
- [ ] With no floor set and more than 15 GiB free, `niwa create` behaves as before and prints no admission output
- [ ] A failed reading prints the one skip line and `niwa create` goes ahead
- [ ] A workspace `[session.admission] disk_floor_gib` applies to `create` when the machine sets none, and the `floor:` line names `workspace`
- [ ] A negative `disk_floor_gib` in the machine config stops `niwa create` with the load error naming the key and the file, as it stops `niwa dispatch`, instead of the check running without the machine's settings
- [ ] `niwa create` refuses a workspace config that doesn't load before it calls `admitLaunch`, as the comment on `admitLaunch` requires of every caller: a negative `[session.admission] disk_floor_gib` stops `niwa create` with the load error naming the key and the file, creates nothing, and never prints a refusal block or a bypass line
- [ ] `niwa create --json` under the floor prints nothing on stdout, and the refusal goes to stderr only; with `--skip-admission` under the floor, stdout carries the same JSON document as a create over the floor
- [ ] Unit tests cover the refusal, the bypass, the off switch and the `--json` cases, and a functional scenario covers a refused `niwa create` (the opening line, the two closing lines, unchanged root entries) and `niwa create --skip-admission` creating its instance
- [ ] A functional scenario with a negative `[session.admission] disk_floor_gib` covers both `niwa dispatch` and `niwa create`: each exits non-zero with the load error naming `disk_floor_gib` and the workspace config file, the workspace root entries are unchanged, and stderr carries no `admission` line

**Check**: In a scratch workspace, with a niwa built from this branch, set `[global.admission] disk_floor_gib = 1000000` in the machine config. Run `niwa create`: it exits non-zero with the same block `niwa dispatch "x"` prints, and `ls` of the workspace root is unchanged. Run `niwa create --json`: stdout is empty and the refusal is on stderr. Run `niwa create --skip-admission --json`: the instance is created, stderr has the one bypass line, and stdout holds the usual JSON document. Set `enabled = false` and run `niwa create`: it creates with no admission output. Set `disk_floor_gib = -1` in the machine config and run `niwa create`: the load error names the key and the file. Put the machine config back, set `[session.admission] disk_floor_gib = -1` in the workspace config, and run `niwa create` and `niwa dispatch "x"`: each stops with the load error naming the key and the workspace config file, and nothing is created. Run the new functional scenario and the create and admission unit tests.

**Dependencies**: Step 4

**Files**: `internal/cli/create.go`, `internal/cli/admission_gate.go`, `internal/cli/create_test.go`, `internal/cli/admission_gate_test.go`, `test/functional/features/launch-admission.feature`

### Step 6: niwa watch --once defers a stageable PR under the floor

**Goal**: Under the floor `niwa watch --once` defers each fresh review it would stage: one defer line per PR, the PR left unrecorded so the next pass tries again, and the pass carries on and exits 0, the same shape as the `watch_max_staged` cap. A review watch is already continuing goes on unaffected. Steps 1 to 5 left the check in `internal/cli/admission_gate.go`: `admitLaunch(w, gc, workspaceRoot, skip)` resolves the floor (machine `[global.admission] disk_floor_gib`, else workspace `[session.admission] disk_floor_gib`, else 15 GiB), reads and prints nothing when `[global.admission] enabled = false`, prints the one skip line and lets the launch go ahead on a failed reading, and under the floor returns the full refusal (the refusal text, the way-out block from a verdict-only reap pass, and the two closing lines). Watch needs the short verdict, not that text: under the floor it prints no refusal block and runs no verdict pass, and watch has no `--skip-admission`. In `internal/cli/watch.go`, `stageReview` runs `reapOpportunistically(root)` and then `provisionInstanceFunc`; the staging loop in `runWatchOnce` returns from the pass on any `stageReview` error, counts a stage in `staged` against the cap's `budget`, and prints `niwa watch: nothing to stage` when `staged` is 0 and the cap blocked nothing. `runWatchOnce` loads the machine config with `gc, _ := config.LoadGlobalConfig()`, ignoring a load error, and `workspaceScope` already refuses a workspace config that doesn't load.

**Acceptance Criteria**:

- [ ] `stageReview` runs the check after `reapOpportunistically(root)` and before `provisionInstanceFunc`, using the same floor, levels and off switch as `admitLaunch`, and returns a sentinel error, `errAdmissionDeferred`, when the reading is under the floor, carrying the verdict (reading, floor and its level) that the defer line prints and that step 8 will record; nothing is provisioned, cloned or written for that PR
- [ ] The staging loop treats `errAdmissionDeferred` like the cap: the PR is not recorded in the handled-set or the staged-review records, is counted neither as staged nor as failed, uses none of the cap's budget, and gets one line on stdout, `niwa watch: deferred PR #N: disk N.N GiB available, floor N GiB`; the pass goes on with the next plan
- [ ] With `[global.admission] disk_floor_gib = 1000000` and one stageable PR, `niwa watch --once` prints that defer line, prints no refusal block, way-out block or `launch anyway` line, stages nothing and exits 0
- [ ] A pass whose only fresh reviews were deferred does not print `niwa watch: nothing to stage`
- [ ] After the floor is lowered below free space, the next `niwa watch --once` stages the PR deferred before, at the same head
- [ ] A review watch is continuing (the `Continue` plan, `continueReview`) is never checked or deferred, under the floor or not, and Noop and Defer plans behave as before
- [ ] With `[global.admission] enabled = false` and a machine floor of 1000000, or with free space over the floor, `niwa watch --once` stages as before and prints no admission output
- [ ] A failed reading prints the one skip line on stderr and the stage goes ahead
- [ ] A workspace `[session.admission] disk_floor_gib` defers watch staging when the machine sets none
- [ ] A negative `disk_floor_gib` in the machine config fails the pass before anything is staged, with the load error naming the key and the file, as it stops `niwa dispatch` and `niwa create`, instead of the check running without the machine's settings
- [ ] Unit tests drive `runWatchOnce` against a fake GitHub server (`NIWA_GITHUB_API_URL`, as the kept-review restage test does) with `diskspace.Free` stubbed, and cover: a deferred PR left unrecorded with the defer line and exit 0; the same PR staged on the next pass once free space is over the floor; a continuing review not checked; the off switch; the failed reading; and a negative machine floor. The functional suite has no GitHub fake for review-requested search, so these unit tests are the end-to-end check for watch

**Check**: Run the new `runWatchOnce` unit tests and the admission unit tests. Read the deferred-then-staged test: the first pass prints the defer line and leaves the handled-set and staged records without the PR, and the second pass, with `diskspace.Free` over the floor, stages it. Confirm in `stageReview` that the check sits between `reapOpportunistically` and `provisionInstanceFunc`, and that `continueReview` has no check.

**Dependencies**: Step 5

**Files**: `internal/cli/watch.go`, `internal/cli/admission_gate.go`, `internal/cli/watch_admission_test.go`, `internal/cli/admission_gate_test.go`

### Step 7: The SessionStart provisioner warns and still provisions under the floor

**Goal**: Under the floor a background session started at the workspace root gets its instance, and its session-start context carries the admission warning. The hook never refuses. Steps 1 to 6 left the check's shared resolution in `internal/cli/admission_gate.go`. `readAdmission(w, gc, workspaceRoot)` resolves the floor (machine `[global.admission] disk_floor_gib`, else workspace `[session.admission] disk_floor_gib`, else 15 GiB) and the off switch. It takes the reading, prints the one skip line to `w` on a failed reading, and returns the first short verdict. `admitLaunch` (dispatch, create) and `admitWatchStage` (watch) both sit on it.

In `internal/cli/instance_from_hook.go`, `runInstanceHookStart` returns early for a session with a dispatch-written mapping and for a declined guard. Otherwise it calls `provisionInstanceFunc` and writes `buildSessionStartInjection`'s JSON to stdout, which is the only channel that reaches the session. Under the floor the hook adds a warning to that context and provisions as before. It prints no refusal block, runs no verdict pass, takes no reap lock and has no `--skip-admission`.

This step also gives the functional suite a sandbox machine floor that no runner reaches. Today every dispatch and create scenario reads the runner's real free space against the 15 GiB default, because the sandbox (`test/functional/steps_test.go:145-150`) writes no machine config. A runner with less than 15 GiB free would refuse them all.

The step lands as two commits, in this order. The first is the functional sandbox's floor alone: the seed, the merge helper and the writers that use it, the four replaced bodies, the new functional lines and the guide note, with no hook code. Everything after it depends on that commit, and it can be read and reverted by itself. The second commit adds the hook's check, its warning, the `Error()` fix and their tests. A third, test-only commit clears the seed in the workspace-floor scenario, as the sandbox items below describe.

**Acceptance Criteria**:

- [ ] The step's first commit is the sandbox floor alone and touches no file under `internal/`. The hook change comes in a later commit.
- [ ] The check runs only on the provisioning path: after the dispatch-mapping return and the guard, before `provisionInstanceFunc`. A hook that declines or finds a dispatch mapping reads no disk.
- [ ] Under the floor `niwa instance from-hook` still provisions the instance, writes the mapping and exits 0. `additionalContext` carries one warning: a heading saying free disk is under this machine's launch floor and the instance was provisioned anyway, then the resource and the volume, the reading, the floor with its level, the workspace's `[session.admission] way_out` hint when it sets one, and a line pointing at `niwa reap --verdict-only`.
- [ ] The hint goes through the same `removal.ScrubEvidence` and 200-character cap (`wayOutHintMax`) as the refusal's way-out block. The warning's fixed text lives in `internal/admission` beside the refusal, bypass, skip and defer text.
- [ ] Over the floor, or with `[global.admission] enabled = false` (which reads nothing), the payload is byte-identical to before this step.
- [ ] A failed reading writes the one skip line to stderr, never stdout, and the hook provisions as before. Its stdout stays exactly one JSON document in every case.
- [ ] A machine config that doesn't load means no check runs, and the hook provisions as today (`provisionInstance` already ignores that error), with no refusal and a zero exit. A workspace config that doesn't load counts as setting no floor in the check. Provisioning then fails on it exactly as it does today.
- [ ] The strict-secrets failure payload (`buildStrictFailureInjection`) is unchanged.
- [ ] The hook's gate returns the short verdict to its caller, so step 8 can record the warning.
- [ ] `admissionDeferred.Error()` names `v.Input` instead of a hardcoded `disk`, as `deferLine` does.
- [ ] Unit tests, with `diskspace.Free` stubbed and `provisionInstanceFunc` faked as the existing hook tests do:
  - the warning under a floor of 1000000, with and without a `way_out` hint, plus a hint that carries control characters and runs over 200 characters;
  - the off switch and the over-floor case, each byte-identical to the payload without the check;
  - a failed reading, with the skip line on stderr only;
  - an unloadable machine config;
  - a declined guard, which reads no disk.
- [ ] A `@critical` scenario in `test/functional/features/launch-admission.feature` sets a machine floor of 1000000, pipes a SessionStart hook for a background session (`I pipe a SessionStart hook for session`) and finds:
  - exit 0, the instance and the mapping present, and the warning in the hook's output.

  A second scenario repeats it with `enabled = false` and finds no warning.
- [ ] The functional sandbox's floor:
  - The per-scenario `Before` hook (`test/functional/suite_test.go:305`) writes `$XDG_CONFIG_HOME/niwa/config.toml` holding `[global.admission]` with `disk_floor_gib = 1`. The check stays live in every scenario but out of any runner's reach. (`a clean niwa environment` is a no-op and isn't run by every scenario.)
  - The two steps that splice keys under `[global]` stop editing text. These are `the niwa machine config global table contains` (`test/functional/session_message_steps_test.go:63`) and `the host config declares global settings` (`test/functional/posture_steps_test.go:24`). Both go through one helper: it decodes the file and the body with `github.com/BurntSushi/toml` into maps, merges the body's keys into the `global` table (a dotted `admission.disk_floor_gib` lands in `global.admission`), and encodes the result.
    - Every key goes through that one path. A scenario's `admission.disk_floor_gib = 1000000` then replaces the seeded value instead of defining `admission` a second time, whether the file spells it as a `[global.admission]` table (what `niwa init`'s rewrite writes) or as a dotted key.
    - A body that doesn't decode keeps today's text splice, because the `this is not valid toml` example in `session-message-acceptance.feature` exists to produce a file niwa can't parse. The same holds for an existing file that doesn't decode.
    - `the niwa machine config global table holds '<line>'` (`test/functional/dispatch_authority_steps_test.go:156`) delegates to the first step, so it takes the merge with no change of its own.
  - The two steps that overwrite the file to add their own table go through the same merge and keep the seed. These are `thePersonalOverlayPointerIsRegistered` (`test/functional/onboard_steps_test.go:152`) and `iRegisterWorkspaceAt` (`test/functional/steps_init_workspace_dir_test.go:105`). `aRegisteredWorkspaceExists` appends a registry table and stays as it is.
  - `the niwa machine config is replaced with` stays verbatim, since its fixtures need exact bytes. Four scenarios replace the file and then launch, and each adds `[global.admission]` with `disk_floor_gib = 1` to its replaced body:
    - `host-local-env.feature:39`, in "a host clears one overlay key and overrides another while the rest of the overlay arrives". The replace comes before `niwa init`, whose rewrite of the machine config has to keep `[global.admission]`. Then `niwa create hostenv` (:49) runs.
    - `host-local-env.feature:96`, in "a host sets a session key to a different value", then `niwa create hostvar` (:103).
    - `host-local-env.feature:125`, in "a host layer that sets and clears the same key fails apply", then `niwa create hostbad` (:135). This create must still fail with the `KOTO_SESSION_BACKEND` conflict, not an admission refusal.
    - `session-message-acceptance.feature:340`, in "four parallel dispatches each get their own worker, line, and mapping", then four parallel `niwa dispatch` runs (:347).
    These are every `replaced with` use in `test/functional/features` at this step's base. A new one that launches has to carry the floor too.
  - The map round trip keeps every key, unknown ones included, but drops comments and sorts keys. No scenario checks either: the only content checks on the file are the registry-entry substring checks and `byte-for-byte unchanged`, which compares against a copy recorded after the setup steps ran. The helper's comment says so, replacing the text-splice rationale at `session_message_steps_test.go:52-62`.
  - A functional line proves that a scenario's floor overrides the seed. After the machine-config step in the first refusal scenario, the machine config decodes with `global.admission.disk_floor_gib = 1000000` and holds no second `disk_floor_gib`.
  - A workspace floor can't override the seed, because the machine floor outranks the workspace one. A scenario that tests a workspace floor clears the seed first. The step `the niwa machine config sets no launch floor` goes through the same map helper: it deletes `global.admission.disk_floor_gib` and drops `admission` when that leaves it empty. The step `the niwa machine config holds no global admission disk_floor_gib` then asserts the key is gone, so a later change to the seed can't let the scenario pass for the wrong reason. "dispatch under a workspace floor is refused and ends with the two closing lines" (`launch-admission.feature:117`) uses both after `niwa init` and before it dispatches. The negative-workspace-floor scenario needs neither, since its load error comes before any floor is resolved.
  - The session-watcher scenarios in `test/functional/features/observe.feature` dispatch with no machine-config step, so they read the runner's disk too and depend on the seed. "a dispatch starts one watcher, which records the session working" (`observe.feature:15`, dispatching at :26) is the one this step's check names.
  - A new scenario with no machine-config step runs `niwa dispatch --detach` and `niwa create`. Both launch, exit 0 and print no admission output, which shows the seed covers a scenario that sets nothing.
  - `docs/guides/functional-testing.md` says the sandbox seeds this floor, that a scenario replacing the machine config must carry it, and that a scenario testing a workspace floor clears it.

**Check**: Run the hook and admission unit tests, then the full functional suite. Read the hook test under a floor of 1000000: it provisions, the context holds the warning with the hint scrubbed and capped, and stdout parses as one JSON document. Confirm the check sits after the guard and before `provisionInstanceFunc`, and that the off-switch payload equals the payload without the check. In the functional run, the launch-admission refusals still refuse on top of the seed, the workspace-floor refusal refuses with the seed cleared, the no-machine-config scenario launches, `observe.feature`'s "a dispatch starts one watcher, which records the session working" passes on the seed alone, and every scenario that splices or replaces the machine config passes.

**Dependencies**: Step 6

**Files**: `internal/cli/instance_from_hook.go`, `internal/cli/admission_gate.go`, `internal/admission/admission.go`, `internal/cli/instance_from_hook_test.go`, `internal/cli/admission_gate_test.go`, `internal/admission/admission_test.go`, `test/functional/features/launch-admission.feature`, `test/functional/admission_steps_test.go`, `test/functional/suite_test.go`, `test/functional/session_message_steps_test.go`, `test/functional/posture_steps_test.go`, `test/functional/onboard_steps_test.go`, `test/functional/steps_init_workspace_dir_test.go`, the feature files whose replaced machine config gains the floor, `docs/guides/functional-testing.md`

### Step 8: Each refusal, bypass under the floor, defer and warning leaves a line in the machine-local record

**Goal**: Each refusal, bypass under the floor, defer and warning appends one line to a single append-only, owner-only, size-rotated file under `~/.niwa/`. The line holds the time, the command, the event, the resource, the reading, the floor and where the floor came from, and never a path or a session id. A bypass over the floor writes none, and a failed write to the record changes neither the verdict nor the launch.

Steps 1 to 7 left every verdict the record needs at three functions in `internal/cli/admission_gate.go`:

- `admitLaunch` (dispatch and create) reaches the refusal and the `--skip-admission` bypass under the floor through `readAdmission`'s first short verdict.
- `admitWatchStage` (watch) returns the defer as `*admissionDeferred`, which carries the `Verdict`.
- `admitHookStart` (the SessionStart provisioner) returns `(admission.Verdict, string, bool)`: the short verdict, the warning text and whether the reading was short. `runInstanceHookStart` in `internal/cli/instance_from_hook.go` discards the verdict today (`_, floorWarning, _ :=`). This step uses it.

`admission.Verdict` carries `Input`, `At`, `AvailableBytes`, `FloorGiB` and `FloorFrom`, which is every field the line holds except the time and the command. `At` is a path and never reaches the line.

The design says the file is written the way the mirror log is. That pattern lives in `internal/mirror/log.go` (`appendLog`, `openLog`, `rotateLog`, `rotateLocked`, `logTime`), and its helpers are unexported. This step copies the shape into a new `internal/admission/record.go` and leaves `internal/mirror` unchanged:

- Each line is one JSON object, encoded whole and written with one write to a file opened `O_WRONLY|O_APPEND|O_CREATE|O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC` at 0600.
- The open is refused unless, once open, the file is a regular file the user owns.
- `~/.niwa/` (from `os.UserHomeDir()`, which the functional sandbox points at its own home) is created owner-only when it's missing, and nothing is written unless it's a real directory the user owns.
- Once the file reaches 1 MiB it's renamed over `admission.log.1` under an exclusive flock on the full file and a new file is opened, so one older file is kept.
- The time is `UTC().Format(time.RFC3339)`. Every string is cut so a line stays one line.

The file is `~/.niwa/admission.log`. The design names only "a single machine-local file under `~/.niwa/`", so this step settles the name, and step 9's guide takes it from here.

**Acceptance Criteria**:

- [ ] A refusal from dispatch and from create, a bypass under the floor, a watch defer and a hook warning each append exactly one line. A bypass over the floor, the off switch, a failed reading and a launch over the floor append none.
- [ ] A line is one JSON object holding the time, the command (`dispatch`, `create`, `watch` or `hook`), the event (`refused`, `bypassed`, `deferred` or `warned`), the resource (`v.Input`), the reading in bytes, the floor in GiB and the floor's source. It holds no path and no session id, checked on the file's bytes.
- [ ] The file is `~/.niwa/admission.log`: append-only, 0600, opened without following a link, written only when it's a regular file the user owns, and rotated at 1 MiB to `admission.log.1`, keeping one older file. `~/.niwa/` is created owner-only when missing, and nothing is written when it isn't a real directory the user owns.
- [ ] A write that fails (an unwritable directory, a full disk, a path that is a directory or a link) changes neither the verdict nor the launch: the launch is refused, bypassed, deferred or warned exactly as without the record, with the same exit code and the same stdout and stderr, and the hook's stdout stays one JSON document.
- [ ] The line is written after the verdict is known and before the caller returns. On the hook it's written after provisioning succeeds, so a hook whose provisioning fails writes no warning line.
- [ ] Nothing the design settled is reopened: no key forbids the bypass, there's no per-workspace record, and resume, reset, init and restore are untouched.
- [ ] Unit tests cover each event's line, the no-path and no-session-id check, the 0600 mode, rotation past 1 MiB (through a size seam or a small injected limit) leaving one `.1` file and a fresh file, the refused opens (a link, a file the user doesn't own, a directory), a failed write at each call site, and the none cases above.
- [ ] A `@critical` functional scenario in `test/functional/features/launch-admission.feature` runs a dispatch refusal and a hook warning under a machine floor of 1000000, and finds the two lines in the sandbox's `~/.niwa/admission.log`, with no path in either.

**Check**: Run the admission and cli unit tests, then the full functional suite. With `HOME` and `XDG_CONFIG_HOME` pointed at scratch directories and a machine floor of 1000000, in a scratch workspace, run `niwa dispatch "x"`, `niwa create`, a `niwa dispatch --skip-admission` and a piped SessionStart hook. The record holds a refused, a refused, a bypassed and a warned line in that order, none with a path, and `stat` shows the file at 0600. Set `[global.admission] enabled = false` and repeat: the record gains nothing. Make `~/.niwa/admission.log` a directory and dispatch again: the refusal text and exit code are unchanged.

**Dependencies**: Step 7

**Files**: `internal/admission/record.go`, `internal/admission/record_test.go`, `internal/cli/admission_gate.go`, `internal/cli/instance_from_hook.go`, `internal/cli/admission_gate_test.go`, `internal/cli/instance_from_hook_floor_test.go`, `test/functional/features/launch-admission.feature`, `test/functional/admission_steps_test.go`

### Step 9: Resume, reset and init run under the floor untouched, and the guide states every entry point's answer

**Goal**: `niwa resume`, `niwa reset` and `niwa init` run under the floor with no admission output and no record line, an automatic restore is never refused, held or deferred, and `docs/guides/launch-admission.md` tells a reader every entry point's answer, the settings, the default, the off switch, the refusal, the bypass and the record.

Steps 1 to 8 built the check, the bypass, the off switch, the watch defer, the hook warning and the record. This step adds no gate. It proves three commands stay outside the check, and it writes the guide.

- `niwa resume` restores a `destroy --keep-session` instance, `niwa reset` destroys and rebuilds the same instance, and `niwa init` creates the first instance. None calls `admitLaunch`, `admitWatchStage` or `admitHookStart`, and none writes `~/.niwa/admission.log`. The design gives each its reason: a restore isn't a new launch, a reset refused after its destroy would leave no instance, and init has already written the workspace's config before it creates anything.
- An automatic restore is never refused, held or deferred. The design settled this: a hold is a refusal with a retry, and a restore is never refused. Any later allowance for recent launches counts a restore as load and never gates it. This step restates that in the guide and doesn't reopen it.
- `niwa watch` continuing a review wakes an existing session and provisions nothing, so it's untouched too. The session watcher has no restore path.

**The guide**: `docs/guides/launch-admission.md`, linked from the Contributor Guides list in `CLAUDE.md`. It covers:

- the default floor of 15 GiB and the three levels, machine first, then workspace, then the built-in default, with `[global.admission] disk_floor_gib` and `[session.admission] disk_floor_gib`;
- the off switch, `[global.admission] enabled = false`, which reads nothing and writes nothing, and that a workspace can't turn the check off;
- the refusal text, the way-out block, the `way_out` hint and `niwa reap --verdict-only`;
- the bypass, `--skip-admission` on `niwa dispatch` and `niwa create`, which prints one line under the floor and nothing over it, and has no environment variable or key that forbids it;
- the entry point table: dispatch and create refuse, watch defers, the SessionStart provisioner warns and provisions, and resume, reset, init, a continuing watch review and the session watcher are never refused;
- the failed reading, which fails open with one skip line;
- the record: the file is `~/.niwa/admission.log`, one per machine, append-only, owner-only (0600), opened without following a link, and rotated at 1 MiB to `admission.log.1`. Each line is one JSON object with `time` (UTC RFC3339), `command` (`dispatch`, `create`, `watch` or `hook`), `event` (`refused`, `bypassed`, `deferred` or `warned`), `resource`, `available_bytes`, `floor_gib` and `floor_from`. It holds no path and no session id. A bypass over the floor, the off switch, a failed reading and a launch over the floor leave no line, and a failed write to the record changes neither the verdict nor the launch.

**Acceptance Criteria**:

- [ ] Under a machine floor of 1000000, `niwa init` creates the first instance, `niwa resume <session id>` restores a dispatch instance destroyed with `--keep-session`, and `niwa reset` rebuilds an instance, each exiting 0 with no admission text on stdout or stderr. Functional scenarios check this, reusing the fake claude and kept transcript of the existing resume scenario in `test/functional/features/dispatch.feature`.
- [ ] After those three commands, the sandbox's `~/.niwa/admission.log` holds no line for any of them.
- [ ] The guide states that an automatic restore is never refused, held or deferred, in those words, and names no hold, queue or retry for one.
- [ ] The guide's entry point table matches the design's: every row's answer, including the three commands above, the continuing watch review and the session watcher.
- [ ] The guide names the record file `~/.niwa/admission.log` and lists the line fields `time`, `command`, `event`, `resource`, `available_bytes`, `floor_gib` and `floor_from`, with the four commands, the four events and the rotation at 1 MiB.
- [ ] The guide documents the settings, the 15 GiB default, the off switch, the refusal, the way out and the bypass.
- [ ] Nothing the design settled is reopened: no key forbids the bypass, there's no per-workspace record, and no restore is gated.
- [ ] `CLAUDE.md` lists the guide under Contributor Guides.

**Check**: Run the functional suite. With `HOME` and `XDG_CONFIG_HOME` at scratch directories, a machine floor of 1000000, a scratch workspace and a fake `claude` on `PATH`, run `niwa init`, a `niwa dispatch x --detach --skip-admission`, `niwa destroy --keep-session` on its instance with its transcript kept, `niwa resume <session id>`, and `niwa reset` on an instance. Init, resume and reset print no admission text and exit 0, and `~/.niwa/admission.log` holds only the dispatch's `bypassed` line. Then `grep -n "never refused, held or deferred" docs/guides/launch-admission.md` finds the sentence, and `grep -n "admission.log" docs/guides/launch-admission.md` finds the file name.

**Dependencies**: Step 8

**Files**: `docs/guides/launch-admission.md`, `CLAUDE.md`, `test/functional/features/launch-admission.feature`, `test/functional/admission_steps_test.go`

## Implementation Sequence

The steps run in order. After step 4, steps 5, 6 and 7 don't depend on each other and can be worked side by side; step 8 waits for all three, and step 9 comes last.
