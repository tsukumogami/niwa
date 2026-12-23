---
schema: design/v1
status: Current
problem: |
  The functional suite's single entry point, TestFeatures, runs godog without
  strict mode, so undefined and pending steps end their scenarios without
  failing the run, and it calls t.Skip when NIWA_TEST_BINARY is unset, so a
  plain go test prints ok for the package. The harness keeps no account of
  which scenarios ran, skipped or went pending, so nothing can tell a reader
  what a green run covered, and its path handling splits a godog path:line
  filter into two paths.
decision: |
  Turn on godog strict mode and add a run record to the harness, fed by the
  scenario Before hook and the step After hook. One committed Go file holds
  the five live-agent exemptions and the per-OS declared skips; the
  live-agent and macOS watch-schedule gates skip with a fixed reason instead
  of going pending. After the run, TestFeatures prints an exemption record
  and a skip record and fails on zero selected scenarios, stale entries in a
  full-suite run, undeclared skips in CI and a required exempt scenario that
  didn't run. TestFeatures and the direct dispatch test fail without the
  binary in CI and skip with a "functional suite not run" line elsewhere;
  the CI unit callers leave them out by name, and NIWA_TEST_PATHS
  rejoins digit-only segments so path:line works beside colon-joined lists.
rationale: |
  Only a record inside the harness sees each scenario's outcome, so it alone
  can print ran, skipped or not selected, detect stale entries and fail a CI
  skip by name; tag exclusion hides scenarios from every hook, a separate job
  can't run them without codex, and per-gate CI branches scatter the policy.
  Failing in the two binary tests rather than in TestMain keeps a -run of
  unit tests working, and the opt-out keeps the authority unit tests and the
  CI koto check in the package. The path parser keeps every existing caller
  unchanged.
upstream: docs/prds/PRD-niwa-strict-functional-suite.md
decision_provenance: inline-resolved
---

# DESIGN: niwa strict functional suite

## Status

Current

## Context and Problem Statement

Every functional scenario in niwa runs through one Go test, `TestFeatures` in
`test/functional/suite_test.go`. It builds a `godog.Options` with the pretty
formatter, the feature paths from `NIWA_TEST_PATHS` (default `features`), the
tags from `NIWA_TEST_TAGS`, and `TestingT: t`, so each scenario becomes a Go
subtest. It doesn't set `Strict`. In godog v0.15.1 a step result fails a
scenario only when it's a real error, or when it's undefined or pending and
`Strict` is on. A skip (`godog.ErrSkip`) never fails, and godog's summary
counts a skipped scenario as passed. So today three kinds of "didn't run"
look the same as "passed": an undefined step, a pending step and a skip.

Where those come from is concrete. Five scenarios gate on a live agent and
return `godog.ErrPending` when it's absent: the two `@codex-live` scenarios
and `@codex-posture` and `@codex-discovery` in `codex-agent.feature` (steps
`codex is available`, `the Codex sandbox can run here`, `the codex binary is
on PATH` in `codex_agent_steps_test.go`), and `@claude-integration` in
`workspace-imports.feature` (step `claude is available` in `steps_test.go`).
The watch-schedule cron scenario returns pending on any host that isn't
Linux (`watch_schedule_steps_test.go`), so it goes pending on every macOS
shard. About a dozen host-dependent steps return `godog.ErrSkip`: no
`timeout` on macOS, no `hdiutil` on Linux, root-only and second-uid fixtures,
git 2.45 or newer, and three Codex version or model probes. Some print a
reason to standard error and some print nothing.

The entry point hides itself the same way. With `NIWA_TEST_BINARY` unset,
`TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` call
`t.Skip`, the package's plain unit tests pass, and `go test ./...` prints
`ok` for `test/functional`. Three callers rely on that today: the Linux
job's `go test -race ./...`, the macOS unit shards' package list, and the
unit step of `make test-authority`, which runs authority unit tests that live
in the functional package. `make test` (`go test ./...`) does too.

Finally, `NIWA_TEST_PATHS` is split with `strings.Split` on
`os.PathListSeparator`. The Makefile's mirror-repair and authority targets
and the macOS shard step join several feature paths with `:`, so `:` has to
keep working as a list separator, but a godog `features/x.feature:42` filter
is cut into `features/x.feature` and `42` (tsukumogami/niwa#515).

The PRD's requirements give the harness four jobs. It must fail undefined
steps and non-exempt pending steps in every run mode (R1, R2). It must keep
an exact exemption list of the five live-agent scenarios, each with a reason
in a fixed shape, and print their status on every run, failing stale entries
in a full-suite run (R3 to R6). It must name every skip with a reason and,
in CI only, fail a skip that isn't declared expected for the host's operating
system (R7 to R9). And it must stop passing quietly: without its binary
(R10, R11), when nothing is selected (R12), and it must accept `path:line`
(R13). The sections below state what each of those asks where they answer it.

## Decision Drivers

- **Every run mode behaves the same.** The Linux job, the four macOS shards,
  the Makefile targets and a direct `go test` with the binary set all go
  through `TestFeatures`, so the rules belong there and not in CI YAML.
- **godog's own semantics.** Strict mode fails undefined, pending and
  ambiguous steps and never a skip; tag exclusion removes a scenario before
  any hook sees it. The design has to work with those facts, not around them.
- **Visibility over count.** A record a reader can scan beats a number. The
  exemption and skip records have to name scenarios and reasons.
- **Small, reviewable diff.** The change sits in a test package of roughly a
  hundred step files; it should add one accounting component and touch the
  gates and callers it must, nothing else.
- **No product code.** Nothing under `cmd/` or `internal/` changes.
- **Existing callers keep working.** The `:`-joined path lists, the Claude
  integration target's tag filter and the unit runs that include the package
  must keep passing with at most an environment variable added.
- **CI stays as cheap as it is.** No new job, no agent install, no billed
  call.

## Considered Options

### Decision 1: How the harness carries the exemption, the skip rule and the run records

Resolved inline.

Strict mode is the obvious way to make undefined and pending steps fail, but
it can't be switched on alone: the live-agent gates (four step functions
covering the five exempt scenarios) return
`godog.ErrPending`, so Strict would fail them on every host without `codex`
or `claude`, and the watch-schedule gate would fail every macOS shard.
Strict also does nothing about skips, which godog counts as passed. The
requirements ask for more than a pass/fail switch: a printed status for each
exempt scenario, a named skip record, stale-entry detection in a full-suite
run, a CI-only failure for undeclared skips, and a failure when nothing was
selected. All of that needs something that sees each selected scenario's
outcome.

Key assumptions:

- godog v0.15.1's `StepContext.After` hook receives each step's status and
  its error, including the text of a wrapped `godog.ErrSkip`.
- In a full-suite run every scenario passes through the scenario `Before`
  hook, so a scenario the hook never saw doesn't exist.

#### Chosen: Strict mode plus an in-harness run record

`TestFeatures` sets `Strict: true`. A new run record, fed by the scenario
`Before` hook and the step `After` hook, notes every selected scenario and
how it ended. One committed Go file holds two tables: the five exemptions
(feature file, scenario name, reason) and the declared skip expectations
(feature file, scenario name, operating system, reason). Every pending
return in the four live-agent gate functions changes to a skip that carries
its reason, so Strict never sees an exempt scenario pending; the
watch-schedule gate does the same on hosts that aren't Linux. After
`suite.Run` returns, `TestFeatures` prints the exemption and skip records
and applies the rules godog can't: zero selected scenarios, stale entries in
a full-suite run, undeclared skips in CI, and an exempt scenario that didn't
run in the job that's meant to run it. This is the only option that sees
exempt scenarios run or skip, so it's the only one that can print their
status as the requirements ask.

The requirements allow an exempt scenario to end pending or skipped. This
design meets that by conversion: exempt gates skip, so `pending` is no longer
an outcome any exempt gate produces. The record still prints `pending` if
one ever appears, and Strict fails that run, which is the safe direction.

#### Alternatives Considered

**Exclude the live tags with a tag filter and print a fixed list.** Adding
`~@codex-live && ~@codex-discovery && ~@codex-posture && ~@claude-integration`
to every CI run would keep Strict from seeing them. Rejected: godog drops
excluded scenarios before any hook runs, so the record could only print a
fixed list, never `ran`, `pending` or `skipped`. The scenarios would also stop
running on a developer machine that has `codex`, and every Makefile target
and shard would need the filter.

**Run the live scenarios in a separate CI job.** Rejected: no runner has
`codex`, so the job would only ever report them pending, it adds a job, and
the main run would still need an exemption under Strict.

**Leave the gates pending and rewrite pending results in a hook.** Rejected:
with `TestingT` set, godog fails the scenario's subtest itself through
`t.Errorf` when Strict sees a pending step, before any harness code can step
in.

**Fail undeclared skips inside each gate with `runningInCI()`.** The suite
already does this once, in the Codex prompt-input probe. Rejected as the
general mechanism: it spreads the policy across about a dozen step files,
can't express "expected on macOS, not on Linux" in one place, and can't
detect a stale expectation.

### Decision 2: How the package refuses to pass without its binary

Resolved inline.

`TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` skip
when `NIWA_TEST_BINARY` is unset, and the package's unit tests pass, so the
package prints `ok`. The fix has to turn that into a failure without
breaking the callers that run the package tree with no binary: CI's
`go test -race ./...` (which also runs `TestCI_AuthorityRunsWithoutKoto`,
the check that koto isn't on CI's PATH), the macOS unit shards, `make test`
and the unit step of `make test-authority`, which runs authority unit tests
that live in this package.

Key assumptions:

- `go test` in package-list mode shows a passing package's output only with
  `-v`, so a line printed by a passing test isn't in the log by default.

#### Chosen: Fail in the two binary tests, with an explicit opt-out

Both tests call `t.Fatal` with a message containing
`no functional scenario ran` and naming `make test-functional` when
`NIWA_TEST_BINARY` is unset. When `NIWA_TEST_SKIP_FUNCTIONAL=1` is set they
call `t.Skip` with a message containing `functional suite not run` instead.
The four callers above set the variable, and because a passing package's
output is hidden without `-v`, each also echoes the same line itself so it
reaches the log. A developer who runs `go test -run TestSomeUnit` against the
package selects neither test and isn't affected.

**Amended 2026-12-17.** The failure applies only when `CI` or
`GITHUB_ACTIONS` is set. Without either, both tests skip with
`functional suite not run: NIWA_TEST_BINARY unset`, so `go test ./...` on a
developer host without the binary isn't a red check nobody can clear there;
the requirement belongs in CI. There is no `NIWA_TEST_SKIP_FUNCTIONAL`
variable: the CI unit callers leave the two tests out by name with
`go test -skip` and echo the not-run line. Every mention of the opt-out
variable below (the component bullets, the implementation phases, the
security note and the consequences) reads with this change.

#### Alternatives Considered

**Leave the functional package out of the unit package lists.** Rejected:
it drops the authority unit tests and the CI koto check that live in the
package, and `make test-authority` names the package directly.

**Exit non-zero from `TestMain`.** Rejected: it also fails a `-run` that
selects only unit tests, and the failure names no test.

### Decision 3: How `NIWA_TEST_PATHS` accepts `path:line`

Resolved inline.

The variable is split on `:`, and three Makefile targets plus the macOS
shard step join several feature paths with `:`. A godog line filter also
uses `:`.

Key assumptions:

- No feature path is made of digits alone.

#### Chosen: Split on `:` and rejoin digit-only segments

A new `parseFeaturePaths` splits the value on `:` and appends any segment
made only of digits to the entry before it as `:<digits>`. So
`features/a.feature:12:features/b.feature` becomes `features/a.feature:12`
and `features/b.feature`. Every existing value parses exactly as it does
today. Malformed values (an empty segment, a digit-only first segment, or
two digit-only segments in a row such as `a.feature:12:34`) are rejected
with an error naming the value, not passed on to godog.

#### Alternatives Considered

**Switch the separator to a comma or newline.** Rejected: it edits the
Makefile and the shard step and changes a habit for no gain.

**Allow a line only when the value holds a single path.** Rejected: a
special case to document, and it breaks the first time a shard list carries
a line.

## Decision Outcome

The three choices fit together around one new piece, the run record. Strict
mode makes godog fail undefined and pending steps in every run mode,
because every run mode goes through `TestFeatures`. The live-agent gates and
the macOS watch-schedule gate stop going pending and skip with a reason
instead, so Strict never trips on a scenario the requirements allow not to
run. The run record then covers what Strict can't: it prints the exemption
record with each entry's status, prints the skip record, fails a run that
selected nothing, fails stale entries in a full-suite run, and in CI fails
any non-exempt skip that isn't declared for the host's operating system.

The package-level fix is independent: two tests fail instead of skipping
without the binary, and the callers that run the package tree without it opt
out by name and say so. The path fix is a small parser that keeps every
existing value working.

The result reads the same in every log. A green run shows zero undefined and
zero pending scenarios, a skip record in which every line has a reason (and,
in CI, a declaration), and an exemption record with five lines. Anything else
is red and names what's wrong.

## Solution Architecture

### Overview

All behaviour changes sit in `test/functional/`. A new file holds the run
record, the two committed tables and the path parser. `TestFeatures` turns on
Strict, wires the record into the hooks and evaluates it after the run. A
handful of step files change their gate's return value or add a reason. The
Makefile, `.github/workflows/test.yml`, the functional-testing guide and the
work-on verification command pick up the opt-out and the new rules.

### Components

- **`test/functional/run_record_test.go` (new).**
  - `exemption`: `{Feature, Scenario, Reason, RequiredEnv string}`.
    `Feature` is the path as godog reports it in `Scenario.Uri`, `Scenario`
    is the scenario name, and `RequiredEnv`, when non-empty, names an
    environment variable that a command meant to run the scenario sets to
    say it must run. `exemptions` holds the five live-agent scenarios; the
    `@claude-integration` entry has `RequiredEnv` set to
    `NIWA_TEST_REQUIRE_CLAUDE`.
  - `expectedSkip`: `{Feature, Scenario, GOOS, Reason string}`.
    `expectedSkips` holds the skips CI may see on `linux` or `darwin`,
    including the watch-schedule cron scenario on `darwin`. A skip matches
    an entry only when feature, scenario, `GOOS` and the reason text all
    match, so a different skip inside a declared scenario isn't covered.
  - `skipBecause(reason string) error` returns
    `fmt.Errorf("%s: %w", reason, godog.ErrSkip)`. Every skip site calls
    it with a string literal; reasons say what's missing and never carry a
    probe's output or an environment value.
  - `runRecord`: built with `newRunRecord(exemptions, expectedSkips)` so
    unit tests can pass their own tables. A mutex-guarded map from scenario
    key (uri plus name) to an outcome and its reasons, plus a count of
    selected scenarios.
  - Outcome folding. Within one scenario the first non-passing step decides:
    godog marks the steps after a skip as skipped with no error, so only a
    step whose error is non-nil supplies a reason. Across scenarios that
    share a key (outline rows), the worse outcome wins, in the order
    `failed` > `undefined` > `pending` > `skipped` > `passed`, and every
    distinct skip reason is kept.
  - `(*runRecord).hooks(ctx *godog.ScenarioContext)` registers a `Before`
    hook that marks the scenario selected and a `StepContext().After` hook
    that records the step's status, and, for a skip or pending step, the
    reason text. It never stores a failed step's error text.
  - `(*runRecord).report(w io.Writer, opts reportOptions) []string` prints
    the exemption record and the skip record and returns the problems that
    fail the run. `reportOptions` carries `full`, `ci`, `goos` and a lookup
    for environment variables.
  - `parseFeaturePaths(value string) ([]string, error)`, the Decision 3
    parser. It returns an error for an empty segment, a digit-only first
    segment, or two digit-only segments in a row.
- **`suite_test.go`, `TestFeatures`.** Fails with `no functional scenario
  ran` unless the binary is set or the opt-out is set (Decision 2); the
  opt-out has no effect when the binary is set. Builds paths with
  `parseFeaturePaths` (a parse error is a `t.Fatal`), sets `Strict: true`,
  creates a `runRecord` and registers its hooks inside the scenario
  initializer, runs the suite, then calls `report` with `full` true when
  neither `NIWA_TEST_PATHS` nor `NIWA_TEST_TAGS` is set, `ci` from the
  existing `runningInCI()`, and `runtime.GOOS`. Each returned problem
  becomes a `t.Error`.
- **`dispatch_authority_direct_test.go`.** Same binary check and opt-out as
  `TestFeatures`.
- **Gate changes.** All of these return `skipBecause("<reason>")`:
  - `codex_agent_steps_test.go`: every pending return in `codexIsAvailable`
    (three), `theCodexSandboxCanRunHere` (two) and `theCodexBinaryIsOnPath`
    (one). The gates still return before `codexIsAvailable` copies the
    Codex credential into the sandbox, as today.
  - `codex_agent_steps_test.go`: the three probes that already skip (the
    default-model probe, the prompt-input probe outside CI, the version
    floor) keep their behaviour but switch to fixed reasons; the model
    probe no longer puts the probe's response into its reason.
  - `steps_test.go`: both pending returns in `claudeIsAvailable`. The
    unreachable pending in `runClaudeP` becomes a plain error.
  - `watch_schedule_steps_test.go`: the non-Linux branch skips with a
    reason, and `expectedSkips` declares it for `darwin`. Running the cron
    scenario on macOS would need a fake scheduler host the suite doesn't
    have, so skipping is the intended outcome.
  - Every other skip site (the `timeout` gate, the root-only rows in
    `launch_environment_steps_test.go` and `session_message_steps_test.go`,
    the `reap_config_steps_test.go` git-version and second-uid gates, the
    `session_vet_steps_test.go` device and uid gates) uses `skipBecause`.
- **Callers.**
  - `Makefile`: the `test` recipe and the unit line of `test-authority` set
    `NIWA_TEST_SKIP_FUNCTIONAL=1` on that command only and echo the not-run
    line. `test-functional-claude-integration`, which is run by hand and by
    no CI job, sets `NIWA_TEST_REQUIRE_CLAUDE=1`.
  - `.github/workflows/test.yml`: the Linux `go test -race ./...` step and
    the macOS unit shard step set it in their own step `env`, never in
    job or workflow `env`, and echo the line.
  - The stale checks rely on the Linux `test` job's
    `make test-functional` step, which runs with no path or tag filter. That
    stays as it is.
- **Docs.** `docs/guides/functional-testing.md` gains a section on
  `NIWA_TEST_PATHS` (with `path:line`), the two tables, both records, the CI
  skip rule, `skipBecause`, and the opt-out with the rule that it's set per
  step. In `.claude/shirabe-extensions/work-on.md` and
  `verification-map.json` the tag filter on the local verification command is
  removed, since a plain `make test-functional` now passes on a machine
  without `codex` and the exempt scenarios show up in the record.

### Key Interfaces

The printed records are the interface people read. One line each, prefixed
so they're easy to grep:

```text
exempt: features/codex-agent.feature: "a live Codex session writes a file on its first attempt": skipped: needs the codex CLI, a Codex login and unprivileged user namespaces; runs in: none
exempt: features/workspace-imports.feature: "claude sees workspace context from workspace root but not from sub-repo": not selected: needs the claude CLI and a Claude login or API key; runs in: none
skipped: features/session-job-dir-vet.feature: "<scenario name>": no hdiutil on this host (expected on linux)
```

A skip line ends with `(expected on <goos>)` when a declared expectation
covers it and `(not declared)` otherwise. Problems that fail the run are
printed as `t.Error` lines and include `no scenario selected`,
`stale exemption: <feature>: "<scenario>"`,
`stale skip expectation: <feature>: "<scenario>" on <goos>`,
`undeclared skip in CI: <feature>: "<scenario>": <reason>` and
`required exempt scenario did not run: <feature>: "<scenario>"` (when an
entry's `RequiredEnv` is set and its status isn't `ran`).

The reason shape in `exemptions` is fixed: what the scenario needs, then
`runs in:` and the CI job name or `none`.

### Data Flow

1. `TestFeatures` checks the binary or the opt-out, parses paths and tags,
   and builds the options with `Strict: true`.
2. For each selected scenario godog calls the `Before` hook (the record
   marks it selected) and then its steps; after each step the `After` hook
   records a non-passing status and the error text.
3. godog fails undefined, pending, ambiguous and erroring steps through the
   scenario subtests, as Strict and `TestingT` already do.
4. `suite.Run` returns. `report` walks the record: it prints one exemption
   line per entry (status from the record, or `not selected`), one skip line
   per skipped scenario, and returns problems for zero selected, stale
   entries in a full-suite run, undeclared non-exempt skips in CI, and a
   required exempt scenario that didn't run.
5. `TestFeatures` turns each problem into a `t.Error`, and fails as before
   if `suite.Run` returned non-zero.

## Implementation Approach

### Phase 1: Path parsing and the binary check

The smallest pieces first, with unit tests that don't need the binary.

Deliverables:
- `parseFeaturePaths` and its table test (existing `:`-joined values,
  `path:line`, the mixed example, and each rejected malformed form) in
  `run_record_test.go`
- `TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` fail
  without the binary unless `NIWA_TEST_SKIP_FUNCTIONAL=1` is set
- `Makefile` (`test`, `test-authority`) and `test.yml` (Linux unit step,
  macOS unit shard step) set the opt-out per command or per step and echo
  the not-run line

### Phase 2: Gates skip with a reason

Converts every pending gate the requirements allow and gives every skip a
fixed reason, before Strict is on, so the suite stays green between commits.

Deliverables:
- `skipBecause`
- The four live-agent gate functions and the watch-schedule gate skip with a
  reason; `runClaudeP`'s unreachable pending becomes an error
- Every other skip site, the three Codex probes included, uses
  `skipBecause` with a string literal

### Phase 3: The run record and Strict mode

Depends on Phase 2: with the gates converted, Strict trips only on genuine
problems.

Deliverables:
- `runRecord`, `exemptions`, `expectedSkips`, the hooks and `report`
- Unit tests that pass their own tables to `newRunRecord` and check the
  printed lines and returned problems, including outline-row merging and a
  reason mismatch against a declared skip
- A canary test that runs a small in-memory feature (godog's
  `FeatureContents` option) with one skipping, one pending and one passing
  scenario through the real hooks and checks what the record saw, so a godog
  upgrade that changes hook behaviour fails loudly instead of letting the CI
  skip rule pass by default
- A test that pins `exemptions` to exactly five entries
- `TestFeatures` sets `Strict: true`, wires the record and fails on its
  problems; the hand-run `make test-functional-claude-integration` sets
  `NIWA_TEST_REQUIRE_CLAUDE=1`
- Any step pattern that Strict reports as ambiguous is made unambiguous
- `expectedSkips` filled from the Linux job and a macOS shard run of the
  pull request (the first CI run lists every undeclared skip by name and
  reason, which is the input the table needs)

### Phase 4: Docs

Deliverables:
- `docs/guides/functional-testing.md` updated
- `.claude/shirabe-extensions/work-on.md` and `verification-map.json`
  updated together

## Security Considerations

The change stays inside the functional test package and the files that run
it. It downloads nothing, adds no dependency (godog stays at v0.15.1, whose
`Strict` option and hooks the design uses) and needs no new filesystem,
network or process permission. What it guards is test signal: the risks
below are ways a run could look green without having run something, plus
one about what reaches the public CI log.

**The opt-out can't silence a real run.** `NIWA_TEST_SKIP_FUNCTIONAL=1`
turns the "no functional scenario ran" failure into a skip, and it applies
only when `NIWA_TEST_BINARY` is unset. With the binary set, `TestFeatures`
ignores it. It's set on the four unit commands only, per step or per
command, never in job or workflow `env`, so a functional job whose binary
variable went missing fails instead of skipping. The guide states that rule.

**Printed reasons never carry secrets.** The run record writes scenario
names and reasons to the CI log, which is public. The Codex gate sits next
to the developer's Codex credential. Every skip goes through `skipBecause` with a
string literal that says what's missing; the Codex model probe stops putting
its response into the reason; the record keeps reason text only for skip and
pending steps and never stores a failed step's error. The gates still return
before the Codex credential is copied into the sandbox.

**An exempt scenario can't pass quietly where it's meant to run.** No CI job
runs the `@claude-integration` scenario. The hand-run
`make test-functional-claude-integration` sets `NIWA_TEST_REQUIRE_CLAUDE=1`,
and the exemption names that variable, so a missing `claude` binary fails that
run instead of recording a skip. A `claude` with no login and no API key gives
no answer, which fails the scenario itself.

**The record can't fail open on a godog change.** The CI skip rule depends on
godog's step hook seeing skip statuses. A canary test runs a skipping, a
pending and a passing scenario through the real hooks, so an upgrade that
changes that behaviour fails the unit tests.

**A declaration covers one specific skip.** An expected skip matches on
feature, scenario, operating system and the exact reason, and a test pins
the exemption table at five entries, so a regression inside a declared
scenario, or a new entry, doesn't slip through unreviewed.

Accepted residual risks, all low and visible in review:

- Exemptions and expectations match scenarios by name, so a new scenario
  given an exempt scenario's exact name in the same file would inherit its
  exemption.
- Reasons are literals by convention; nothing stops a future skip site from
  building one from runtime output. The guide and `skipBecause`'s comment
  say why not to.
- The stale checks run only in the Linux job's unfiltered run; a workflow
  change that filtered it would switch them off, and that change would show
  in review.

## Consequences

### Positive

- A green functional run means what it says in every run mode: undefined and
  pending steps fail, and anything that didn't run is named with a reason.
- The live-agent scenarios stay visible on every run, and they still run,
  and can fail, on a developer machine that has `codex` or `claude`.
- Skip policy lives in one table a reviewer can read, instead of in branches
  spread across step files.
- `go test ./...` without the binary fails with an instruction in CI, and
  elsewhere prints `functional suite not run` instead of a bare `ok`.
- A single scenario can be re-run by file and line.

### Negative

- Every new skip site that can fire in CI needs a line in `expectedSkips`,
  or the first CI run after it lands fails. That's intended friction, but
  it's friction.
- The exemption and expectation tables match scenarios by name. Renaming a
  scenario breaks its entry; the stale check catches it in the Linux job, but
  only there, since the macOS shards are filtered runs.
- Scenario outline rows share a name, so the record merges them under one
  key and an outline's line shows its worst row.
- The four callers that opt out repeat an environment variable and an echo.
- Turning Strict on may surface ambiguous step patterns that have to be
  fixed in the same change.

### Mitigations

- The CI failure for an undeclared skip names the scenario, the reason and
  the table to edit, so adding the line is a one-minute fix.
- The stale check runs in the Linux job on every pull request, which is
  enough to catch a rename before merge.
- For outlines, an expectation matches only its exact reason, so another
  row that skips for a different reason is still undeclared, and every
  distinct reason is printed.
- The opt-out is one documented variable, and the guide lists the callers
  that set it.
- Phase 3 runs the full suite once with Strict before the change is
  finished, so any ambiguous pattern is found and fixed there.
