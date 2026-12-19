---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. The review need and its wait can't merge until koto
  releases `koto wait` and koto#1028's `--ended-by-host` (v0.55.0 has
  neither), and the bunki steps land in another repository after the niwa
  steps they read; bunki's label and filter also wait on bunki#176 and
  bunki#179. Each step before those gates lands a behaviour a person can
  use on its own.
tracking_level: none
upstream: docs/designs/DESIGN-watch-session-roles.md
milestone: "watch session roles"
step_count: 10
---

# PLAN: watch-session-roles

## Status

Active

## Scope Summary

This plan builds the watch session roles design. Each review that
`niwa watch` stages becomes a `pr-reviewer` row in `niwa sessions`, read from
the staged record the watch pass writes. The review gets a `watch` mapping so
the wake can find it, with the reap's keep moved onto the staged record. It
also gets a draft reader, a follow-up through `niwa retask`, and a
single-review discard that keeps containment. Once koto ships `koto wait`
and koto#1028, the watch pass raises the review's need on the review's own
anchor, keeping one wait, naming every open need, whenever the review
session is idle. bunki then shows, filters and acts on those rows.

The niwa steps come first. The need and wait step waits on koto's release,
and the bunki steps land in the bunki repository.

## Decomposition Strategy

Walking skeleton. Step 1 stages one review from the functional tests' fake
forge with `niwa watch --once` and shows it in `niwa sessions --json` as a
`pr-reviewer` row with its cleaned title, its state and its `need`.
That crosses the only writer (the watch pass), the store (the staged record)
and the reader every other surface uses (the listing). Each later step adds
one behaviour on that row:

- the reap keep and the watch mapping;
- the role filter;
- the draft reader;
- follow-up;
- discard;
- the koto need and wait;
- bunki's button, its review view, and its label, filter and needs read.

Tests and guide text go in the step whose behaviour they cover. Each step's check also runs a scenario or test for every PRD criterion that the PRD Criteria by Step section places on it.

## Steps

### Step 1: a staged review lists as a pr-reviewer row in niwa sessions

**Goal**: A person running `niwa sessions` after a watch pass sees each staged review as its own row, marked as a pull-request reviewer, with the pull request's title and whether the draft is still current. This step crosses the watch pass (the only writer of review facts) into the staged record and out through `niwa sessions` (the reader), running on one pull request staged from the functional tests' fake forge with a title set.

**Acceptance Criteria**:

- [ ] After `niwa watch --once` stages `acme/widget#1` from the fake forge, `niwa sessions --json` exits 0 and prints a `niwa.session.list/v1` document holding exactly one row for that review, with `session_role` `pr-reviewer` and `dispatch_role` `none`.
- [ ] That row's `review` object carries `request` `acme/widget#1`, the title the fake forge served, `state` `fresh`, and `drafted_commit` and `head_commit` both equal to the pull request's head.
- [ ] While the review's first turn hasn't finished a draft, the row reads `need` `none` with no `need_reason`. Once the fake claude has written a draft and gone idle, the next `niwa watch --once` makes it read `need` `unavailable` with `need_reason` `koto-version`. A review staged with no captured session id, once its draft is non-empty and the instance's process tree is quiet, reads `unavailable` with `no-session-id` instead, and reads `none` while a stub process still runs in the instance.
- [ ] The same row carries `has_draft` `true` when the review's draft file is a regular file larger than zero bytes and `false` when it is missing or empty, `mode` `auto` and `mode_set_by` `watch`.
- [ ] After the fake forge moves the pull request's head to a new commit and `niwa watch --once` runs again, the row's `head_commit` is the new commit, `drafted_commit` is still the old one, and `state` is `stale`. Once the resumed turn has finished and written a draft after the delivery, the next `niwa watch --once` moves `drafted_commit` to the new head and `state` reads `fresh`.
- [ ] The row's `review.url` is `https://github.com/acme/widget/pull/1`, the URL built from the record's own owner, repo and number, even when the staged record has been edited to hold a different URL.
- [ ] A row that isn't a staged review, such as a session started by `niwa dispatch`, carries `session_role` `none` and no `review` object.
- [ ] When the fake forge serves a title holding an escape sequence, a C0 or C1 control character, a bidi mark and a zero-width character, both `niwa sessions --json` and the text listing show the title with all of them gone and the remaining text intact. The title `\x1b[31mfix\r\tit` lists as `fixit`, and a 2048-byte title of multi-byte characters lists cut to at most 1024 bytes of valid UTF-8.
- [ ] With a sentinel string as the title, the sentinel is absent from the review's prompt, its launch settings file and the arguments of every process the pass starts (logged by stand-ins placed first on the pass's `PATH`), appears in the staged record only as the value of its `title` field, and `niwa watch staged` lists the same order with and without it.
- [ ] A staged record written in the old shape, without `session_role`, `title`, `drafted_commit`, `head_commit` or `mode`, still loads: `niwa sessions --json` lists it with `session_role` `pr-reviewer` and an empty title. A pass that doesn't resume the review leaves the title empty. After the fake forge moves the head and the next `niwa watch --once` resumes the review, the row shows the title and both commits.
- [ ] After a test rewrites every file in the review's instance, the draft included, the row still reports `session_role` `pr-reviewer`, and it still does after a pass resumes the review on new commits.
- [ ] With the rule for permission prompts in auto sessions absent from the build, the containment settings digest, the launch options, the Claude Code permission mode and the bytes of the settings file niwa writes for the review's session equal the fixtures captured from a build of the base commit for the same inputs, and the same holds for a dispatched session.
- [ ] A staged review still lists exactly once when a mapping with no origin names its session id, as a hook-written mapping would.
- [ ] `niwa sessions` and `niwa sessions --json` exit 0 and print the review row when no `koto` is on `PATH` and the fake forge has been stopped, so the listing makes no koto call and no network call.
- [ ] `docs/guides/program-results.md` describes `session_role`, the `review` object and the words `pr-reviewer`, `watch` (for `mode_set_by`), `koto-version` and `no-session-id`, its page test checks that the documented words of `session_role` are exactly `pr-reviewer` and `none`, and the clidoc page test passes against it.
- [ ] The CI job that runs the functional suite runs on a runner with no bunki installed, and this step's scenarios pass there. Each later niwa step's scenarios join the same job.

**Check**: Add a functional scenario in a new `test/functional/features/` file modelled on `watch-staging-controls.feature`: init a workspace with `acme/widget`, set `watch_sandbox = "off"`, use the fake claude that mints a session per launch, and have the fake GitHub request a review on PR 1 with a `title` column holding plain text plus an escape sequence, a bidi mark and a zero-width character. Run `niwa watch --once` (exit 0, output contains "staged review for acme/widget#1"), then, with koto absent from `PATH` and the fake forge stopped, run `niwa sessions --json` and see exit 0, one row with `session_role: pr-reviewer`, `dispatch_role: none`, the cleaned title, `review.state: fresh`, `review.url: https://github.com/acme/widget/pull/1` and `need: none`; after the fake claude writes a draft and goes idle, another pass makes it read `need: unavailable` with `need_reason: koto-version`. A second scenario rewrites the staged record in the pre-feature shape, sees it list with an empty title, runs a pass that doesn't resume it and sees the title still empty, then moves the head, runs `niwa watch --once` again and sees the title fill in; it also dispatches one ordinary session and sees that row carry `session_role: none`. A third scenario moves the fake forge's head after the first pass and sees `state: stale` after the second, with the fake claude holding the resumed turn open; it then releases the turn, has it write a draft, runs a third pass and sees `drafted_commit` equal the new head and `state: fresh`. The fake forge's `title` column and head move, koto left off `PATH`, the stopped forge and the old-shape record rewrite are new step definitions. Run `make test-functional` and see all three scenarios pass. `go test ./internal/watch/... ./internal/cli/...` passes, including the cleaner tests for the escape-sequence and 2048-byte titles, the sentinel test, the instance-rewrite test and the base-commit fixture comparison for the settings file, settings digest, launch options and permission mode.

**Dependencies**: None

**Files**: `internal/watch/state.go`, `internal/watch/clean.go` and its test, `internal/cli/watch.go`, `internal/cli/sessions_cmd.go`, `internal/cli/testdata/` (the base-commit fixtures), `internal/clidoc`, `docs/guides/program-results.md`, `.github/workflows/` (the functional job's runner, only if it installs bunki today), `test/functional/features/watch-session-roles.feature`, `test/functional/watch_staging_steps_test.go`, `test/functional/watch_session_roles_steps_test.go`

### Step 2: a review keeps its instance through a reap and its session is found by a watch mapping

**Goal**: A staged review's instance survives `niwa reap` and `niwa retire` because its staged record names it, not because no mapping does, and the keep fails closed when that record can't be read or is missing. Once that holds, every watch pass gives each staged review with a session id a mapping in `.niwa/sessions/` with origin `watch` and the record's reap key, so the review's session can be found there, a hook-written mapping for the same session no longer blocks it (issue #1211), and nothing about the review reads as dispatched.

**Acceptance Criteria**:

- [ ] With a staged review whose instance has no mapping, `niwa reap` keeps the instance and its output names the staged review as the reason, worded as today's review keep; the instance directory is still on disk afterwards.
- [ ] With a staged review whose instance has a `watch` mapping, `niwa reap` keeps the instance with the same wording, and still keeps it after the review's Claude Code session is deleted.
- [ ] `niwa retire` on a staged review's instance doesn't remove it, and names the staged review as what keeps it.
- [ ] With a staged record that can't be read or decoded, `niwa reap` keeps the instance and its output names the unreadable record as the reason.
- [ ] With a `watch` mapping whose staged record is missing, `niwa reap` keeps the instance and its output names the missing record as the reason.
- [ ] After a watch pass stages a review that has a session id, `.niwa/sessions/` holds one mapping for that session with `"origin": "watch"`, the instance path, a `reap_key` equal to the reap key on the staged record, and no dispatch id.
- [ ] A staged review that had no mapping before this change gets its `watch` mapping on the next pass, and a review with no session id, or whose instance a discard already removed, gets none.
- [ ] When a hook-written mapping (no origin) already exists for the review's session, the next pass replaces it with the `watch` mapping; when a `dispatch` mapping exists for that session, the pass leaves it in place and its status line names the conflict.
- [ ] Running `niwa instance from-hook` for a session that has a `watch` mapping leaves the mapping file unchanged, as it does for a `dispatch` one.
- [ ] `niwa authority check` for the review's session reports it as not dispatched with reason `watch-mapping`, holds no grant, and the observer writes no marker for it.
- [ ] `niwa sessions --json` still shows exactly one row for the review, with `session_role` `pr-reviewer`, whether its mapping is absent, hook-written or `watch`.
- [ ] `niwa watch discard` on the review removes its `watch` mapping along with the staged record, leaving no mapping behind.
- [ ] `docs/guides/authority-grants.md` lists `watch-mapping` among the reasons `check` gives, and `docs/guides/ephemeral-session-instances.md` says a review is kept on its staged record and names the two fail-closed keeps.

**Check**: Run `make test-functional` with the new scenarios beside `reap-session-keep.feature` and `watch-staging-controls.feature`: a pass stages a review, then `niwa reap` keeps its instance once with no mapping and once with its `watch` mapping (output names the staged review, instance still on disk); a reap with the staged record made unreadable, and one with the record removed under a `watch` mapping, both keep the instance and name why; a hook-written mapping for the review's session is replaced by one with `"origin": "watch"` and the record's `reap_key` after the next pass, and `niwa instance from-hook` run afterwards leaves it unchanged. Each scenario ends with `niwa sessions --json` showing one `pr-reviewer` row for the review. `go test ./...` passes, including the `bindSession` test that reads a `watch` mapping as reason `watch-mapping`.

**Dependencies**: Step 1

**Files**: `internal/workspace/session_map.go`, `internal/cli/on_reap.go`, `internal/cli/instance_from_hook.go`, `internal/authority/bind.go`, `docs/guides/authority-grants.md`, `docs/guides/ephemeral-session-instances.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go` (the unreadable-record, removed-record and hook-mapping setups are new step definitions)

### Step 3: niwa sessions filters by --session-role and shows a ROLE column

**Goal**: A person can list only the pull-request reviews, or only everything else, and the table says which row is which, so a review is never mistaken for a dispatched worker.

**Acceptance Criteria**:

- [ ] With one staged review and one dispatched session listed, `niwa sessions --session-role pr-reviewer --json` prints exactly the review's row, and `--session-role none --json` prints exactly the dispatched row.
- [ ] `niwa sessions --session-role worker` exits 2 with a usage error naming the two accepted words, and prints no rows.
- [ ] `--session-role pr-reviewer --session-role none` lists both rows, and each form gives the same rows in text and with `--json`.
- [ ] `--session-role ""`, `--session-role pr-reviewer --session-role bogus` and `niwa sessions <target> --session-role pr-reviewer` each exit 2 with a usage error and print no rows.
- [ ] The text table has a ROLE column that reads `pr-reviewer` for the review and the dispatched session's own `dispatch_role` word (`manager` for one dispatched as a manager), and each review row prints its request and title.
- [ ] In a workspace where no review was ever staged, `niwa sessions` and `--session-role pr-reviewer` exit 0, and the latter prints no rows.
- [ ] `docs/guides/program-results.md` documents `--session-role`, and neither of the two passages that read as if reviews were already listed remains: the line that a session gets `dispatch_role` `none` when "niwa didn't dispatch it (a `niwa watch` review ...)", and the `niwa sessions` help's "Other rows, niwa watch reviews among them, show a dash".
- [ ] `niwa sessions --help` names `--session-role` and its two words.

**Check**: Add a scenario to `watch-session-roles.feature` that stages a review, dispatches one session, and runs the two `--session-role` forms, the bad word and the text table, matching the rows and the ROLE cells exactly. A clidoc page test fails if either old passage is still in the guide or the help. Run `make test-functional` and `go test ./internal/cli/... ./internal/clidoc/...` and see them pass.

**Dependencies**: Step 1

**Files**: `internal/cli/sessions_cmd.go`, `internal/clidoc`, `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go`

### Step 4: niwa watch draft prints a review's draft

**Goal**: A person can read what a review drafted, by its handle, session id or short id, without opening the review's instance and with nothing in the draft able to drive their terminal.

**Acceptance Criteria**:

- [ ] `niwa watch draft <handle>` prints the draft text and exits 0; the same holds for the review's session id and its short id.
- [ ] A draft holding `a\x1b[1mb\r\nc\td` prints as `ab`, a newline, then `c`, a tab and `d`.
- [ ] `niwa watch draft --json <handle>` prints one document carrying `request`, `url`, `title`, `drafted_commit`, `head_commit`, `state`, `has_draft` and `text`, documented in `docs/guides/program-results.md`.
- [ ] With no draft, or an empty one, the command exits 1 and says the review has no draft.
- [ ] A name matching no review exits 2 and says so; a name matching two reviews in different workspaces exits 2 and names each candidate with its workspace.
- [ ] With the draft path replaced by a symlink to a file outside the instance, by a FIFO, or by a directory, the command prints nothing from it and exits 1, and the listing's `has_draft` reads `false`. A draft larger than 1 MiB prints only its first 1 MiB.
- [ ] `niwa sessions <handle>` and `niwa sessions <handle> --last-message` reach the review through the same resolver.
- [ ] `niwa mode set`, `niwa authority change`, the observer's act and the workspace answers lookup, each given a staged review's handle and then its session id, refuse with `not-dispatched` and change nothing.
- [ ] Run under `unshare -n`, `niwa sessions`, `niwa sessions --session-role pr-reviewer` and `niwa watch draft <handle>` succeed, and their output equals the output of the same commands with the network enabled.
- [ ] `niwa watch draft --help` describes the command and its three name forms.

**Check**: Add scenarios to `watch-session-roles.feature` for each name form, the cleaned draft, `--json`, no draft, the unknown and the ambiguous name, and the symlink, FIFO and directory swaps. `go test ./internal/cli/...` passes, with a table test that drives each `resolveDispatchedSession` caller (`session_facts.go`, both `mode.go` sites, `authority_change.go`, `observe.go`, `answers_mode.go`) with a staged review's handle and session id and expects `not-dispatched`. A test marked to run only where `unshare -n` is allowed compares the three commands' output with and without the network; CI runs it on Linux. Run `make test-functional` and see the scenarios pass.

**Dependencies**: Step 1

**Files**: `internal/cli/watch_draft.go` (new) and its test, `internal/cli/review_resolve.go` (new, `resolveReview`) and its test, `internal/cli/session_facts.go`, `internal/cli/sessions_cmd.go`, `internal/watch/clean.go`, `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go`

### Step 5: niwa retask sends a follow-up to a review

**Goal**: A person can send a review a follow-up with `niwa retask`. The review gets exactly that text as its next turn, under the same containment checks a pass applies, and a follow-up that can't run safely is refused with nothing sent.

**Acceptance Criteria**:

- [ ] `niwa retask -- <handle> <text>` resumes the review's session, the fake claude's next turn is exactly `<text>`, and `--json` reports the outcome in the existing `niwa retask` result shape.
- [ ] After the follow-up, `drafted_commit` and `dispatched_sha` are unchanged, and a new draft changes only the draft digest.
- [ ] Each of the five cases refuses with exit non-zero, nothing sent, and its own word in text and in the `niwa.refusal/v1` document: a held instance lock gives `review-locked`; the fake claude working on a turn gives `review-working`; no session id gives `no-session-id`; saved launch options changed after staging give `options-drift`; a changed containment settings file gives `settings-drift`.
- [ ] A review staged before this feature, with no `launch_options_digest`, is refused with `invalid-record` until a pass records one.
- [ ] A refused or failed follow-up leaves the draft, the staged record and the need as they were and says so, and the review stays listed and discardable; one with no known session id can be discarded once no session is listed in its instance.
- [ ] The follow-up runs through `retaskCore` with caller kind `review-followup`, and the core's review guard re-applies the review's settings before the turn, as a continuation's preWake does.
- [ ] After a follow-up, the row still reports `session_role` `pr-reviewer`.
- [ ] niwa's existing review containment tests (egress, MCP, out-of-instance write, `gh pr review` and `gh pr comment`, session reach) pass against a staged review with the role and mode recorded, and again after a follow-up wake.
- [ ] `docs/guides/program-results.md` lists the five refusal words and `invalid-record` for this command, and `niwa retask --help` says a review can be named.

**Check**: Add a scenario per refusal plus one successful follow-up to `watch-session-roles.feature`, each asserting the refusal word, the exit code and that the fake claude received no turn. Extend the containment test set to run once after a follow-up wake. Run `make test-functional` and `go test ./internal/cli/...` and see them pass.

**Dependencies**: Step 2, Step 4

**Files**: `internal/cli/retask.go` and its test, `internal/cli/watch.go` (the shared review guard), `internal/watch/state.go` (`launch_options_digest`), `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go`, the containment tests under `test/functional/`

### Step 6: niwa watch discard removes one review in a probed order

**Goal**: A person can discard one review by name, never forced. The checks run first, the steps run in a fixed order, and a rerun finishes a discard that stopped part way.

**Acceptance Criteria**:

- [ ] `niwa watch discard --yes -- <handle>` discards that review alone: it marks the pull request handled at `head_commit`, stops and removes the session, removes the instance, the `watch` mapping and the staged record, in that order, and exits 0. Another staged review is untouched.
- [ ] A review that fails a check (another holder of the pass or instance lock, a failed handle or path check, unpushed work) is kept whole, named with its reason, and the command exits 1.
- [ ] A review with no known session id is discarded once no session is listed in its instance; until then discard keeps it whole, names the sessions and exits 1. The same command finishes it once those sessions are removed.
- [ ] With a stand-in that fails the instance removal, the command exits 1 naming what's left, and the mapping and record are still there. A rerun on the same handle does only the steps whose target remains and exits 0 printing the review as discarded.
- [ ] The staged record is deleted only after the instance is gone, so the review keeps its handle until nothing else is left.
- [ ] On a terminal without `--yes`, the command asks once, naming the handle, request and title and whether a draft exists. Off a terminal without `--yes` or `--json` it exits 2. A name with `--source` is a usage error.
- [ ] `--json` prints each review discarded or kept, with the reason for each one kept, documented in `docs/guides/program-results.md`.
- [ ] `niwa watch discard --source github --yes` runs the same steps for each review and exits 1 when it keeps any.
- [ ] `niwa cleanup` given a review refuses, names `niwa watch discard <handle>`, and changes nothing.
- [ ] `niwa watch discard --help` names the single-review form.

**Check**: Add scenarios to `watch-session-roles.feature` for the single discard, each check failure, the failed removal and its rerun, the prompt and the off-terminal refusal, `--json`, `--source`, and the `cleanup` refusal. `go test ./internal/cli/...` passes with a test that stops the list at each step and reruns it. Run `make test-functional` and see the scenarios pass.

**Dependencies**: Step 2, Step 4

**Files**: `internal/cli/watch_discard.go` and its test, `internal/cli/cleanup.go`, `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go`

### Step 7: a review raises its need on its own anchor and keeps one host-attested wait while idle

**Goal**: Once koto ships `koto wait` and koto#1028, a finished draft puts a `review` need in the person's list, raised on the review's own anchor, and koto holds one wait naming every open need whenever the review is idle. Every turn niwa sends a review ends the wait first, whichever path sends it.

**Acceptance Criteria**:

- [ ] `KotoReviewNeedMinVersion` names the koto release that carries `koto wait` and `--ended-by-host`; with an older koto the row reads `unavailable` with `koto-version`, as in step 1.
- [ ] Each clause of the PRD's AC47 passes against a real koto in a temporary `HOME`, with stand-ins for the failure cases: the raise and its wait, the raise while working, replacement and its two failure orders, the refused wait, the clear before a follow-up's and a continuation's first transcript event, the refused clear, the pass that ends a wait on a turn niwa didn't send, discard with and without a withdrawal failure, settling, and the wait ended once no need is open.
- [ ] `retaskCore`, driven against a staged review with an open need once for each caller kind it serves (the list read from the core), either refuses with nothing sent or shows `koto wait show` cleared and the settings re-applied before the turn's first transcript event. A failed clear refuses with `wait-clear-failed`.
- [ ] The anchor is opened with the review's reap key as its observed key; an anchor whose observed key differs gives `need: unavailable` with `anchor-foreign` and no raise.
- [ ] A need raised just before a crash is adopted on the next pass through `pending_raise`, and no second need is raised.
- [ ] A review's sandboxed agent can't write, change or end the need or the wait: its attempts are refused and koto's record is unchanged.
- [ ] The need's content as koto returns it holds no draft sentinel: a draft holding a sentinel is followed by a pass and a follow-up, and the sentinel is absent from every prompt, launch settings file and staged record niwa writes, from the arguments of every process the pass starts, and from the need.
- [ ] Two otherwise identical passes, one with a finished draft and one without, differ, outside each pass's lock, log and outcome record, only in the review's staged record under `.niwa` and in the koto store under the review's koto session, and the first pass's process log holds nothing the second's doesn't apart from `koto` calls.
- [ ] Discard withdraws every open review and permission-prompt need before it marks the pull request handled, and ends the wait only after koto lists none open.
- [ ] `docs/guides/session-watcher.md` says a review carries a host-attested wait, and `docs/guides/program-results.md` lists `anchor-foreign`, `invalid-record`, `too-many-needs`, `raise-failed`, `withdraw-failed`, `wait-failed`, `clear-failed` and `wait-clear-failed`.

**Check**: `go test ./internal/watch/... ./internal/cli/...` passes, including the caller-kind table test, the raiser check, the sandbox check and the two-pass comparison, all against a real koto at the minimum version in a temporary `HOME`. `make test-functional` passes with an AC47 scenario per clause. The test fails to build or fails if a caller kind is added to the core without a row.

**Dependencies**: Step 5, Step 6

**Gate**: a koto release carrying `koto wait` and koto#1028's `--ended-by-host`.

**Files**: `internal/watch/kotoneed.go` (new) and its test, `internal/cli/watch_need.go` (new) and its test, `internal/cli/retask.go` (the review guard's clear), `internal/cli/watch_discard.go` (the withdraw and clear steps), `internal/cli/watch.go`, `docs/guides/session-watcher.md`, `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_session_roles_steps_test.go`

### Step 8: bunki shows an Integrations button

**Goal**: In bunki, a person can open the Integrations screen from a topbar button, in place of the session view, and return.

**Acceptance Criteria**:

- [ ] The topbar shows an Integrations button; choosing it shows the Integrations screen in place of the session view, and choosing it again, or the session view, returns.
- [ ] The window's files touched by window mode and window waits (bunki#176, bunki#179) aren't changed.

**Check**: A UI test in bunki clicks the button and asserts which view is shown each way; bunki's test suite passes.

**Dependencies**: None

**Files** (bunki): the topbar component, `App` view state, the Integrations screen component, and their tests

### Step 9: bunki shows review rows with their draft and discard

**Goal**: In bunki, a review row shows its title and "started by niwa", opening it shows the draft and whether it's out of date, and the person can send a follow-up or discard the review from there.

**Acceptance Criteria**:

- [ ] `tasks.Session` and `pagedata.TaskEntry` carry `session_role` and the `review` block; `schema/bunki.task-list.v1.json` and `ui/src/types.ts` match, and against a niwa without them the row shows nothing new and no error.
- [ ] A review row shows its title and "started by niwa".
- [ ] Opening a review shows a draft panel above the conversation, read through `niwarun.WatchDraft` (`niwa watch draft --json -- <handle>`) and rendered as plain text, with an "out of date" line when `state` is `stale`.
- [ ] A follow-up from the review view runs `niwa retask --json -- <handle> <text>`, and a refusal word is shown to the person.
- [ ] Remove on a PR reviewer row asks bunki's own confirmation, naming each review and saying nothing is sent to GitHub, then runs `niwarun.WatchDiscard` (`niwa watch discard --json --yes -- <handle>`) once per review instead of `cleanup`, and shows each as discarded or kept with its reason.
- [ ] bunki's readonlycheck accepts the two new runners' argument shapes and refuses any other shape for them.
- [ ] A follow-up sent from bunki to a review in the live run is contained as one sent with `niwa retask` is.

**Check**: bunki's Go tests cover the row decoding, both runners and their readonlycheck shapes; its UI tests cover the panel, the stale line, the follow-up and the discard confirmation, against a stubbed niwa that prints recorded documents. bunki's test suite passes.

**Dependencies**: Step 4, Step 5, Step 6

**Files** (bunki): `internal/tasks`, `internal/pagedata`, `internal/niwarun` (`WatchDraft`, `WatchDiscard`), the readonlycheck shapes, `schema/bunki.task-list.v1.json`, `ui/src/types.ts`, the review view and remove confirmation components, and their tests

### Step 10: bunki labels and filters review rows and reads their needs

**Goal**: In bunki, review rows carry a "PR reviewer" label, the list can be filtered by role without any count changing, and a review's needs show in its own tree.

**Acceptance Criteria**:

- [ ] A row shows its `dispatch_role` word, else "PR reviewer" when `session_role` is `pr-reviewer`, else nothing; the tree's role sort still reads `dispatch_role` alone.
- [ ] The role filter, kept in localStorage beside the Tree/Flat choice, offers All plus each role a listed row carries, and the tree, flat list and band skip non-matching rows as they draw and say how many they hid.
- [ ] With three needs listed, the counts stay the same on All, on PR reviewer and on each coordination role.
- [ ] For a review row, bunki reads needs at `review.koto_session` only when it is exactly `anchor-<session id>` for the row's own session id, runs `koto decisions open --person owner --at <anchor> --format v1`, and attributes each need to the review's tree. A row whose `koto_session` is empty or doesn't match shows no needs and no error.

**Check**: bunki's UI tests pin the label, the filter and the PRD's three-needs count example; its Go tests cover the anchor check and the needs read against a stubbed koto. bunki's test suite passes.

**Dependencies**: Step 7, Step 9

**Gate**: the koto release step 7 waits on, for the needs read; bunki#176 and bunki#179, for the label and filter.

**Files** (bunki): `ui/src/lineage.ts` (unchanged sort, tested), `TaskListHeader`, `TaskList`, `Home`, the label component, the needs read in the core, and their tests

## Implementation Sequence

The steps run in order, with these exceptions:

- Steps 3 and 4 need only step 1, so they can run beside step 2.
- Step 5 needs steps 2 and 4: the mapping the core reads and the resolver.
- Step 6 needs steps 2 and 4: the mapping it deletes and the resolver it names a review with.
- Step 7 needs steps 5 and 6, since it adds the wait clear to the review guard every turn passes and the withdraw and clear to discard, and it waits for koto's release.
- Step 8 needs nothing and can start at any time in bunki.
- Step 9 needs steps 4, 5 and 6.
- Step 10 needs step 9 and step 7 (its needs read uses the anchor step 7 opens, behind the koto release), and waits for bunki#176 and bunki#179.

## PRD Criteria by Step

Every acceptance criterion in the PRD is placed on one step, or split across the steps named. A step is done only when each criterion placed on it passes as the PRD writes it, every clause included; the step's own criteria above add to those and never replace them. A [live] criterion is placed by its pre-release check, which the step runs; its live run happens once before release. A [bunki] criterion runs in bunki's suite.

- Step 1: AC1 (pre-release check), AC2, AC6, AC7, AC8, AC10, AC11 (instance rewrite and resume), AC12, AC17 (the listed row), AC44 (the job, which later niwa steps join), AC50.
- Step 2: AC48, AC49.
- Step 3: AC3, AC4, AC5, AC9, AC46 (the passages, the `session_role` page test and the `niwa sessions` help).
- Step 4: AC13, AC14, AC15, AC16 (the draft cleaning), AC17 (`niwa sessions <handle>`), AC18, AC45, AC46 (the `niwa watch draft` help).
- Step 5: AC11 (after a follow-up), AC24 (pre-release check), AC25, AC26 (all but the discard after each refusal), AC29 (the `niwa retask` half), AC33 (pre-release check), AC46 (the `niwa retask` help).
- Step 6: AC26 (the discard after each refusal), AC27, AC30 and AC30a (each of the three without its koto clauses), AC28, AC29 (the `niwa watch discard` half), AC31, AC32, AC46 (the `niwa watch discard` help).
- Step 7: AC16 (the sentinel through a pass, a follow-up and the need), AC19 (pre-release check), AC20, AC21, AC22, AC22a (pre-release check), AC23, AC27, AC30 and AC30a (the koto clauses of each of the three), AC47, AC51 (pre-release check).
- Step 8: AC42.
- Step 9: AC38 (the draft panel and stale note), AC39, AC40, AC41 (title and draft).
- Step 10: AC34, AC35, AC36, AC37, AC38 (the needs read at `review.koto_session` and Waiting on you), AC41 (label and need count), AC43.
