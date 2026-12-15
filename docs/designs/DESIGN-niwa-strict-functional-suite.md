---
schema: design/v1
status: Draft
problem: |
  The functional suite's single entry point, TestFeatures, runs godog without
  strict mode, so undefined and pending steps end their scenarios without
  failing the run, and it calls t.Skip when NIWA_TEST_BINARY is unset, so a
  plain go test prints ok for the package. The harness keeps no account of
  which scenarios ran, skipped or went pending, so nothing can tell a reader
  what a green run covered, and its path handling splits a godog path:line
  filter into two paths.
upstream: docs/prds/PRD-niwa-strict-functional-suite.md
---

# DESIGN: niwa strict functional suite

## Status

Draft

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

What the requirements ask of the harness, in full:

- Undefined steps fail every kind of run and name the step and scenario. A
  pending scenario fails the run unless it's exempt.
- Exactly five live-agent scenarios are exempt. They're listed in one
  committed file, each named by feature file and scenario name, each with a
  reason in a fixed shape (what it needs, and the CI job where it runs, or
  "none"). An exempt scenario may end pending or skipped without failing the
  run; one that runs and fails, or has an undefined step, still fails.
- Every run prints an exemption record: one line per entry with its status,
  `ran`, `pending`, `skipped` or `not selected`.
- In a full-suite run (neither `NIWA_TEST_PATHS` nor `NIWA_TEST_TAGS` set),
  an exemption entry or a declared skip expectation that matches no scenario
  fails the run. A filtered run never reports staleness.
- Every skipped scenario appears in a skip record with a reason, and every
  skip site supplies one. In CI (`CI` or `GITHUB_ACTIONS` set) a non-exempt
  skip fails the run unless it's declared expected for the host's operating
  system in a committed record naming scenario, OS and reason; locally a
  skip never fails.
- The watch-schedule cron scenario stops ending pending on macOS.
- With `NIWA_TEST_BINARY` unset the package exits non-zero and prints
  `no functional scenario ran`. Callers that run the package tree without the
  binary keep passing by leaving the package out or opting out, and an
  opt-out prints `functional suite not run`.
- A run that selects zero scenarios exits non-zero and prints
  `no scenario selected`.
- A `NIWA_TEST_PATHS` entry is a feature path optionally followed by
  `:<digits>`, and `features/a.feature:12:features/b.feature` means line 12
  of `a.feature` plus all of `b.feature`.
- The functional-testing guide and the local verification command follow
  the new rules. Only tests, the harness, the Makefile, CI workflows and
  those docs change, and CI gains no job, no agent install and no billed
  model call.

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
  integration job's tag filter and the unit runs that include the package
  must keep passing with at most an environment variable added.
- **CI stays as cheap as it is.** No new job, no agent install, no billed
  call.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
