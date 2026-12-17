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

### Step 3: a test run without the niwa binary fails with "no functional scenario ran" unless a unit caller opts out

TestFeatures and the direct dispatch test fail when the binary is unset, and the Makefile and CI unit steps opt out and print "functional suite not run".

### Step 4: NIWA_TEST_PATHS runs a single scenario by path:line and a selection of zero scenarios fails

path:line and colon-joined lists both parse, malformed values are rejected, zero selected prints "no scenario selected", and the testing guides describe the new rules.

## Implementation Sequence

The steps run in order. Steps 3 and 4 depend only on step 1, so either can
come before the other once step 2 is done.
