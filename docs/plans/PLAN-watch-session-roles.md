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
`pr-reviewer` row with its cleaned title, its state and `need: unavailable`.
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

Tests and guide text go in the step whose behaviour they cover.

## Steps

### Step 1: a staged review lists as a pr-reviewer row in niwa sessions

**Goal**: A person running `niwa sessions` after a watch pass sees each staged review as its own row, marked as a pull-request reviewer, with the pull request's title and whether the draft is still current. This step crosses the watch pass (the only writer of review facts) into the staged record and out through `niwa sessions` (the reader), running on one pull request staged from the functional tests' fake forge with a title set.

**Acceptance Criteria**:

- [ ] After `niwa watch --once` stages `acme/widget#1` from the fake forge, `niwa sessions --json` exits 0 and prints a `niwa.session.list/v1` document holding exactly one row for that review, with `session_role` `pr-reviewer` and `dispatch_role` `none`.
- [ ] That row's `review` object carries `request` `acme/widget#1`, the title the fake forge served, `state` `fresh`, `drafted_commit` and `head_commit` both equal to the pull request's head, `need` `unavailable` and `need_reason` `koto-version`.
- [ ] The same row carries `has_draft` `true` when the review's draft file is a regular file larger than zero bytes and `false` when it is missing or empty, `mode` `auto` and `mode_set_by` `watch`.
- [ ] After the fake forge moves the pull request's head to a new commit and `niwa watch --once` runs again, the row's `head_commit` is the new commit, `drafted_commit` is still the old one, and `state` is `stale`. Once the resumed turn has finished and written a draft after the delivery, the next `niwa watch --once` moves `drafted_commit` to the new head and `state` reads `fresh`.
- [ ] The row's `review.url` is `https://github.com/acme/widget/pull/1`, the URL built from the record's own owner, repo and number, even when the staged record has been edited to hold a different URL.
- [ ] A row that isn't a staged review, such as a session started by `niwa dispatch`, carries `session_role` `none` and no `review` object.
- [ ] When the fake forge serves a title holding an escape sequence, a C0 or C1 control character, a bidi mark and a zero-width character, both `niwa sessions --json` and the text listing show the title with all of them gone and the remaining text intact.
- [ ] A staged record written in the old shape, without `session_role`, `title`, `drafted_commit`, `head_commit` or `mode`, still loads: `niwa sessions --json` lists it with `session_role` `pr-reviewer` and an empty title, and after the next `niwa watch --once` the same row shows the title and both commits.
- [ ] A staged review still lists exactly once when a mapping with no origin names its session id, as a hook-written mapping would.
- [ ] `niwa sessions` and `niwa sessions --json` exit 0 and print the review row when no `koto` is on `PATH` and the fake forge has been stopped, so the listing makes no koto call and no network call.
- [ ] `docs/guides/program-results.md` describes `session_role`, the `review` object and the words `pr-reviewer`, `watch` (for `mode_set_by`) and `koto-version`, and the clidoc page test passes against it.

**Check**: Add a functional scenario in a new `test/functional/features/` file modelled on `watch-staging-controls.feature`: init a workspace with `acme/widget`, set `watch_sandbox = "off"`, use the fake claude that mints a session per launch, and have the fake GitHub request a review on PR 1 with a `title` column holding plain text plus an escape sequence, a bidi mark and a zero-width character. Run `niwa watch --once` (exit 0, output contains "staged review for acme/widget#1"), then, with koto absent from `PATH` and the fake forge stopped, run `niwa sessions --json` and see exit 0, one row with `session_role: pr-reviewer`, `dispatch_role: none`, the cleaned title, `review.state: fresh`, `review.url: https://github.com/acme/widget/pull/1`, `need: unavailable` and `need_reason: koto-version`. A second scenario rewrites the staged record in the pre-feature shape, sees it list with an empty title, runs `niwa watch --once` again and sees the title fill in; it also dispatches one ordinary session and sees that row carry `session_role: none`. A third scenario moves the fake forge's head after the first pass and sees `state: stale` after the second, with the fake claude holding the resumed turn open; it then releases the turn, has it write a draft, runs a third pass and sees `drafted_commit` equal the new head and `state: fresh`. The fake forge's `title` column and head move, koto left off `PATH`, the stopped forge and the old-shape record rewrite are new step definitions. Run `make test-functional` and see all three scenarios pass.

**Dependencies**: None

**Files**: `internal/watch/state.go`, `internal/cli/watch.go`, `internal/cli/sessions_cmd.go`, `internal/clidoc`, `docs/guides/program-results.md`, `test/functional/features/watch-session-roles.feature`, `test/functional/watch_staging_steps_test.go`, `test/functional/watch_session_roles_steps_test.go`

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

`niwa sessions --session-role pr-reviewer` lists only reviews, `--session-role none` lists the rest, and the table shows a ROLE column.

### Step 4: niwa watch draft prints a review's draft

`niwa watch draft` prints a review's draft text, or its `--json` document, by handle, session id or short id, and refuses a name that matches more than one review.

### Step 5: niwa retask sends a follow-up to a review

`niwa retask -- <review> <text>` resumes a review's session with a follow-up, and refuses with review-locked, review-working, no-session-id, options-drift or settings-drift.

### Step 6: niwa watch discard removes one review in a probed order

`niwa watch discard -- <review>` removes one review through probed steps, a rerun finishes a stopped discard, and `niwa cleanup` refuses a review and names discard.

### Step 7: a review raises its need on its own anchor and keeps one host-attested wait while idle

Once koto ships `koto wait` and koto#1028, a finished draft raises a `review` need on the review's own anchor, one wait naming every open need is kept whenever the review session is idle, and the wait is cleared before any turn.

### Step 8: bunki shows an Integrations button

In bunki, an Integrations button in the window opens the Integrations screen in place of the session view.

### Step 9: bunki shows review rows with their draft and discard

In bunki, review rows carry `session_role` and the `review` block, open the draft through `niwa watch draft --json`, send a follow-up through `niwa retask`, and discard through `niwa watch discard --json`.

### Step 10: bunki labels and filters review rows and reads their needs

In bunki, review rows show the role label, the list filters by role while drawing once bunki#176 and bunki#179 land, and a review's needs are read at `review.koto_session`.

## Implementation Sequence

The steps run in order, with these exceptions:

- Steps 3 and 4 need only step 1, so they can run beside step 2.
- Step 5 needs step 4, for the review resolver.
- Step 6 needs steps 2 and 4: the mapping it deletes and the resolver it names a review with.
- Step 7 needs steps 5 and 6, since it adds the wait clear to the follow-up's wake and the wait clear to discard, and it waits for koto's release.
- Step 8 needs nothing and can start at any time in bunki.
- Step 9 needs steps 5 and 6.
- Step 10 needs step 9 and waits for bunki#176 and bunki#179.
