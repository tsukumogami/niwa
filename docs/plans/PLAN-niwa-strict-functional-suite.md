---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-strict-functional-suite.md
milestone: "niwa strict functional suite"
step_count: 4
---

# PLAN: niwa strict functional suite

## Status

Active

## Scope Summary

Make niwa's functional suite fail when a scenario didn't really run: an
undefined step, a pending step outside the five named live-agent exemptions,
a skip in CI that isn't declared for the operating system, a selection of
zero scenarios, or a run with no niwa binary. Each run prints an exemption
record and a skip record, and `NIWA_TEST_PATHS` accepts `path:line`. Only
tests, the harness, CI and their docs change.

## Decomposition Strategy

Walking skeleton. Step 1 runs the full feature set with strict mode on and
crosses godog's scenario and step hooks into a run record that TestFeatures
prints and fails on, with the live-agent gates already skipping with a
reason. Every later step adds a new problem or a new input to that same
record: step 2 the skip record and the CI skip rule, step 3 the missing
binary, step 4 path parsing and the zero-selection failure, with the testing
docs updated alongside the behaviour they describe.

## Steps

### Step 1: a full functional run prints the exemption record and fails on an undefined or non-exempt pending step

**Goal**: Running the full feature set now crosses godog's scenario Before and step After hooks into a run record, which TestFeatures reports after the suite finishes as a printed exemption record, and any undefined or non-exempt pending step turns into a TestFeatures failure. Strict mode is on, and the five live-agent scenarios skip with a fixed reason instead of going pending, so a host without `codex` or `claude` still gets a green run.

**Acceptance Criteria**:

- [ ] On a host without `codex` and `claude`, `make test-functional` exits zero and its output holds exactly five lines starting with `exempt:`, one for each of the two `@codex-live` scenarios, the `@codex-discovery` scenario, the `@codex-posture` scenario and the `@claude-integration` scenario.
- [ ] Each `exempt:` line names the feature file and scenario name, gives a status of `ran`, `pending`, `skipped` or `not selected`, and carries a reason that says what the scenario needs followed by `runs in:` and a CI job name or `none`.
- [ ] On that same host the run reports zero undefined scenarios and no pending scenario, and each of the five exempt scenarios shows `skipped` with its reason rather than going pending.
- [ ] On macOS the watch-schedule cron scenario no longer ends pending, so strict mode doesn't fail a macOS run on it.
- [ ] With one added scenario whose step matches no definition, a full-suite run exits non-zero and its output names the undefined step and its scenario; with that scenario removed, the same run passes.
- [ ] With a non-exempt scenario made to return pending, the run exits non-zero and its output names that scenario.
- [ ] With an exempt scenario made to fail an assertion, the run exits non-zero.
- [ ] A unit test fails if the exemption table holds anything other than exactly five entries.
- [ ] A canary test that runs an in-memory feature with one passing, one pending and one skipping scenario through the real hooks passes only when the record reports the pending scenario as a problem naming it, the passing scenario as passed and the skipping one as skipped with its reason; if a godog change stops the hooks seeing any of those, the canary fails.

**Check**: Run `make build-test`, then `make test-functional` on a host without `codex` or `claude`. The run exits zero, `grep -c '^exempt:'` on its output prints `5`, and each of those lines carries a reason and a status. Then run `go test -run <canary test name> -v ./test/functional/` and see it pass, with its log showing the record's problem line for the pending scenario and the skip reason for the skipping one.

**Dependencies**: None

**Files**: `test/functional/run_record_test.go`, `test/functional/suite_test.go`, `test/functional/codex_agent_steps_test.go`, `test/functional/steps_test.go`, `test/functional/watch_schedule_steps_test.go`

### Step 2: skips print a reasoned skip record and an undeclared skip fails in CI

**Goal**: Every functional run prints a skip record that names each skipped scenario with a fixed reason and says whether that skip is declared for the host's operating system. With `CI` set, a skip that isn't declared fails the run by name. A full-suite run (neither `NIWA_TEST_PATHS` nor `NIWA_TEST_TAGS` set) fails on a stale exemption or declared-skip entry. The Claude integration step fails if its exempt scenario didn't run. The macOS watch-schedule cron scenario skips with a reason on any host that isn't Linux, and that skip is declared for darwin, so no macOS shard reports it pending.

What step 1 landed and this step builds on: the run record in `run_record_test.go` already records each scenario's outcome and the reason a `skipBecause` error carries, and prints the five `exempt:` lines; the cron scenario's gate already returns `skipBecause("the cron scheduler driver runs only on linux")` off Linux, so here it needs only its darwin declaration. The skip record and the declaration table go beside the exemption table in the same file. Skips that still carry no fixed reason include the bare `godog.ErrSkip` in `authority_contract_steps_test.go` (added on main after scoping) and the Codex gates that wrap a probe's text; each moves to `skipBecause` with a fixed reason. The macOS functional shards pass `NIWA_TEST_PATHS`, so the stale-entry checks run only in the full Linux job there. In `.github/workflows/test.yml`, the tool installs in the functional jobs go through `./.github/actions/ci-download` and `retry-download.sh` (niwa#956) and stay exactly as they are; this step only adds what the CI run needs to read (for example `CI` or `NIWA_TEST_REQUIRE_CLAUDE` on the job that runs the Claude integration target) and adds no tool download.

**Acceptance Criteria**:

- [ ] A run in which a non-exempt scenario skips prints a line starting `skipped:` with the feature file, the scenario name and a non-empty reason, ending in `(expected on <goos>)` when a declaration covers it and `(not declared)` otherwise.
- [ ] Every line in the skip record of the Linux functional job and of each of the four macOS functional shards has a non-empty reason, and no reason carries a probe's output or an environment value (the Codex default-model probe's reason no longer includes the model's response).
- [ ] With `CI=true` and a skip that has no declaration for the host's operating system, the run exits non-zero and prints `undeclared skip in CI: <feature>: "<scenario>": <reason>`; the same run without `CI` or `GITHUB_ACTIONS` set exits zero and still prints the skip line.
- [ ] With `CI=true` and a declaration that matches the skip's feature, scenario, operating system and reason, the run exits zero and the skip line ends in `(expected on <goos>)`. A skip in the same scenario with a different reason is reported as undeclared.
- [ ] Renaming one exempt scenario makes a full-suite run exit non-zero and print `stale exemption: <feature>: "<scenario>"`; the same rename doesn't fail a run with `NIWA_TEST_PATHS` set to another feature file.
- [ ] A declared skip that matches no scenario makes a full-suite run exit non-zero and print `stale skip expectation: <feature>: "<scenario>" on <goos>`; a run with `NIWA_TEST_PATHS` or `NIWA_TEST_TAGS` set doesn't report it.
- [ ] With `NIWA_TEST_REQUIRE_CLAUDE=1` and `claude` or `ANTHROPIC_API_KEY` missing, `make test-functional-claude-integration` exits non-zero and prints `required exempt scenario did not run: features/workspace-imports.feature: "<scenario>"`; without that variable, the same missing tool leaves the exemption line at `skipped` and the run passes.
- [ ] On macOS, the run reports the scenario `install with cron against a fake crontab, then status and remove` as `skipped:` with `(expected on darwin)`, never as pending, and on Linux it runs.
- [ ] The Linux CI functional job and all four macOS functional shards pass on the pull request.

**Check**: On Linux, run `CI=true make test-functional` and see a `skipped:` line for each skip with a reason and `(expected on linux)`, five `exempt:` lines, and a passing exit. Then make one non-exempt step return a skip with a new reason, rerun `CI=true make test-functional`, and see it exit non-zero with `undeclared skip in CI:` naming that scenario and reason; rerun without `CI` and see it exit zero. Revert the change. On the pull request, confirm each macOS functional shard passes and the shard holding `features/watch-schedule.feature` prints the cron scenario with `(expected on darwin)`.

**Dependencies**: Step 1

**Files**: `test/functional/run_record_test.go`, `test/functional/suite_test.go`, `test/functional/watch_schedule_steps_test.go`, `test/functional/codex_agent_steps_test.go`, `test/functional/launch_environment_steps_test.go`, `test/functional/session_message_steps_test.go`, `test/functional/reap_config_steps_test.go`, `test/functional/session_vet_steps_test.go`, `test/functional/authority_contract_steps_test.go`, `.github/workflows/test.yml`

### Step 3: a test run without the niwa binary fails in CI with "no functional scenario ran" and says "functional suite not run" elsewhere

**Goal**: The functional package can no longer pass quietly without its binary. With `NIWA_TEST_BINARY` unset, `TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` fail when `CI` or `GITHUB_ACTIONS` is set (the existing `runningInCI()`), with a message containing `no functional scenario ran` that names `make test-functional`. Without either variable they print the line `functional suite not run: NIWA_TEST_BINARY unset` and skip; never a bare passing line. With the binary set, nothing about either test changes. There is no opt-out variable.

What steps 1 and 2 landed and this step builds on: `TestFeatures` in `suite_test.go` already runs strict mode and reports the run record after the suite; today both binary tests call `t.Skip("NIWA_TEST_BINARY not set; run via 'make test-functional'")` (`suite_test.go`, `dispatch_authority_direct_test.go`). `runningInCI()` lives in `steps_test.go`.

The callers that run the package with no binary and must keep passing: the Linux job's `go test -race -timeout 20m ./...` and the macOS unit shard that runs every package but `internal/cli` (`xargs go test -race ...`), both in `.github/workflows/test.yml` and both with `CI` set on hosted runners; `make test` (`go test ./...`); and `make test-authority`'s unit step, whose `-run '$(AUTHORITY_UNIT_TESTS)'` matches `TestDispatchAuthorityRefusalExitsNonZeroDirect` through `Authority`. The two CI commands and the `test-authority` unit step leave the two binary tests out by name with `-skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$'` (go.mod's Go 1.26 supports `-skip`) and echo `functional suite not run: covered by the functional job` (or `by the TestFeatures line below` for `test-authority`) so the line reaches the log, since a passing package's output is hidden without `-v`. `make test` runs locally without `CI` and needs no change; if it ever runs with `CI` set it fails, which is the point. The functional jobs, the Claude integration target and every `make test-functional*` target set the binary and are untouched. The `niwa#956` install steps (`ci-download`, `retry-download.sh`) in `test.yml` stay exactly as they are. The local verification map's default `go test -race -timeout 20m ./...` (`.claude/shirabe-extensions/work-on.md` and `verification-map.json`) runs without `CI` and keeps passing on the skip line; confirm, don't change.

This step follows the coordinator's 2026-12-17 ruling, which amends the PRD's R10, R11 and package-run criterion and the design's Decision 2 in the same pull request: the failure belongs in CI, and a developer host without the binary gets an explicit skip line rather than a red check it can't clear.

**Acceptance Criteria**:

- [ ] With `NIWA_TEST_BINARY` unset and `CI=true`, `go test ./test/functional/` exits non-zero, its output contains `no functional scenario ran` and names `make test-functional`, and no `ok` line is printed for the package. The same holds with `GITHUB_ACTIONS=true` and `CI` unset.
- [ ] With `NIWA_TEST_BINARY`, `CI` and `GITHUB_ACTIONS` all unset, `go test -v ./test/functional/` exits zero and prints `functional suite not run: NIWA_TEST_BINARY unset` from `TestFeatures` and from `TestDispatchAuthorityRefusalExitsNonZeroDirect`, each reported as skipped, not passed.
- [ ] With `CI=true` and `NIWA_TEST_BINARY` unset, `go test -run TestDispatchAuthorityRefusalExitsNonZeroDirect ./test/functional/` exits non-zero with `no functional scenario ran`.
- [ ] With the binary set, `TestFeatures` and the direct test behave as before whether or not `CI` is set: the run record, strict mode and every step 2 check are unchanged.
- [ ] A `-run` that selects only unit tests (for example `go test -run TestSkipRecord ./test/functional/` with `CI=true` and no binary) exits zero.
- [ ] With `CI=true` and no binary, the Linux unit command, the macOS non-cli unit shard command and `make test-authority`'s unit step each exit zero and print a line containing `functional suite not run`; each still runs `TestCI_AuthorityRunsWithoutKoto` and the authority unit tests in the package.
- [ ] `make test` without `CI` exits zero and prints no `ok` line for `test/functional` that hides an unrun suite (`-v` shows the skip line).
- [ ] The Linux unit and functional jobs and all four macOS unit and functional shards pass on the pull request, and the Linux unit step's log shows the `functional suite not run` line.

**Check**: With `CI`, `GITHUB_ACTIONS` and `NIWA_TEST_BINARY` unset, run `go test -v ./test/functional/` and see both binary tests skip with `functional suite not run: NIWA_TEST_BINARY unset` and an exit of zero. Run `CI=true go test ./test/functional/` and see it exit non-zero with `no functional scenario ran` and no `ok` line. Run the Linux unit command from `test.yml` with `CI=true` and see it pass and print `functional suite not run`. On the pull request, confirm the Linux unit step and the macOS non-cli unit shard pass and show the line.

**Dependencies**: Step 1

**Files**: `test/functional/suite_test.go`, `test/functional/dispatch_authority_direct_test.go`, `Makefile`, `.github/workflows/test.yml`, `docs/guides/functional-testing.md`

### Step 4: NIWA_TEST_PATHS runs a single scenario by path:line and a selection of zero scenarios fails

**Goal**: `NIWA_TEST_PATHS` accepts a godog `path:line` entry beside the colon-joined lists the Makefile targets and the macOS shards already pass, so one scenario can be re-run by file and line. A run whose paths and tags select zero scenarios fails with `no scenario selected` instead of passing, as godog alone lets it. The functional-testing guide describes `NIWA_TEST_PATHS` with the `path:line` form and the rules steps 1 to 3 landed.

What steps 1 to 3 landed and this step builds on: `TestFeatures` in `suite_test.go` gets the binary through `functionalBinary(t)` (fails under `CI`/`GITHUB_ACTIONS` with `no functional scenario ran`, skips elsewhere with `functional suite not run: NIWA_TEST_BINARY unset`; there is no opt-out variable), then still builds its paths with `strings.Split(p, string(os.PathListSeparator))`, runs godog with `Strict: true`, and calls `record.report(os.Stdout, reportOpts)` on the `runRecord` in `run_record_test.go`, turning each returned problem into a `t.Error`. The record already counts selected scenarios through its Before hook and prints the `exempt:` and `skipped:` records; it has no zero-selection problem yet. The guide's "Running the tests" section now documents the unset-binary behaviour and the `-skip` pattern the CI unit commands use; it says nothing yet about `NIWA_TEST_PATHS`, the exemption table, the skip record, `skipBecause` or the CI skip rule.

The change, per the design's Decision 3: a `parseFeaturePaths(value string) ([]string, error)` in `run_record_test.go` splits the value on `:` and appends any digit-only segment to the entry before it as `:<digits>`, so `features/a.feature:12:features/b.feature` becomes `features/a.feature:12` and `features/b.feature`, and every value in use today parses exactly as it does now. It rejects, with an error naming the value, an empty segment, a digit-only first segment, and two digit-only segments in a row (`a.feature:12:34`). `TestFeatures` uses it in place of `strings.Split`, and a parse error is a `t.Fatal` before godog runs. `report` returns `no scenario selected` when the record selected zero scenarios, in every run mode (full, path-filtered or tag-filtered).

**Acceptance Criteria**:

- [ ] A table test of `parseFeaturePaths` covers a single path, the colon-joined lists the Makefile targets (`AUTHORITY_FEATURES`, the mirror-repair list) pass, `path:line`, `features/a.feature:12:features/b.feature`, and each rejected form (an empty segment, a leading digit-only segment, two digit-only segments in a row), and it runs without the binary and with `CI=true`.
- [ ] With the binary set, `NIWA_TEST_PATHS=features/<file>.feature:<line>` runs exactly one scenario, the one at that line.
- [ ] `NIWA_TEST_PATHS=features/a.feature:features/b.feature` runs both files, and `features/a.feature:<line>:features/b.feature` runs the one scenario from the first file and all of the second.
- [ ] A malformed `NIWA_TEST_PATHS` value fails `TestFeatures` with an error naming the value and runs no scenario.
- [ ] A run with `NIWA_TEST_TAGS` set to a tag no scenario carries exits non-zero and prints `no scenario selected`; so does a run with `NIWA_TEST_PATHS` set to a feature file and a line that holds no scenario.
- [ ] A unit test of `report` on a record with zero selected scenarios returns `no scenario selected`, and one with any selected scenario doesn't.
- [ ] The Makefile's path-filtered targets (`test-authority`, `test-functional-mirror-repair`, `test-functional-plugin-release-hold`, `test-install`) and every macOS functional shard still select and run their scenarios.
- [ ] `docs/guides/functional-testing.md` describes `NIWA_TEST_PATHS` with the `path:line` form and the colon-joined list, the rejected forms, `no scenario selected`, the exemption table and its `exempt:` record, the skip record and its `(expected on <goos>)` / `(not declared)` endings, `skipBecause` with a string-literal reason, the CI rule that fails an undeclared skip, and `NIWA_TEST_REQUIRE_CLAUDE`.
- [ ] The local verification command in `.claude/shirabe-extensions/work-on.md` and `verification-map.json` is confirmed against what CI runs, by reading; neither file changes in this pull request, and any drift (such as the `-skip` the Linux unit step now carries) is named in the step's summary for a follow-up.
- [ ] The Linux functional job and all four macOS functional shards pass on the pull request.

**Check**: Run `go test -run TestParseFeaturePaths -v ./test/functional/` with and without `CI=true` and see every table row pass. With the binary built (`make build-test`), run `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_PATHS=features/<file>.feature:<line> go test -v -run TestFeatures ./test/functional/` and see exactly one scenario run; run it with `NIWA_TEST_TAGS=@no-such-tag` and see it exit non-zero with `no scenario selected`. On the pull request, confirm the Linux functional job and the macOS functional shards pass.

**Dependencies**: Step 1

**Files**: `test/functional/run_record_test.go`, `test/functional/suite_test.go`, `docs/guides/functional-testing.md`

## Implementation Sequence

The steps run in order. Steps 3 and 4 depend only on step 1, so either can
come before the other once step 2 is done.
