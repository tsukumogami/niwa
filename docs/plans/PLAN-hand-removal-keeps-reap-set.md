---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: intent
split_rationale: |
  Incremental Value. Each step changes what a person sees from one removal
  route on its own: reap and discard remove untouched reviews and keep a
  reviewer's commit; destroy of one instance refuses held work; cleanup
  refuses the same way and the waivers name what they waive; the
  workspace-wide destroy reads unlisted directories.
tracking_level: none
upstream: docs/designs/DESIGN-hand-removal-keeps-reap-set.md
milestone: "Hand removal keeps the reap set"
step_count: 4
---

# PLAN: Hand removal keeps the reap set

## Status

Active

## Scope Summary

`niwa cleanup` and `niwa destroy` refuse and name whatever the automatic reap
would keep, judged by the rule's own hold, records, repository and outside
checks next to the existing scan, and the workspace-wide destroy reads every
directory niwa doesn't list before it removes anything. A review clone is
judged against a pull-request head niwa records before every fetch, so an
untouched review is still removable and a reviewer's commit is kept.

The build starts after niwa#1057 (worktree keep) merges: both change
`readRepo` and `repoPolicy` in `internal/removal/repo.go` and
`internal/workspace/state.go`.

## Decomposition Strategy

Walking skeleton. Step 1 runs a review instance through the whole review-head
path: `niwa watch` records the head before it fetches, and reap judges the
clone against that record in the rule's own object store. It comes first
because the hand-removal checks added in step 2 would otherwise keep every
untouched review. Step 2 adds the hand entry point on one instance through
destroy; steps 3 and 4 widen it to cleanup and the waivers, and to the
workspace-wide destroy and unlisted directories. Each step lands in its own
pull request.

## Steps

### Step 1: reap removes an untouched review instance and keeps one holding a reviewer's commit

**Goal**: A review instance crosses the whole review-head path once: `niwa watch` writes the pull request's head to `~/.niwa/w-<key>/review-heads/<instance>.json` before it fetches, and reap, `niwa watch discard` and the review rollbacks load that record and judge the clone against it in the rule's own object store. Runs on a scratch workspace whose review instance fetches a pull request from a local bare repository.

**Acceptance Criteria**:

- [ ] After a review stage fetches a pull request, the review-head record for that instance exists, holds the fetched head commit, and was written before the fetch (a scenario where the record can't be written shows the stage stopping with no fetch and no clone).
- [ ] A review instance whose clone holds only the pull request's commits is removed by `niwa reap`, and by `niwa watch discard`, with no keep line for its clone.
- [ ] A review instance whose clone holds a commit made after the recorded head is kept by reap, and the keep line names the repository check and that commit.
- [ ] `niwa watch discard` of a review instance holding a reviewer's commit refuses and names the commit, where today it removes the instance; the review-head record is still readable after the refusal.
- [ ] After the pull request is force-pushed and watch fetches again, the record holds both heads, and a clone at the earlier head is still removed as untouched.
- [ ] A recorded head whose parent is missing from the rule's store (a shallow fetch), or a record that can't be read, keeps the instance and names why.
- [ ] A remote-less clone with no recorded head is kept, as before this step.
- [ ] Reap's verdict on every non-review instance in the existing reap scenarios is unchanged.

**Check**: Build the test binary with `make build-test`, then run `env NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@review-heads go test -timeout 30m ./test/functional/...`. Every scenario passes; the untouched-review scenario's last `niwa reap` line names the instance as removed and the reviewer's-commit scenario's names it kept with `repository check:` and the commit.

**Dependencies**: None

**Files**: `internal/reviewhead/`, `internal/removal/repo.go`, `internal/removal/held.go`, `internal/removal/rule.go`, `internal/cli/watch.go`, `internal/cli/watch_continue.go`, `internal/cli/watch_discard.go`, `internal/cli/rollback_rule.go`, `internal/cli/pass.go`, `test/functional/features/reap-review-heads.feature`


### Step 2: unforced destroy of one instance refuses and names every item reap would keep

**Goal**: `niwa destroy <instance>` (named or picked) runs `removal.EvaluateHand` next to the scan and refuses on the union of both, printing one `<check> check: <evidence>` line per kept check, the scan's losses, and a next step that is never `--force`. The typed name no longer confirms past held work.

**Acceptance Criteria**:

- [ ] Unforced `niwa destroy` of an instance holding a local tag on an otherwise unheld commit exits with the refusal status, removes nothing, and prints a `repository check:` line naming the tag, byte for byte the evidence reap's keep line gives for the same sandbox.
- [ ] The same holds, each with its own named check and evidence, for an ignored file the workspace marks unique, a file outside any repository, a skip-worktree edit, and a review instance's unpushed commit; for each, `niwa reap` on the same sandbox keeps the instance with the same check name and evidence.
- [ ] `niwa destroy --json` on each of those prints reason `unpushed-work` with a `held` loss carrying `check`, `evidence` and `paths`.
- [ ] Every loss kind the scan reported before this step (dirty, untracked, unpushed, local-only, unlanded, unverified, stash, detached, external worktree, scan error) still refuses.
- [ ] The refusal's next steps name pushing or `niwa release add` for the held items; `--force` appears only as the waiver line, and only when standard input is a terminal.
- [ ] Typing the instance name at the prompt no longer removes an instance with held work; the picked-instance confirmation still appears for an instance holding nothing.
- [ ] An instance holding nothing is removed, as before this step, from inside the instance too.
- [ ] A released branch (`niwa release add`) is not named in the refusal.
- [ ] A review instance whose clone holds a stash or an untracked file, or whose review-head record has been deleted, is refused and named by destroy.

**Check**: `make build-test`, then `env NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@hand-removal go test -timeout 30m ./test/functional/...`, plus `go test ./internal/removal/ ./internal/cli/`. Every scenario passes; each held-item scenario shows destroy's refusal line and reap's keep line with the same check name.

**Dependencies**: Step 1

**Files**: `internal/removal/rule.go`, `internal/cli/hand_refusal.go`, `internal/cli/destroy.go`, `internal/cli/destroy_confirm_test.go`, `test/functional/features/hand-removal.feature`, `docs/guides/program-results.md`


### Step 3: cleanup refuses the same way, and the waivers list and record what they waive

**Goal**: `niwa cleanup` of one session runs `removal.EvaluateHand` next to its scan and refuses on the union through the same `handRefusal` destroy uses, with its own waiver line naming `--discard-unpushed`. `niwa destroy --force` and `niwa cleanup --discard-unpushed` then print one `waived <check> check: <evidence>` line per item they let go and write the same items into the removal record's new `waived` list before the first deletion.

Cleanup sets `Policy.JudgedWorktrees` from the linked worktrees it finds, as destroy does. Cleanup already judges each linked worktree itself (`newDestroyWorktrees` reads its configuration and a fresh status, and the session-aside move puts each back), so counting `.niwa/worktrees` again as outside files would refuse every session that has a clean worktree. Reap still passes a nil slice and counts `.niwa/worktrees` whole, so until the reap change in step 4 lands a hand removal judges linked worktrees one by one and reap doesn't: an instance whose only extra content is a clean linked worktree, or an empty `.niwa/worktrees`, is removed by cleanup and destroy and kept by reap. Reap's keep there is a false one, since nothing in it needs keeping, and step 4 makes reap judge worktrees the same way. The slice is non-nil even when no worktree was found, so a stray file beside the worktrees still keeps.

The step also carries destroy's half of the PRD criteria worded "cleanup and destroy each" that step 2 didn't exercise: the hold, records, settings and unreadable-repository keeps, and the instances that hold nothing (no launch record, recent interactive activity, a continued review).

**Acceptance Criteria**:

- [ ] Unforced `niwa cleanup` of a session whose instance holds a local tag on an otherwise unheld commit exits with the refusal status, removes nothing, and prints a `repository check:` line naming the tag, byte for byte the evidence reap's keep line gives for the same sandbox.
- [ ] The same holds for cleanup, each with its own named check, for an ignored file the workspace marks unique, a file `notes.txt` at the instance's top level, a skip-worktree edit, and a review instance's reviewer commit.
- [ ] A tracked file edited under an assume-unchanged flag is refused and named, with the repository check, by both `niwa cleanup` and `niwa destroy <instance>`; reap keeps the same sandbox with the same check and evidence.
- [ ] An instance holding both a local-only tag and `notes.txt`: cleanup's refusal prints a line for the repository check and a line for the outside check.
- [ ] `niwa cleanup --json` refusing a local-only tag prints reason `unpushed-work` with a `held` loss whose `check` is `repository` and whose `evidence` equals the rule's.
- [ ] Cleanup of a session whose instance holds one clean linked worktree under `.niwa/worktrees` and nothing else removes it; with a stray file beside that worktree, cleanup refuses and names the file with the outside check; and with `.niwa/worktrees` holding no linked worktree, only a stray file, cleanup refuses and names that file too.
- [ ] Cleanup and destroy of one instance each refuse and name, each with its own check: a review instance whose clone holds a stash, one whose clone holds an untracked file, and one whose review-head record was deleted (naming the pull-request clone); an instance holding `.niwa/dispatch-retain` (the hold check); an instance whose `.niwa/pids` is a file it can't read (the records check); a workspace whose `[session.removal]` settings are invalid (naming the settings); and a repository whose `.git` can't be read (naming the repository). For each, reap keeps the same sandbox.
- [ ] Cleanup and destroy of one instance each remove an instance with no launch record and nothing held, one whose dispatched session is recorded in interactive mode and was active an hour ago and holds nothing, and a review continued onto a new pull-request head whose clone holds only that head. Both refuse an instance whose session Claude Code lists as running and name the session, as before this step.
- [ ] Cleanup's refusal names pushing, `niwa release add`, or copying out and deleting for each item; without a terminal it contains neither `--force` nor `--discard-unpushed`; at a pseudo-terminal it ends with one line naming `--discard-unpushed`, and destroy's ends with one naming `--force`.
- [ ] `niwa destroy --force <instance>` on an instance holding a local-only tag and `notes.txt` removes it, prints one `waived` line for each, and its removal record's `waived` list holds both with `check`, `evidence` and `paths`; `niwa cleanup --discard-unpushed` does the same. A unit test that makes the first deletion fail shows the record, `waived` list included, already on disk.
- [ ] `niwa destroy --force` while another niwa command holds the instance's lock refuses, and `--force` with a job directory holding a symbolic link refuses, as before this step; neither writes a removal record.
- [ ] After `niwa release add` releases the only held branch, cleanup and destroy of one instance each remove the instance and its removal record names the release; a review instance holding only its pull request's head is removed by cleanup and by destroy on default flags.
- [ ] `niwa destroy` with no argument, run from a shell inside an instance holding an unpushed branch, refuses and names the branch, not a process.
- [ ] Every loss kind the scan reported before this step still refuses cleanup, and an instance holding nothing is removed by cleanup with exit 0.
- [ ] `niwa cleanup --help` and `niwa destroy --help` list the same flags as before this step.
- [ ] The `held` loss kind with its `check`, `evidence` and `paths` fields, and the removal record's `waived` field, are in `internal/clidoc` and in `docs/guides/program-results.md`, and the clidoc page test, which fails when the two disagree, passes.
- [ ] At a pseudo-terminal at a root with two instances, `niwa destroy` still asks which instance to remove; choosing the one holding an unpushed branch then refuses and names the branch, with no prompt for the instance name.

**Check**: `make build-test`, then `env NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@hand-removal go test -timeout 30m ./test/functional/...`, plus `go test ./internal/removal/ ./internal/cli/`. Every scenario passes; each cleanup held-item scenario shows cleanup's refusal line and reap's keep line with the same check name, and each waiver scenario's removal record lists what the `waived` lines printed.

**Dependencies**: Step 2

**Files**: `internal/cli/cleanup.go`, `internal/cli/hand_refusal.go`, `internal/cli/destroy.go`, `internal/cli/pass_act.go`, `internal/clidoc/`, `test/functional/features/hand-removal.feature`, `docs/guides/program-results.md`


### Step 4: destroy --workspace judges every unlisted directory and keeps one holding clones

**Goal**: `niwa destroy --workspace` and `niwa destroy` at an empty root list every directory under the root with no instance marker (`workspace.UnlistedDirs`), rename each to a niwa-owned holding name, and judge it with `EvaluateHand` and the scan's repository losses, after every listed instance is judged with releases read. Any keep, or a directory that can't be read, renames every directory back and refuses, naming each kept instance or directory; nothing is removed. A directory with no managed-files record counts the top-level names the workspace configuration has provisioning write (`Policy.ProvisionedNames`) as provisioning output.

The step also brings reap to the same answer on linked worktrees. `removalPolicy` in `internal/cli/pass.go` builds one policy for a pass and leaves `JudgedWorktrees` nil, so reap counts `.niwa/worktrees` whole and keeps an instance whose only extra content is a clean linked worktree, a keep a hand removal doesn't make. The pass sets the field on its own copy of the policy for each unit it judges, after `removalPolicy` and before `Evaluate`, from `removal.FindWorktrees` on that unit's instance through the same `judgedWorktreePaths` destroy uses; the slice is non-nil when none is found. The change is in the pass only: `removalPolicy` itself and its other callers (the watch discard and review rollbacks in `rollback_rule.go`, `worktree_verdict.go`, `worktree_destroy_gone.go`, and the hand callers, which set the field themselves) are unchanged, and the rule's nil reading stays for a caller that leaves the field unset. A judged worktree's content is still read: the rule's walk finds each linked worktree under `.niwa/worktrees` as a repository, and the repository check reads its status and branches with the hardened reads reap already uses, so an untracked file keeps with `repository check: .niwa/worktrees/<name>: untracked files: <file>` and an unpushed commit keeps naming the branch. The setting only stops the outside check from counting the worktree directories again.

**Acceptance Criteria**:

- [ ] A root holding one clean instance and a directory with a clone and no instance marker, the clone holding an unpushed commit: `niwa destroy --workspace --confirm <name>` refuses, names the directory and the commit, and the directory is back under its own name. After this refusal, and after each refusal below, the root and every listed instance are still there unchanged, the directory's files are as they were, and no entry with a holding name is left under the root.
- [ ] The same root with that clone clean and pushed and only provisioning output beside it is removed by the workspace destroy; with a `notes.txt` in the directory, the destroy refuses and names `notes.txt` with the outside check.
- [ ] The same root with the directory unreadable (mode 000) refuses and names the directory.
- [ ] An empty root holding only an unmarked directory whose clone has an unpushed commit: `niwa destroy` at the root refuses and names the commit.
- [ ] A symbolic link directly under the root, pointing at a directory outside it that holds a clone with an unpushed commit, is not followed: the workspace destroy removes the link only, and the target and its commit are still there afterwards.
- [ ] A holding-name collision: when an entry already exists at the name the rename would use, the destroy picks another name or refuses naming the entry, and never removes or overwrites that entry.
- [ ] A failed rename back is reported with both names, the root is left in place, and the exit status is the refusal status; a unit test makes the rename back fail to show it.
- [ ] A regular file with a provisioning name in an unlisted directory is not read as work, and the guide that describes the workspace destroy says so as a known limitation, next to the older-configuration one. A symbolic link with a provisioning name, or a directory where provisioning writes a file, is refused and named with the outside check.
- [ ] A directory that appears under the root after the judgment and before the removal makes the destroy refuse and name it, shown by a unit test that adds one between the two; every listed instance's lock is held until the root is gone, shown by a unit test in which a lock taken on a listed instance between the judgment and the removal is refused.
- [ ] Without a terminal and at a pseudo-terminal, a workspace-wide or empty-root refusal contains neither `--force` nor `--discard-unpushed`. Its next steps name, for an unlisted directory, reading or copying out what it holds and removing it by hand, and for a kept instance, the same steps a destroy of that instance names.
- [ ] Under `--workspace`, an instance whose only held branch is released is removed with the root; an instance holding one released and one unreleased branch refuses, naming the unreleased one.
- [ ] `niwa destroy --workspace` without `--confirm`, at a pseudo-terminal, still asks for the workspace name; with every instance and directory clean, typing it removes the root. `--force` with `--workspace` is refused, as before this step.
- [ ] `niwa reap` removes a stopped dispatched instance whose only extra content is a clean linked worktree under `.niwa/worktrees`, and one whose `.niwa/worktrees` is empty; both scenarios fail if the pass leaves `JudgedWorktrees` nil.
- [ ] `niwa reap` keeps an instance whose linked worktree holds an untracked file, with the repository check naming the worktree and the file, and one whose linked worktree holds a commit that isn't pushed, with the repository check naming the branch. In each scenario `niwa destroy` of the same sandbox refuses with the same repository-check line, beside any worktree lines of its own, as step 2's scenarios compare reap's keep line with destroy's refusal.
- [ ] `niwa reap` keeps an instance whose linked worktree's `.git` file is unreadable, and its keep line names the path under `.niwa/worktrees`, by whichever check meets it first; it never removes that instance.
- [ ] A unit test in `internal/cli/` judges two units in one pass, one holding a linked worktree and one holding none, and shows each unit's policy carries its own paths (the second an empty non-nil slice); it fails if the slice is set once per pass. The cases in `internal/removal/judged_worktrees_test.go` that pass a nil slice still expect `.niwa/worktrees` counted whole, since nil keeps that meaning for a caller that judges nothing.
- [ ] `test/functional/features/root-scope-safety.feature` carries a feature-level `@root-scope` tag, no longer relies on `--workspace` removing an unmarked directory that holds work, and its scenarios pass.
- [ ] The PRD's review-clone criteria gain the reap case, so the PRD states for reap what step 1 made true for every route: `niwa reap` removes a stopped review instance whose pull-request clone holds only the recorded head, and keeps one whose clone also holds a reviewer's commit, naming the repository check. Step 1's scenarios in `test/functional/features/reap-review-heads.feature` (tagged `@review-heads`) show both; this step changes no code for it.

**Check**: `make build-test`, then `env NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@hand-removal,@root-scope,@reap-worktrees,@review-heads go test -timeout 30m ./test/functional/...`, plus `go test ./internal/removal/ ./internal/workspace/ ./internal/cli/`. Every scenario passes; the unpushed-commit scenario's refusal names the directory and the commit, and the directory is present under its own name after the refusal; the clean-worktree reap scenario reports `reaped 1 unit` and the instance is gone afterwards, since reap prints a count and no per-instance line.

**Dependencies**: Step 2

**Files**: `internal/workspace/state.go`, `internal/removal/rule.go`, `internal/cli/destroy.go` (with `judgedWorktreePaths`), `internal/cli/pass.go`, `test/functional/features/hand-removal.feature`, `test/functional/features/root-scope-safety.feature`, a new `test/functional/features/reap-worktrees.feature` tagged `@reap-worktrees`, `docs/guides/ephemeral-session-instances.md`. `internal/removal/rule.go`'s comment on `JudgedWorktrees`, which says reap leaves it nil, is updated with the reap change; `internal/removal/outside.go` is untouched by it.


## Implementation Sequence

Steps run in order from step 1, after niwa#1057 merges. Once step 2 has
landed, steps 3 and 4 can be worked beside each other. Between steps 2 and
3, destroy refuses held work and cleanup still judges with the scan alone.
Until step 4's reap change lands, destroy and cleanup remove an instance
whose only extra content is a clean linked worktree and reap keeps it: a
window in which the roadmap's rule holds everywhere except that case, where
the hand removal is the one giving the right answer.

Steps 3 and 4 were detailed from the PRD's acceptance criteria once
step 2's work reached its terminal. Step 3 carries the cleanup criteria for
the five holdings and `--json`, the waiver criteria, and the
assume-unchanged edit step 2 didn't exercise. Step 4 carries the
unlisted-directory and empty-root criteria, the releases `--workspace`
reads, the symlink, unreadable-directory, holding-name and failed
rename-back cases, and the update to
`test/functional/features/root-scope-safety.feature`.
