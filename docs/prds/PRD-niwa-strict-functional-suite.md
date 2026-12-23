---
schema: prd/v1
status: Done
problem: |
  niwa's functional suite reports green when some of its scenarios never ran.
  Undefined and pending steps leave their scenarios unrun without failing the
  run, so five live-agent scenarios have been absent from every CI result, and
  a plain package test run skips the whole suite and still prints a passing
  line. Contributors and reviewers can't tell "ran and passed" from "didn't
  run".
goals: |
  A green functional run, on a pull request, on main or locally, means every
  scenario meant to run did run and passed. Anything that didn't run either
  fails the run or is named, with its reason, in a record the run prints. A
  run of the package without the suite's binary never reports a pass, and one
  scenario can be selected by its file and line.
absorbed:
  - docs/briefs/BRIEF-niwa-strict-functional-suite.md
source_issue: 305
---

# PRD: niwa strict functional suite

## Status

Done

This PRD owns the requirements for making a green functional run mean that
every scenario meant to run did run. It closes its brief's two open
questions -- what the live-agent exemption must do, and whether a skip on a
missing host tool fails the run in CI only or everywhere -- and leaves every
mechanism to the downstream design.

Absorbed [BRIEF-niwa-strict-functional-suite](docs/briefs/BRIEF-niwa-strict-functional-suite.md); carried in Absorbed Brief.

## Absorbed Brief

The framing this PRD was written from, carried forward because the brief
that held it was folded in here.

The suite's result is read as the answer to "does niwa still work?", and
the problem is that nothing in that result separates "ran and passed" from
"didn't run" (tsukumogami/niwa#305). Two paths lead there: a scenario left
unrun by an undefined or pending step, and an entry point that skips itself
when its binary isn't set. A third, smaller gap rides along because it sits
in the same harness code: a single scenario can't be selected by file and
line (tsukumogami/niwa#515).

The outcome the framing commits to is trust in a green run. A contributor or
reviewer reading one, on a pull request, on main or locally, knows every
scenario meant to run did run; anything that didn't is named with its reason.
The live-agent scenarios are the one sanctioned exception, and the framing
required that exception to be visible on every run rather than silent. A
developer running the whole Go test tree gets a failure, not a passing line,
when no scenario ran.

The brief left two questions open on purpose, both answered here: the form of
the exemption (settled as behaviour in the requirements below, with the
mechanism left to the design) and whether a missing-tool skip fails in CI
only or everywhere (CI only, under Decisions and Trade-offs).

The boundary was drawn at framing time. The change stays in tests, the test
harness and CI configuration; it doesn't fix the failing Codex discovery
scenario (tsukumogami/niwa#304), install agent binaries in CI, isolate unit
tests from session environment, address the concurrent unnamed create race,
or touch branch protection.

## Problem Statement

niwa's end-to-end behaviour is covered by a functional suite: Gherkin
scenarios under `test/functional/features/` that drive the compiled binary
through godog. CI gates every pull request and every push to main on it, in a
Linux job and four macOS shards, and contributors run it locally with
`make test-functional`. People read its result as the answer to "does niwa
still work?".

That result overstates what was tested, in two ways.

**Unrun scenarios don't fail the run.** The suite runs godog without strict
mode. A step that matches no step definition (undefined), or a step that
returns pending because a prerequisite is missing, stops its scenario and
leaves the run green. On every CI run today, five scenarios go pending and
never run: the two `@codex-live` scenarios, `@codex-discovery`,
`@codex-posture` (each needs a `codex` binary, and two of them a Codex login)
and the `@claude-integration` scenario in `workspace-imports.feature` (needs
`claude` and an API key). The last measured green run on main reported
`237 scenarios (232 passed, 5 pending)` with zero failures and a green check
(tsukumogami/niwa#305). One of those five fails wherever it can run
(tsukumogami/niwa#304), and CI has never shown it. The macOS shards hit a
sixth: the watch-schedule cron scenario returns pending on any host that
isn't Linux. A mistyped step in a newly added scenario would go the same way:
the scenario never runs and nothing turns red.

**The suite hides itself from a plain test run.** `TestFeatures` calls
`t.Skip` when `NIWA_TEST_BINARY` is unset, and so does one other test in the
package. The package's plain unit tests still run, so `go test ./...` prints
`ok` for the functional package with zero scenarios executed.

A smaller, separate gap is fixed in the same pass. `NIWA_TEST_PATHS` is split
on the OS path-list separator, `:` on Linux and macOS, so a godog `path:line`
filter such as `features/mirror-repair.feature:42` arrives as two paths and
the whole file runs instead of the one scenario (tsukumogami/niwa#515).

## Goals

A niwa contributor or reviewer looks at a green functional run and can trust
it: every scenario that was supposed to run did run and passed. A scenario
that didn't run is never silent. An undefined or pending scenario turns the
run red; a scenario skipped because the host can't run it is named with its
reason, and in CI it turns the run red unless that skip is declared expected
for the platform. The few scenarios that need a live agent session are
exempt: the run lists them by name, with the reason, in an exemption record
it prints every time.

A developer who runs the plain package tests without the suite's setup is told
the suite didn't run, through a non-zero exit rather than a passing line. A
developer chasing a failure can re-run exactly one scenario by naming its
file and line.

## User Stories

- As a contributor adding a scenario, I want a step whose text matches no
  definition to fail the pull request's functional check and name the step,
  so that a typo can't leave my scenario silently unrun.
- As a maintainer reading a green functional run on main, I want the summary
  to show zero undefined and zero non-exempt pending scenarios, and the
  live-agent scenarios CI can't run listed by name with their reasons, so
  that I know exactly what the green result covers.
- As a contributor who renames or deletes a live-agent scenario, I want the
  full-suite run to fail and name the exemption entry that no longer matches
  anything, so that the exemption list can't quietly cover nothing.
- As a developer running every Go test before pushing, I want the functional
  package to exit non-zero with a line saying no scenario ran when its binary
  isn't set, so that I don't mistake an empty run for a passing one.
- As a developer narrowing a CI failure, I want to run one scenario by its
  feature file and line through the suite's path variable, so that I don't
  have to copy it into a scratch file.
- As a developer on macOS or Linux, I want a scenario that can't apply to my
  host (a missing platform tool, a root-only fixture) to be reported as skipped
  with its reason rather than to fail my local run, so that the suite stays
  usable on an ordinary workstation.

## Requirements

Two terms recur below. A **full-suite run** is a functional run with neither
`NIWA_TEST_PATHS` nor `NIWA_TEST_TAGS` set, which is what the Linux CI job's
`make test-functional` is. A scenario is **selected** when the run's paths and
tags include it.

### Functional

- **R1. Undefined steps fail.** A functional run fails when any selected
  scenario has a step that matches no step definition, and its output names
  the undefined step and its scenario. This holds for every way the suite is
  run: the Linux CI job, the macOS shards, the Makefile targets and a direct
  `go test` with the binary set.
- **R2. Pending steps fail unless exempt.** A functional run fails when any
  selected scenario ends pending, unless that scenario is on the live-agent
  exemption list (R3).
- **R3. Live-agent exemption list.** The exemption covers exactly the
  scenarios that need a live agent session or an agent binary CI doesn't
  install: today the two `@codex-live` scenarios, the `@codex-discovery`
  scenario, the `@codex-posture` scenario and the `@claude-integration`
  scenario. Each entry names its scenario by feature file and scenario name
  and carries a reason in a fixed shape: the binary, login or credential the
  scenario needs, and the CI job where it does run, or "none". The list lives
  in one committed file in the test harness.
- **R4. What exemption allows.** An exempt scenario may end pending or
  skipped without failing the run, and R7 doesn't apply to it. An exempt
  scenario that runs and fails, or has an undefined step, fails the run like
  any other.
- **R5. Printed exemption record.** Every functional run prints an exemption
  record: one line per exemption entry, naming the scenario and its reason
  and giving its status in this run as one of `ran`, `pending`, `skipped` or
  `not selected`. A full-suite run on a host without `codex` and `claude`
  therefore lists all five.
- **R6. Stale entries are caught.** In a full-suite run, an exemption entry
  or a declared skip expectation (R8) that matches no scenario in the suite
  fails the run and is named. A run that isn't a full-suite run doesn't
  report entries as stale.
- **R7. Skips are named.** A scenario that ends skipped (a step returned
  godog's skip result, for a missing host tool, a privilege, a platform or a
  tool version) appears in a skip record the run prints: one line naming the
  scenario and the reason it skipped. Every skip site in the step
  definitions supplies a reason, including those that print nothing today.
  godog's own summary counts such a scenario as passed, so this record is
  where a reader learns it didn't run.
- **R8. Skips fail in CI only.** In CI (detected the way the suite already
  detects it, `CI` or `GITHUB_ACTIONS` set), a skipped scenario that isn't
  exempt fails the run unless its skip is declared expected for the host's
  operating system (Linux or macOS) in a committed record that names the
  scenario, the operating system and a reason. The run prints each declared
  skip that applied. Locally, a skipped scenario never fails the run; it is
  only named (R7).
- **R9. The macOS pending is resolved.** The watch-schedule cron scenario no
  longer ends pending on macOS. Either outcome is acceptable: it skips with a
  reason and a declared macOS expectation (R8), or it runs and passes.
- **R10. No silent empty package run.** With `CI` set, running the
  functional package with `NIWA_TEST_BINARY` unset exits non-zero and prints
  a line containing `no functional scenario ran` and saying how to run the
  suite; it never prints `ok` for the package. Without `CI`, the run prints
  an explicit line containing `functional suite not run` and skips, never a
  bare passing line. The package's other test that skips on an unset binary
  today follows the same rule. (Amended 2026-12-17: a failure on every host
  made `go test ./...` red for any developer without the binary built, a
  check nobody can get past locally; the requirement belongs in CI.)
- **R11. Unit runs that leave the suite out.** CI's and the Makefile's
  plain unit-test invocations, which run the whole package tree without the
  binary today (`go test -race ./...` in the Linux job, the macOS unit
  shards' package list, and `make test-authority`'s unit step), keep passing.
  Each either leaves the functional package out of its package list or
  leaves the two binary tests out by name; either way it prints a line
  containing `functional suite not run`.
- **R12. A run that selects nothing fails.** A functional run whose paths
  and tags select zero scenarios exits non-zero and prints a line containing
  `no scenario selected`. godog itself exits zero in that case.
- **R13. One scenario by file and line.** In `NIWA_TEST_PATHS`, an entry is a
  feature path optionally followed by `:<line>`, where the line is all
  digits. Such an entry reaches godog intact, so exactly the scenario at that
  line runs. A value can still carry several entries, as the Makefile
  targets and the macOS shards pass them today: for example
  `features/a.feature:features/b.feature` runs both files, and
  `features/a.feature:12:features/b.feature` runs the scenario at line 12 of
  `a.feature` and all of `b.feature`. A line that holds no scenario selects
  nothing (R12).
- **R14. The docs describe the new rules.** `docs/guides/functional-testing.md`
  documents `NIWA_TEST_PATHS` with the `path:line` form, the exemption list,
  the skip record and the CI-only skip rule. The local verification command
  in `.claude/shirabe-extensions/work-on.md` and its verification map stay
  consistent with what CI runs.

### Non-functional

- **R15. Tests, harness, CI and their docs only.** The change touches only
  files under `test/`, the `Makefile`, `.github/workflows/`, and the docs and
  verification map named in R14. No file under `cmd/` or `internal/` changes.
- **R16. No extra CI cost.** The change installs no agent binary, makes no
  billed model call and adds no CI job.

## Acceptance Criteria

- [ ] With one added scenario whose step matches no definition, a full-suite
  `make test-functional` exits non-zero and its output names the undefined
  step; with that scenario removed, the same run passes. The same added
  scenario also fails a direct
  `NIWA_TEST_BINARY=<binary> go test -run TestFeatures ./test/functional/`.
- [ ] With a non-exempt scenario made to return pending, the run exits
  non-zero and names the scenario.
- [ ] On a host without `codex` and `claude`, a full-suite run exits zero,
  reports zero undefined scenarios and no pending scenario outside the
  exemption record, and its exemption record has five lines, each with a
  reason and a status of `pending` or `skipped`.
- [ ] A run with `NIWA_TEST_PATHS` set to a feature file holding no exempt
  scenario prints all five exemption lines with status `not selected`.
- [ ] With an exempt scenario made to fail an assertion, the run exits
  non-zero.
- [ ] Renaming one exempt scenario so its exemption entry matches nothing
  makes the full-suite run fail and name the stale entry; the same rename
  doesn't fail a run with `NIWA_TEST_PATHS` set to another feature file.
- [ ] A declared skip expectation that matches no scenario makes the
  full-suite run fail and name it.
- [ ] A run in which a non-exempt scenario skips prints that scenario's name
  and skip reason. With `CI` set and no declared expectation for that skip,
  the run exits non-zero; without `CI` set, it exits zero.
- [ ] With `CI` set and a declared expectation for that skip on the host's
  operating system, the run exits zero and prints the declaration.
- [ ] Every scenario in the skip record of the Linux job and of the macOS
  shards has a non-empty reason.
- [ ] The Linux CI functional job and all four macOS functional shards pass
  on the pull request, and no macOS shard reports the watch-schedule cron
  scenario as pending.
- [ ] `go test ./test/functional/` with `NIWA_TEST_BINARY` unset and `CI`
  set exits non-zero and prints `no functional scenario ran`; no `ok` line
  is printed for the package. With neither `CI` nor `GITHUB_ACTIONS` set,
  `go test -v ./test/functional/` prints `functional suite not run` for each
  binary test and reports it skipped.
- [ ] CI's Linux unit step, the macOS unit shards and `make test-authority`
  still pass, and each either doesn't list the functional package or prints
  `functional suite not run`.
- [ ] A run with `NIWA_TEST_TAGS` set to a tag no scenario carries exits
  non-zero and prints `no scenario selected`; so does a run with
  `NIWA_TEST_PATHS` set to a feature file and a line that holds no scenario.
- [ ] `NIWA_TEST_PATHS=features/<file>.feature:<line>` runs exactly one
  scenario; `features/a.feature:features/b.feature` runs both files; and
  `features/a.feature:<line>:features/b.feature` runs the one scenario from
  the first file and all of the second.
- [ ] `docs/guides/functional-testing.md` describes the `path:line` form, the
  exemption list, the skip record and the CI-only skip rule.
- [ ] The diff touches no file under `cmd/` or `internal/`, and no workflow
  step installs `codex` or `claude` beyond what the existing Claude
  integration step already does.
- [ ] The pull request closes tsukumogami/niwa#305 and #515 and references
  #304 without closing it.

## Out of Scope

- Fixing the `@codex-discovery` scenario itself or the delivery behaviour it
  tests; that stays tracked in tsukumogami/niwa#304, and the scenario is
  exempt here like the other live-agent scenarios.
- Installing Codex or Claude in CI so the live-agent scenarios run there. The
  Claude integration step this work left in place was removed later: no CI job
  runs `@claude-integration`, which is hand-run with
  `make test-functional-claude-integration` (amended 2026-12-23).
- Isolating niwa's unit tests from the developer's session environment.
- The race between concurrent unnamed instance creations.
- Branch protection and required-check settings.
- Any change to niwa's product behaviour.

## Decisions and Trade-offs

- **Skips fail in CI only, not everywhere (closes the brief's second open
  question).** A skip on a missing tool or privilege fails a CI run unless it
  is declared expected for that platform; locally it is only named. Failing
  everywhere was rejected: several skips are intrinsic to a host (macOS ships
  no `timeout`, Linux has no `hdiutil`, root-only fixtures skip for every
  non-root developer, and a newer git always skips the partial-clone keep
  scenario), so a strict local rule would break the suite on every
  workstation. Leaving skips unchecked everywhere was rejected too: CI is the
  one controlled environment, and a tool that silently went missing there is
  exactly the drift this work exists to catch. The suite already uses this
  split once: the prompt-input probe fails in CI and skips elsewhere.
- **Skipped scenarios are named, not just counted.** Several skip sites print
  a reason to standard error and some print nothing. A uniform named record
  makes the CI-only rule auditable and costs one line per skip.
- **The form of the live-agent exemption is left to the design.** The PRD
  fixes what the exemption must do (an exact list, a printed record with
  reasons, stale-entry detection); whether it is carried by a tag filter, a
  separate job or an allow list in the harness is a technical choice.
- **The package-run check fails in CI and skips visibly elsewhere.** In CI a
  zero exit would let `go test ./...` print `ok`, which is the false signal
  the brief names, so it fails there; the CI callers that legitimately run
  the package tree without the binary leave the two tests out by name (R11).
  Off CI it skips with an explicit `functional suite not run` line rather
  than failing, so a developer without the binary isn't handed a red they
  can't clear (amended 2026-12-17).

## Known Limitations

- The five live-agent scenarios still don't run in CI. The exemption record
  makes their absence visible on every run; it doesn't measure them.
- Two scenarios skip on every CI host today (the git-older-than-2.45 keep and
  the second-uid owner scenarios), and the job-directory scenarios that need
  `hdiutil` or root skip on Linux. Under R8 each needs a declared
  expectation; they remain unmeasured in CI.
- godog's strict mode also fails a step that matches more than one
  definition. Any step that is ambiguous today becomes a failure and has to
  be disambiguated as part of this change.
- The Claude integration step's condition read an API-key variable defined only
  in that step's own environment, so runs skipped it. It was removed rather
  than repaired, and the exemption record still names the scenario on the main
  functional run (amended 2026-12-23).
