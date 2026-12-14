---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-staging-controls.md
milestone: "Staging Controls for niwa watch"
step_count: 4
---

# PLAN: staging controls for scheduled watch passes

## Status

Active

## Scope Summary

Pause and resume, a priority list, discard by source and a rolling 24-hour
staging limit for `niwa watch` passes. All four live inside the existing
pass and four new `niwa watch` subcommands, with no resident process, and
the staged cap stays as it is.

## Decomposition Strategy

Walking skeleton. Step 1 runs a real watch pass against the local git
server that stages a ready and a draft pull request, and `niwa watch staged`
lists them in priority order with their source. That crosses the search
payload's draft flag, the staged record's new fields, the source registry,
the ordering rule and a new subcommand on one poll. Each later step adds one
control on top: pause reads the source registry for its waiting keys,
discard walks the same order over one source's records, and the limit
adds a per-user ledger that the staging branch step 1 touched reserves an
entry in.

## Steps

### Step 1: the staged list shows what a pass staged, ready ones first, with its source

**Goal**: A watch pass against the local git server stages a ready and a draft pull request and records each one's source, draft flag, open time and review state; `niwa watch staged` reads those records with no network call and prints them in priority order. This crosses the search payload, the staged record, the source registry, the ordering rule and the new subcommand on one real poll.

**Acceptance Criteria**:

- [ ] After a pass stages a draft PR opened first and two ready PRs opened later, `niwa watch staged` prints the two ready PRs oldest first and then the draft, with reasons `ready, opened <t1>`, `ready, opened <t2>` and `draft, opened <t0>` (RFC 3339, UTC).
- [ ] Two ready PRs opened at the same time list by repository, then number: `a/x#9` before `a/x#10`, and `a/x` before `a/y`.
- [ ] Each row shows source `github`, `owner/repo#number`, the handle, the state the last pass's prune recorded on the record (`fresh`, `stale` or `halted`) and `niwa watch open <handle>`; a fixture with one session in each state shows all three words.
- [ ] Changing a staged PR's title, body or labels and running another pass leaves its position unchanged.
- [ ] With the GitHub endpoint unreachable and no schedule installed, the list still prints; with nothing staged it prints `nothing staged` and exits 0.
- [ ] `niwa watch staged --json` prints a `niwa.watch.staged/v1` document whose `sessions` rows match the text rows in order and fields, and the program-results guide page test passes with the new kind listed.
- [ ] A staged record written before this change (no source, draft flag, open time or state) lists as source `github` in the ready group, last within that group, with reason `opened unknown`, and in state `halted` if its continuation is halted or `fresh` otherwise.

**Check**: run `go test ./internal/watch/... ./internal/cli/...` and the new `@critical` scenario in `test/functional/features/watch-staging-controls.feature` (via `make test-functional-critical`); the scenario stages one ready and one draft PR from the local git server with stubbed Claude Code, then `niwa watch staged` shows the ready PR first with reason `ready, opened ...` and source `github`, and `--json` shows the same two rows.

**Dependencies**: None

**Files**: `internal/github/pulls.go`, `internal/watch/state.go`, `internal/watch/source.go`, `internal/watch/order.go`, `internal/cli/watch.go`, `internal/cli/watch_staged.go`, `internal/clidoc`, `docs/guides/program-results.md`, `docs/guides/watch-reviews.md`, `test/functional/features/watch-staging-controls.feature`

### Step 2: pause stops new staging in the workspace until resume, and status says so

**Goal**: `niwa watch pause` (workspace-wide, no source argument) makes every later pass in the workspace, scheduled or run by hand, poll and prune as usual but stage and continue nothing, recording what it would have done; `niwa watch resume` clears the pause and says how much arrived; `niwa watch schedule status` shows the pause. Nothing about the installed schedule changes.

What step 1 left: the pass's prune (`pruneStagedRecords`) now takes the poll index and writes each record's state, so a paused pass runs it unchanged and the pause check goes after it, before staging and before the continuation branch. The waiting map is keyed `<source>|<identity>`; add that key helper beside `SourceOf` and `RequestIdentity` in `internal/watch/source.go` rather than building the string in the pass.

**Acceptance Criteria**:

- [ ] With the workspace paused, a pass whose poll returns two never-staged PRs stages nothing, prints `staging paused since <time>: 2 waiting` (RFC 3339, UTC), and exits 0.
- [ ] While paused, a staged review whose PR has a new head and an idle session is not continued, and one whose PR closed is pruned.
- [ ] Three paused passes that see the same two PRs leave a waiting count of 2, and a paused pass whose poll returns five never-staged PRs prints `5 waiting` (the per-pass bound of three doesn't cut the count).
- [ ] With one never-staged PR and one staged PR at a new head seen while paused, resume prints `2 arrived while paused (1 new, 1 updates to staged reviews)`, and the next pass stages the new PR and continues the other.
- [ ] A PR that closed, or whose review request was removed, while paused is left out of the resume count.
- [ ] With the staged cap at 2, one live staged session and four PRs waiting at resume, the next pass stages exactly 1.
- [ ] `niwa watch schedule status`, text and `--json`, shows the paused flag, the pause time and the waiting count while paused and none after resume, with the GitHub endpoint unreachable.
- [ ] Pausing twice prints `already paused`; resuming when not paused prints `not paused`; both exit 0 and leave the pause file unchanged.
- [ ] With a pass holding the lock, pause exits non-zero after the 60-second wait naming the holder and the workspace isn't paused; resume under the same conditions exits non-zero and it stays paused.
- [ ] Pause and resume leave the systemd unit files, the crontab block and any launchd plist byte-for-byte unchanged, and a hand-run pass with no schedule installed stages nothing while paused.
- [ ] A pause file that doesn't parse fails the pass with a message naming its path, and stages nothing.

**Check**: run `go test ./internal/watch/... ./internal/cli/...` and the pause `@critical` scenario in `test/functional/features/watch-staging-controls.feature`: run `niwa watch pause`, run a pass with a new PR on the local git server and see `staging paused since ...: 1 waiting` and no staged record; read `niwa watch schedule status --json` and see the pause object; resume and see `1 arrived while paused (1 new, 0 updates to staged reviews)`; run a pass and see the PR staged.

**Dependencies**: Step 1

**Files**: `internal/watch/pause.go`, `internal/watch/source.go`, `internal/cli/watch_pause.go`, `internal/cli/watch.go`, `internal/watch/passstatus.go`, `docs/guides/watch-reviews.md`, `docs/guides/watch-scheduling.md`, `test/functional/features/watch-staging-controls.feature`

### Step 3: discard removes a source's staged reviews in one confirmed action

**Goal**: `niwa watch discard --source <name> [--yes]` takes the workspace's pass lock, lists the source's staged reviews in priority order, asks once at a terminal (or proceeds with `--yes`, or refuses with neither), then for each record runs the pre-removal check, stops the Claude Code session, removes it from the agent view and calls `discardStagedRecord`. Nothing is forced; each failure is printed with its reason, its record is kept, and the command exits 1 if any record was kept.

What steps 1 and 2 left: `watch.Order` (`internal/watch/order.go`) gives the order the staged list uses, and `watch.SourceOf` and `watch.LookupSource` (`internal/watch/source.go`) give each record's source and the registry lookup for `--source`. The registry gains the source's discard steps here, as the DESIGN describes; `github` stays the only entry. `pauseWorkspace` in `internal/cli/watch_pause.go` already resolves the workspace and takes the pass lock with the 60-second wait; reuse or generalise it (renamed to fit both callers) rather than writing a third copy. `stopSessionFunc` (`internal/cli/watch.go`) and `removeClaudeSessionFunc` (`internal/cli/destroy_session.go`) are the existing seams for the two Claude Code calls. Discard doesn't read or change the pause file: a paused workspace can still be discarded.

**Acceptance Criteria**:

- [ ] With three staged GitHub reviews (two ready, one draft), `niwa watch discard --source github --yes` prints them in the order `niwa watch staged` shows, stops and removes each session, destroys each instance, deletes each record and exits 0; `niwa watch staged` then prints `nothing staged`.
- [ ] `--source` naming an unregistered source exits non-zero, names the registered sources (`github`) and changes nothing.
- [ ] Without `--yes` and with no terminal on stdin, discard refuses with a message naming `--yes` and changes nothing; at a terminal it lists the records and asks once, and an answer other than yes changes nothing.
- [ ] The confirmation names any session with an unsubmitted review draft or a terminal attached.
- [ ] A record whose handle fails `IsSafeHandle` or whose instance path isn't one of the workspace's instances is refused before anything is removed, and its record is kept.
- [ ] When the pre-removal check refuses one record, or Claude Code refuses to stop or remove its session, or the record has no session id, or another niwa command holds its instance, that record is reported with the reason and kept, the loop goes on to the rest, and the command exits 1.
- [ ] `claude rm` is never passed the option that discards unpushed work.
- [ ] When niwa's removal rule keeps the instance, the record is still deleted and the row is reported as removed with the instance kept, not as a failure.
- [ ] The handled entry for each discarded PR stays, so the next pass doesn't stage the PR again at the head it was staged against; a new head stages it fresh.
- [ ] With a pass holding the lock, discard exits non-zero after the 60-second wait naming the holder and removes nothing.
- [ ] With nothing staged for the source, discard prints that nothing is staged and exits 0.

**Check**: run `go test ./internal/watch/... ./internal/cli/...` and the discard `@critical` scenario in `test/functional/features/watch-staging-controls.feature`: stage two PRs from the local git server with stubbed Claude Code, run `niwa watch discard --source github --yes` and see both rows removed in priority order with exit 0, `niwa watch staged` print `nothing staged`, and a following pass stage neither PR at the same head.

**Dependencies**: Step 2

**Files**: `internal/cli/watch_discard.go`, `internal/cli/watch_pause.go`, `internal/cli/watch.go`, `internal/watch/order.go`, `internal/watch/source.go`, `docs/guides/watch-reviews.md`, `test/functional/features/watch-staging-controls.feature`

### Step 4: a daily staging limit holds new staging past the rolling 24-hour count

`niwa config set watch-daily-stage-limit <n>` caps new staging across workspaces per rolling 24 hours, the pass line names what it held and when the next place frees, and status and the outcome record carry the held count.

## Implementation Sequence

The steps run in order. Step 3 needs only step 1, so it can be worked
beside step 2; step 4 follows step 2 because both change the status output
and the outcome record. The live checks on a real host run after the
release that ships the controls.
