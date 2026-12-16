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

`niwa cleanup` refuses and names held work as destroy does, and `--force` and `--discard-unpushed` print and record each item they waive.


### Step 4: destroy --workspace judges every unlisted directory and keeps one holding clones

Workspace-wide destroy reads each directory with no instance marker first and refuses, naming its unpushed commit, before removing anything.


## Implementation Sequence

Steps run in order from step 1, after niwa#1057 merges. Once step 2 has
landed, steps 3 and 4 can be worked beside each other. Between steps 2 and
3, destroy refuses held work and cleanup still judges with the scan alone.

Steps 3 and 4 are outlines here by the step-plan format; each is detailed
from the PRD's acceptance criteria before its work starts. Step 3 takes the
cleanup criteria for the five holdings and `--json`, and the waiver
criteria. Step 4 takes the unlisted-directory and empty-root criteria, the
releases `--workspace` reads, the symlink and unreadable-directory cases,
and the update to `test/functional/features/root-scope-safety.feature`. The plan's owner
details step 3 after step 2's work reaches its terminal, and step 4 the same
way, each in a commit that touches only this plan.
