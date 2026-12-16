---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-worktree-removal-keeps-work.md
milestone: "worktree removal keeps work"
step_count: 5
---

# PLAN: worktree removal keeps work

## Status

Active

## Scope Summary

Removing a niwa worktree, by `niwa worktree destroy` or `niwa session destroy`,
by the `WorktreeRemove` and `SubagentStop` hooks, or as the rollback of a failed
setup, asks the removal rule about that one worktree first. A worktree holding
an ignored file the workspace marks unique, or a commit on a detached HEAD that
no ref reaches, is kept and the reason is printed. A failed setup keeps any file
a hook script wrote, and a worktree holding nothing is still removed.

## Decomposition Strategy

Walking skeleton. Step 1 runs `niwa worktree destroy` on a scratch worktree
holding a unique ignored file and on one holding nothing. That crosses the whole
new path: the destroy command, the cli verdict helper, the removal package's
single-worktree evaluation (with the `sweepWorktree` refactor, the ref and stash
narrowing and the baseline predicate, since without the narrowing the shared
branches and sibling HEADs would keep the empty worktree), and `DestroySession`
with the swept remover. Every later step reuses that path. Step 2 records niwa's
baseline on the CLI create path and refreshes it after a re-sync, so worktrees
not made by the hook read their own files as niwa's. Step 3 adds the
detached-HEAD reachability pre-check and wires the session-end hooks. Step 4
adds the failed-setup boundary and rollback. Step 5 covers the cases where the
verdict must fail toward keeping, the kept-line scrub, and the guide.

## Steps

### Step 1: niwa worktree destroy keeps a worktree holding a unique ignored file

**Goal**: `niwa worktree destroy` without `--force` asks the removal rule about the one worktree it's removing before deleting it. This crosses the destroy command in both of its functions (`destroySessionWorktrees` for a session target, `destroyOneWorktree` for an id or path), the new cli verdict helper, and the removal package's single-worktree evaluation: `EvaluateSweptWorktree`'s body moved into an unexported `sweepWorktree` that also returns the walk, member repositories with their configuration reads and the worktree's label; the repository check's read of each member with the new `repoPolicy` narrowing (only this worktree's detached HEAD, taken from the sweep's own `rev-parse` in its admin directory rather than picked from `git worktree list` by path, and its per-worktree refs judged, so the shared branches and sibling HEADs are excluded; only stash entries naming the session branch kept; ignored directories expanded); and a baseline predicate built by `worktree.BaselineMatcher` over the record's `IgnoredFingerprints`, on a `fingerprintFile` that now opens with `O_NOFOLLOW` and `O_NONBLOCK`, checks the opened descriptor is the regular file its `Lstat` saw, and reads under a context. `DestroySession` then runs with the swept remover. `destroySessionWorktrees` has no forced path (a session target with `--force` is refused with exit 2 before it runs, and it always passes `force=false`), so it always asks the verdict; `--force` reaches only `destroyOneWorktree` by worktree id or `--by-path`, whose forced path is unchanged. Fixtures make their worktrees through the `WorktreeCreate` hook's create path, which already records the baseline.

**Acceptance Criteria**:

- [ ] With `ignored_files = "unique"`, `niwa worktree destroy <session>` without `--force` on a worktree holding an ignored file niwa didn't install exits non-zero, leaves the worktree and the file on disk, leaves the session record active, and prints one stderr line `niwa: kept <worktree>: repository check: <evidence>` whose evidence names the file.
- [ ] The kept line names the worktree by its path relative to the instance (`.niwa/worktrees/<dir>`), whole and uncut, even when the test's absolute `t.TempDir()` path is longer than 80 characters.
- [ ] The same keep, exit code, active record and kept line result when the target is the worktree id, the worktree path, and when the command is run as `niwa session destroy`.
- [ ] Under the same setting, destroying a worktree that holds only niwa's installed files, unchanged since setup, removes the worktree and its session branch, marks its record ended, prints no kept line and exits 0, even though the shared clone has another branch with unpushed commits and a sibling worktree is checked out at a commit no remote holds.
- [ ] A directory git reports as one ignored entry (the worktree's `.niwa/`), every file under it in the baseline unchanged, doesn't keep under `unique`; after a test adds a file under it, destroy keeps with a kept line naming the directory.
- [ ] Under `ignored_files = "unique"`, `niwa session attach` then `niwa session detach` on a worktree holding only niwa's files, then `niwa worktree destroy <session>` without `--force`, removes the worktree with no kept line and exits 0, though `.niwa/attach.lock` is still on disk; the same holds when a dead holder's `.niwa/attach.state` is left in place of a detach. With an attach state whose holder is alive (the test process's own PID and start time), destroy keeps the worktree and its kept line names `.niwa/`, the one ignored entry git reports for the directory, as in the directory criterion above.
- [ ] Destroying a session with two worktrees, one holding the unique ignored file and one holding only niwa's files, removes the second, leaves the first on disk with its record active, prints exactly one kept line and exits non-zero.
- [ ] Under the default `ignored_files`, the same ignored file doesn't keep: destroy removes the worktree with no kept line.
- [ ] Under the default `ignored_files`, a `.DS_Store` that only a global excludes file ignores (the test writes the pattern to `$XDG_CONFIG_HOME/git/ignore` under its temporary `HOME`) keeps the worktree on destroy without `--force`, with a `repository check` kept line naming `.DS_Store`; after the test adds the pattern to the repository's `.git/info/exclude`, destroy removes it.
- [ ] In the single-instance layout (the existing `newCreateFlowFixture`, whose root is the instance), destroy without `--force` removes a worktree holding only niwa's files and keeps one holding a unique ignored file under a root configuration of `unique`, reading the configuration at the instance itself.
- [ ] In the multi-instance layout (the fixture's instance carries an `instance.json` with `instance_name` set, as apply writes for real instances, so it would pass `IsSingleInstanceLayout` on its own) the verdict reads the configuration at the workspace root, the instance's parent: with the root's configuration at `ignored_files = "unique"` and a `.niwa/workspace.toml` planted inside the instance setting the default, destroy keeps a worktree holding an ignored file niwa didn't install. An instance whose parent holds no `.niwa/workspace.toml` keeps every worktree with the kept line `niwa: kept <worktree>: the instance's workspace root can't be found`. Fixtures build a workspace root with the instance under it.
- [ ] Under the default `ignored_files`, a worktree with an untracked file git doesn't ignore, and in a separate case one with a modified tracked file, is kept by destroy without `--force`, which exits non-zero.
- [ ] A stash made in a sibling worktree and one made in the main clone of the same repository don't keep an otherwise empty worktree: destroy removes it. A stash entry made from the worktree's own session branch keeps it with a `repository check` kept line naming the stash.
- [ ] `niwa worktree destroy --force`, given the worktree id and in a separate case `--by-path`, on the worktree holding the unique ignored file removes it and marks its record ended, with no kept line; `niwa worktree destroy <session> --force` is still refused with exit 2.
- [ ] `fingerprintFile` doesn't read or follow what was swapped in after its `Lstat`: through a test seam between the `Lstat` and the open, a FIFO put in a regular file's place returns an error without blocking, and a link put in its place is not followed; both read as changed. An unchanged regular file's fingerprint text is the same as before, so existing records still match, and an expired context stops the read.
- [ ] The existing `internal/removal` tests for `Evaluate` and for `EvaluateSweptWorktree` pass unchanged, so reap, retire and the reap sweep don't move, and `TestImportBoundaries` passes.
- [ ] `destroy_session_callers_test.go` is rewritten for the two destroy functions only, and its header comment says which callers still keep the old contract. The AST check: `destroySessionWorktrees` passes `DestroySession` the `SweptWorktree` as git invoker and remover; `destroyOneWorktree` does so without `--force`, and its forced call passes `worktree.StdGitInvoker{}` with either the discarding remover or `GoneWorktreeRemover`. The runtime guards for these two: `TestDestroyOneWorktree_DiscardsAFailedWorktreeRemove` and `TestDestroySessionWorktrees_DiscardsAFailedWorktreeRemove` are replaced by tests asserting the non-forced path runs no `git worktree remove` call, and that a removal the swept remover refuses (the test moves a ref between the verdict and the delete) is returned, not discarded, with the record left active; `TestDestroySessionCallers_StatusStaysPlainPorcelain`'s subtests for these two assert the dirty check's `status --porcelain` reaches git through the swept invoker (its filtered environment) with no `--ignored`, and allow the verdict's own `status --porcelain=v2 -z --ignored=matching`. The checks for `teardownHookSession` and `reconcileFailedHookCreate` are untouched and pass.

**Check**: Run `go test ./internal/removal/ -run 'TestEvaluateWorktree|TestImportBoundaries' -v`, `go test ./internal/cli/ -run TestWorktreeDestroyVerdict -v`, `go test ./internal/cli/ -run 'DestroySessionCallers|DiscardsAFailedWorktreeRemove|SweptRemoveRefusal' -v` and `go test ./internal/worktree/ -run TestFingerprintFile -v`. The tests build their repository, instance, session records and worktrees under `t.TempDir()` and point `HOME`, the XDG directories and niwa's state and jobs roots there; they never run destroy against a real path. Look for: the unique-file worktree still on disk after a non-forced destroy, stderr holding `niwa: kept <worktree>: repository check:` followed by the file's name, a non-zero exit, and its session record still `active`; the worktree holding only niwa's files gone with its record `ended` despite the unpushed branch and the sibling's unheld HEAD; the directory, stash, untracked and modified cases as listed; and each target form (session, worktree id, path, `niwa session destroy`) plus the `--force` cases by id and `--by-path` passing as subtests. Then run `go test ./internal/removal/` and see the existing tests pass with no edits, and run `go test ./internal/cli/` and see the existing destroy tests stay green, in particular `worktree_destroy_gone_test.go`, `worktree_destroy_missing_test.go`, `destroy_session_callers_test.go` (as rewritten above) and `session_lifecycle_issue1_test.go`, all on the single-instance `newCreateFlowFixture`.

**Dependencies**: None

**Files**: `internal/removal/sweep.go`, `internal/removal/repo.go`, `internal/removal/worktree_verdict.go`, `internal/removal/worktree_verdict_test.go`, `internal/worktree/unchanged.go`, `internal/worktree/unchanged_test.go`, `internal/cli/worktree_verdict.go`, `internal/cli/worktree_verdict_test.go`, `internal/cli/worktree_destroy_resolve.go`, `internal/cli/session_lifecycle_cmd.go`, `internal/cli/destroy_session_callers_test.go`, `internal/workspace/state.go` (the `IsWorkspaceRoot` export)

### Step 2: worktrees made or re-synced by the CLI carry a current record of niwa's files

**Goal**: niwa records the worktree's ignored files and their fingerprints on every create path, not only the `WorktreeCreate` hook, and updates the entries for the files it rewrites when a re-sync runs, so a worktree made by `niwa worktree create` or re-synced by `niwa apply` or `niwa worktree apply` reads its own niwa files as niwa's. `recordIgnoredBaseline`'s body moves to `worktree.RecordIgnoredBaseline`; a new `worktree.RefreshIgnoredBaseline` re-fingerprints only the paths a re-sync wrote. `runSessionCreate` records after a successful install; `runSessionApply` and `runApplyWorktreeScope` refresh after a successful re-sync. The instance-wide `niwa apply` is left as it is: it already hashes every file it rewrites in a worktree into the instance's `managed_files`, which the verdict's `generated` predicate reads alongside the baseline.

**Acceptance Criteria**:

- [ ] A worktree made by `niwa worktree create`, holding only niwa's installed files, has `IgnoredFingerprints` in its session record and is removed by `niwa worktree destroy` under `ignored_files = "unique"` with no kept line; the same holds for `niwa session create`.
- [ ] A worktree whose `niwa worktree create` content install failed has no baseline, and destroy under `unique` keeps it with a `repository check` kept line naming niwa's files (`.niwa/` as one directory entry, and its `.local` files by name); after `niwa worktree apply` succeeds on it, destroy removes it.
- [ ] After `niwa worktree apply <id>`, the worktree-scoped `niwa apply`, and the instance-wide `niwa apply` each rewrite niwa's files in a worktree with different contents, destroy under `unique` removes a worktree holding only niwa's files with no kept line (the first two through the refreshed record, the third through `managed_files`).
- [ ] An ignored file the agent wrote into the worktree before any of those re-syncs isn't added to the record: destroy under `unique` still keeps the worktree with a kept line naming that file.
- [ ] An edit to a niwa file the re-sync didn't rewrite still reads as changed after the re-sync: destroy under `unique` keeps.
- [ ] A hook-created worktree's baseline is written as before, and the existing `SubagentStop` and reap-sweep tests that read `IgnoredFingerprints` pass unchanged.

**Check**: Run `go test ./internal/cli/ -run TestWorktreeBaselineRecord -v`, building its workspace, instance, clone and worktrees under `t.TempDir()` with `HOME`, the XDG directories and niwa's state and jobs roots pointed there. Look for: the record's `IgnoredFingerprints` present after each create path; a destroy with no kept line after each of the three re-syncs; the agent's pre-sync ignored file and the unrewritten edited niwa file each keeping, with the kept line naming them. Then run `go test ./internal/cli/ -run 'SubagentStop|Sweep' ` and see existing tests pass.

**Dependencies**: Step 1

**Files**: `internal/worktree/unchanged.go`, `internal/worktree/unchanged_test.go`, `internal/cli/session_lifecycle_cmd.go`, `internal/cli/session_from_hook_cmd.go`, `internal/cli/apply.go`, `internal/cli/worktree_baseline_test.go`

### Step 3: the session-end hooks keep a worktree holding a detached commit no ref reaches

**Goal**: When an agent's session leaves its worktree, the `WorktreeRemove` and `SubagentStop` teardowns ask the removal rule about that one worktree before deleting it, so a commit made on a detached HEAD that no local branch, tag or remote-tracking ref reaches survives with a kept line, while niwa's own recorded files read as niwa's and an empty worktree still goes away. This step adds only what Step 1 didn't: the `git for-each-ref --contains` pre-check that lets a detached HEAD some local ref reaches go without the held-ref proof, and the call to `worktreeVerdict` in `teardownHookSession`, after `releaseHookAttachLock` and before `DestroySession`, with `SubagentStop`'s `WorktreeUnchanged` still in front.

**Acceptance Criteria**:

- [ ] With a session worktree's HEAD detached at a new commit that no local branch, tag or remote-tracking ref reaches, `WorktreeRemove` exits 0, the worktree and the commit are still on disk, the session record is still active, and stderr carries one line `niwa: kept <worktree>: repository check: <evidence>` whose evidence names `HEAD` (the rule's own words, such as `commits the clone URL does not show: HEAD`; no commit id is added to the rule's evidence); `SubagentStop` on the same state also keeps the worktree, leaves the record active and exits 0; `niwa worktree destroy` without `--force` on the same state keeps with a `repository check` kept line and exits non-zero.
- [ ] The detached-commit fixtures give the repository a clone URL in `workspace.toml` that names a local bare repository, and replace `newRemovalEnv` with one passing `removal.WithFileRemotes()`, so the held-ref proof runs against a remote instead of keeping on `no clone URL for this repository`.
- [ ] The same unreached detached commit keeps when the instance is reached through a linked directory, so git's recorded worktree path and the walk's spelling differ; and a worktree that git's worktree listing has no entry for keeps with a reason naming that.
- [ ] With HEAD detached at a commit a local branch already reaches and nothing else in the worktree, `WorktreeRemove` and `niwa worktree destroy` each remove the worktree and print no kept line, and no proof remote is queried.
- [ ] With `ignored_files = "unique"`, a worktree holding an ignored file niwa didn't install is kept by `WorktreeRemove` with the same `repository check` kept line, the record stays active and the hook exits 0; `SubagentStop` keeps it too, with stderr naming the worktree and why, and exits 0. Under the default `ignored_files`, `WorktreeRemove` removes it.
- [ ] Under the default `ignored_files`, a worktree with an untracked file git doesn't ignore, and in a separate case one with a modified tracked file, is kept by `WorktreeRemove` and by `SubagentStop`, each exiting 0.
- [ ] On the single-instance `newCreateFlowFixture`, `WorktreeRemove` and `SubagentStop` remove a worktree holding only niwa's files with no kept line, so `TestFromHookRemove_ResolvesInstanceFromAnchor`, `TestFromHookRemove_FallsBackToCwd`, the `SubagentStop` removal in `session_from_hook_subagent_test.go` and the attach-lock test in `session_from_hook_lock_test.go` stay green.
- [ ] A session worktree holding only niwa's installed files, unchanged since the record's ignored-file fingerprints were taken, is removed with its session branch by `WorktreeRemove` under `ignored_files = "unique"` and under the default, and by `SubagentStop`, with no kept line.
- [ ] Under `ignored_files = "unique"`, a worktree whose only change is an edit to a niwa-installed ignored file outside `.niwa/` (such as `.local.env`, which git reports by name) is kept by `WorktreeRemove` with a `niwa: kept <worktree>: repository check: ...` line naming that file, and the hook exits 0.
- [ ] In an instance with two session worktrees, where the first holds a unique ignored file and a detached commit no ref reaches and the second is empty, `WorktreeRemove` on the second removes it with no kept line and leaves the first, its file and its commit untouched.
- [ ] A worktree with commits on its session branch and nothing else is removed by `WorktreeRemove`; the session branch and its commit remain, and no branch warning is printed, since `teardownHookSession` discards `DestroySession`'s `BranchWarning` today.
- [ ] `destroy_session_callers_test.go`'s entries for `teardownHookSession` are rewritten as Step 1 did for the destroy functions: the AST check expects the `SweptWorktree`, `TestTeardownHookSession_DiscardsAFailedWorktreeRemove` becomes a test that no `git worktree remove` call runs and a refused swept removal leaves the record active (the hook still exits 0), and the plain-porcelain subtest asserts the dirty check goes through the swept invoker. The other callers' checks pass as Steps 1 and 4 left them.
- [ ] `TestFromHookRemove_DirtyWorktreeRetained` in `session_from_hook_cmd_test.go`, whose untracked file is now kept by the verdict before `DestroySession` runs, asserts the `niwa: kept <worktree>: repository check:` line naming the file instead of the `retaining it` notice; its other assertions (exit 0, worktree on disk, record not ended) stay.

**Check**: Run `go test ./internal/removal/ -run TestEvaluateWorktree -v` and `go test ./internal/cli/ -run TestHookTeardownVerdict -v`, both building their repositories, worktrees and workspaces under `t.TempDir()` with `HOME`, the XDG directories and niwa's state and jobs roots pointed there. Look for passing cases showing: the unreached detached commit keeps on all three removals with a `repository check` kept line naming `HEAD`, exit 0 from the hooks and non-zero from destroy; the branch-reached detached commit removed with the test's git wrapper logging no `ls-remote`; the unique, untracked and modified cases as listed; a baseline-matching niwa file not keeping while an edited one does under `unique`; the sibling's unique file and detached commit not keeping the empty worktree; the empty worktree removed at session end with no kept line; the linked-instance and unlisted-worktree cases keeping. Then run `go test ./internal/cli/ -run 'DestroySessionCallers|DiscardsAFailedWorktreeRemove|RemovalCallers'` and see the caller tests pass with their remover expectations updated, and run `go test ./internal/cli/` and see `session_from_hook_cmd_test.go`, `session_from_hook_subagent_test.go`, `session_from_hook_lock_test.go`, `session_from_hook_root_test.go`, `hook_sweep_rule_test.go` and `reap_worktrees_test.go` stay green.

**Dependencies**: Step 1

**Files**: `internal/removal/worktree_verdict.go`, `internal/removal/worktree_verdict_test.go`, `internal/cli/session_from_hook_cmd.go`, `internal/cli/session_from_hook_verdict_test.go`, `internal/cli/session_from_hook_cmd_test.go`, `internal/cli/destroy_session_callers_test.go`, `internal/cli/removal_callers_test.go`

### Step 4: a failed worktree setup keeps what a hook script wrote and removes a worktree only niwa touched

**Goal**: The `WorktreeCreate` rollback keeps whatever a workspace hook script changed and removes a worktree that holds only niwa's install. `WorktreeApplyOptions.BeforeWorktreeHooks` runs between `EnsureRepoExclude` (step 4) and `runWorktreeHooks` (step 5); the hook passes a closure, through a new `beforeHooks` parameter on `applyContentToWorktree`, that takes `worktree.FingerprintWorktree` (ignored and untracked entries). `reconcileFailedHookCreate` fingerprints again on failure: with a boundary, any `Diff` keeps with the setup-output line, otherwise the verdict runs with the boundary as baseline; with no boundary (the failure came in niwa's own install or in the callback), the rollback-time fingerprint is the baseline, since only niwa has written there. A let-go removes through the swept remover with `DestroySession` unforced, so its `git status` guard still keeps a niwa file git doesn't ignore yet.

**Acceptance Criteria**:

- [ ] A workspace worktree-hook script that writes a file into an ignored path and then fails, with `ignored_files` at its default, makes the hook exit non-zero with an error naming the original cause and saying the worktree was kept; the file and the worktree are on disk, and stderr carries `niwa: kept <worktree>: setup output: <path>` naming it.
- [ ] The same holds when the script instead writes an unignored file, when it changes the contents of a file niwa installed, and under `ignored_files = "unique"` for the ignored file.
- [ ] A script that detaches HEAD and commits on it, then fails without changing any file, leaves the worktree kept with a `repository check` kept line whose evidence names `HEAD`, and the commit still reachable. The fixture configures a clone URL naming a local bare repository and admits file remotes, as in Step 3.
- [ ] A script that modifies a tracked file, and in a separate case leaves an untracked unignored file, then fails, keeps the worktree.
- [ ] When the rollback's own fingerprint fails (the test makes the step 5 re-fingerprint, and in a separate case the rollback-time baseline after a step 2 failure, return an error), the worktree, its branch and its record stay, and the error ends `(the worktree was kept: <reason>)` naming the fingerprint failure. A hook script that deletes a tracked file and then fails keeps the worktree with a setup-output line naming that file.
- [ ] `FingerprintWorktree` on a worktree where a tracked file was deleted records that path with a `deleted` marker rather than returning an error, and `Diff` against a clean boundary lists it.
- [ ] On the single-instance `newCreateFlowFixture`, a create whose hook script fails without changing anything is rolled back (directory, branch and active record gone), and one whose script wrote a file is kept with the setup-output line.
- [ ] A failure at the boundary (the test makes the boundary fingerprint return an error) exits non-zero naming the cause and saying the worktree was removed; the worktree directory and its session branch are gone and the record is `ended`.
- [ ] A failure inside niwa's own install, after it wrote some of its files and while git ignores all of them, removes the worktree, branch and record the same way, under `ignored_files = "unique"` as well as the default.
- [ ] A failure in niwa's install before it records its git excludes, leaving a niwa file git doesn't ignore, exits non-zero naming the cause with an error ending `(the worktree was kept: it has uncommitted changes)`, replacing today's `(worktree retained: it has uncommitted changes)`; the `retaining it` stderr notice stays, and the worktree is on disk.
- [ ] A hook script that fails without changing anything removes the worktree, branch and record.
- [ ] `ApplyToWorktree` with a `BeforeWorktreeHooks` that returns an error runs no worktree hook script; with none set, every existing caller behaves as before, and `runSessionCreate`, `runSessionApply` and `runApplyWorktreeScope` pass nil for `applyContentToWorktree`'s new parameter.
- [ ] A kept rollback's error ends `(the worktree was kept: <reason>)` with the reason `worktreeVerdict` returned or the setup-output path.
- [ ] `destroy_session_callers_test.go`'s entries for `reconcileFailedHookCreate` are rewritten as Step 1 did for the destroy functions (AST check for the `SweptWorktree`; `TestReconcileFailedHookCreate_DiscardsAFailedWorktreeRemove` becomes a no-`git worktree remove`-call and refused-removal test whose error ends `(rollback incomplete: ...)`; the plain-porcelain subtest asserts the swept invoker), and the file's header comment, which no longer describes any caller, is removed.
- [ ] The `reconcileFailedHookCreate` calls in `session_from_hook_cmd_test.go` pass the new `boundary` argument (nil). In `TestReconcileFailedHookCreate_DirtyRetains`, the assertion `strings.Contains(err.Error(), "retained")` becomes a check that the error ends `(the worktree was kept: it has uncommitted changes)`; its `errors.Is(err, cause)`, worktree-on-disk and `retaining it` stderr assertions are unchanged. `TestReconcileFailedHookCreate_CleanRollsBack`, on the single-instance fixture, must still roll the worktree back once the verdict runs; any assertion it needs changed is named in the PR.

**Check**: Run `go test ./internal/workspace/ -run TestBeforeWorktreeHooks -v`, `go test ./internal/worktree/ -run TestFingerprintWorktree -v` and `go test ./internal/cli/ -run TestFailedCreateRollback -v`. Each builds its workspace config, worktree-hook scripts, clone and worktree under `t.TempDir()` with `HOME`, the XDG directories and niwa's state and jobs roots pointed there. Look for: the kept cases' worktrees and files on disk with the setup-output or `repository check` line and an error ending `(the worktree was kept: ...)`; the removed cases ending `(the partially created worktree was rolled back)` with the directory, branch and active record gone; the unexcluded-niwa-file case kept; and no script marker file written when the callback fails. Then run `go test ./internal/cli/` and see `session_from_hook_cmd_test.go`, `session_from_hook_root_test.go` (including `TestFromHookCreate_BareNameAtMultiRepoRoot`) and `worktree_setup_report_test.go` stay green.

**Dependencies**: Step 1

**Files**: `internal/worktree/unchanged.go`, `internal/worktree/unchanged_test.go`, `internal/workspace/worktree_content.go`, `internal/workspace/worktree_content_test.go`, `internal/cli/session_lifecycle_cmd.go`, `internal/cli/apply.go`, `internal/cli/session_from_hook_cmd.go`, `internal/cli/session_from_hook_rollback_test.go`, `internal/cli/session_from_hook_cmd_test.go`, `internal/cli/destroy_session_callers_test.go`

### Step 5: the verdict fails toward keeping, kept lines are scrubbed, and the guide says what keeps a worktree

**Goal**: Every removal keeps, with a reason, when the verdict can't be reached: an unreadable workspace configuration, a failing git, an expired deadline. Kept lines pass the evidence scrub. An edited remote URL makes no network call. `docs/guides/worktree.md` describes what keeps a worktree, the kept line, and that a failed setup keeps its output. No behavior merged before this work moves.

**Acceptance Criteria**:

- [ ] With the workspace configuration unreadable, each of `niwa worktree destroy` without `--force`, `WorktreeRemove`, `SubagentStop` and the failed-setup rollback keeps the worktree, and the kept line or error names the unreadable configuration; destroy exits non-zero and the hooks exit 0. The rollback case makes the configuration unreadable after the worktree exists and calls `reconcileFailedHookCreate` directly, since a create run with an unreadable configuration would fail in `applyContentToWorktree`'s own config load; that path keeps too, as the design's failure table says.
- [ ] With git failing for the worktree's repository (the test puts a git stub that exits non-zero first on `PATH`, in a directory outside the workspace root, since the removal environment drops `PATH` entries inside it), `niwa worktree destroy` and `WorktreeRemove` each keep the worktree with a `niwa: kept <worktree>: repository check: <evidence>` line whose evidence carries the git failure, since `EvaluateWorktree` reports it as a repository-check keep; only the workspace-root, unreadable-configuration and timeout cases print the bare `niwa: kept <worktree>: <reason>` form.
- [ ] With `worktreeVerdictDeadline` shortened and a verdict made to outlast it, `WorktreeRemove` keeps the worktree with a reason saying the verdict timed out after the shortened deadline it actually used, and exits 0.
- [ ] A worktree kept for a file whose name carries a control character prints a kept line with the control character removed.
- [ ] A worktree whose HEAD is detached at a commit no local ref reaches, in a clone whose remote URL was edited to a host other than the workspace's clone URL, is kept and no network call is made.
- [ ] The existing tests for release-by-proof, the filtered removal `PATH`, the 24-hour idle-grace floor and the attach lock released after the path check pass unchanged.
- [ ] Every test added by this work builds its fixtures under a temporary directory and sets `HOME`, the XDG directories and niwa's state and jobs roots to it.
- [ ] `docs/guides/worktree.md` says what keeps a worktree on each removal, shows the kept line, and says a failed setup keeps what its steps wrote and removes a worktree only niwa touched.

**Check**: Run `go test ./internal/cli/ -run 'TestWorktreeVerdictKeeps|TestHookTeardownVerdict|TestFailedCreateRollback|TestWorktreeDestroyVerdict' -v` and `go test ./internal/removal/ -run TestEvaluateWorktree -v`, all under `t.TempDir()` fixtures with `HOME`, the XDG directories and niwa's state and jobs roots pointed there. Look for: each removal keeping on the unreadable configuration and the git stub; the shortened deadline producing a timed-out reason with exit 0; the scrubbed line holding no control character; the edited-remote case recording no transport call. Then run `go test ./internal/removal/ ./internal/worktree/` and the existing release-by-proof, filtered-`PATH`, idle-grace and attach-lock tests in `./internal/cli/` by name, and see them pass with no edits; and grep the new test files for `t.TempDir()` and `t.Setenv("HOME"`.

**Dependencies**: Step 3, Step 4

**Files**: `internal/cli/worktree_verdict.go`, `internal/cli/worktree_verdict_test.go`, `internal/removal/worktree_verdict_test.go`, `docs/guides/worktree.md`

## Implementation Sequence

Step 1 comes first, since every later step reuses its path. Steps 2, 3 and 4 each depend only on Step 1 and can go in any order; Step 5 needs the hook teardown from Step 3 and the rollback from Step 4. All five land in one pull request.
