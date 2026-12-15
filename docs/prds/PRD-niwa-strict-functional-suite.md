---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-niwa-strict-functional-suite.md
source_issue: 305
---

# PRD: niwa strict functional suite

## Status

Draft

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
that couldn't run turns the run red and is named, except for the few
scenarios that need a live agent session, which the run lists by name, with
the reason, in an exemption record it prints every time.

A developer who runs the plain package tests without the suite's setup is told
the suite didn't run, through a non-zero exit rather than a passing line. A
developer chasing a failure can re-run exactly one scenario by naming its
file and line.

## User Stories

- As a contributor adding a scenario, I want a step whose text matches no
  definition to fail the pull request's functional check and name the step,
  so that a typo can't leave my scenario silently unrun.
- As a maintainer reading a green functional run on main, I want the summary
  to show zero undefined and zero pending scenarios, and the live-agent
  scenarios CI can't run listed by name with their reasons, so that I know
  exactly what the green result covers.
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

### Functional

- **R1. Undefined steps fail.** A functional run fails when any selected
  scenario has a step that matches no step definition, and its output names
  the undefined step and its scenario. This holds for every way the suite is
  run: the Linux CI job, the macOS shards, the Makefile targets and a direct
  `go test` with the binary set.
- **R2. Pending steps fail unless exempt.** A functional run fails when any
  selected scenario ends pending, unless that scenario is on the live-agent
  exemption list (R3). A pending exempt scenario doesn't fail the run.
- **R3. Live-agent exemption list.** The exemption covers exactly the
  scenarios that need a live agent session or an agent binary CI doesn't
  install: today the two `@codex-live` scenarios, the `@codex-discovery`
  scenario, the `@codex-posture` scenario and the `@claude-integration`
  scenario. Each entry carries a reason a reader can act on (what the
  scenario needs, and where it does run, if anywhere). The list lives in one
  committed place in the test harness or CI configuration.
- **R4. Printed exemption record.** Every functional run prints an exemption
  record: one line per exempt scenario the run selected, naming the scenario
  (feature file and scenario name) and its reason, and saying whether it ran,
  went pending or was left out. A run that selects no exempt scenario prints
  that the record is empty.
- **R5. Stale exemptions are caught.** An exemption entry that no longer
  matches any scenario in the suite fails the full-suite run, so the list
  can't drift away from the features it describes.
- **R6. Skips are named.** A scenario that ends skipped (a step returned
  godog's skip result, for a missing host tool, a privilege, a platform or a
  tool version) appears in a skip record the run prints, by name with the
  reason it skipped. godog's own summary counts such a scenario as passed, so
  this record is where a reader learns it didn't run.
- **R7. Skips fail in CI only.** In CI (detected the way the suite already
  detects it, `CI` or `GITHUB_ACTIONS` set), a skipped scenario fails the run
  unless its skip is declared expected for that platform in a committed
  record with a reason, and that declaration is printed with the run. Locally,
  a skipped scenario never fails the run; it is only named (R6).
- **R8. The macOS pending is resolved.** The watch-schedule cron scenario no
  longer ends pending on macOS: it either skips with a stated reason covered
  by R7, or runs. The macOS shards pass under R1 and R2.
- **R9. No silent empty package run.** Running the functional package with
  `NIWA_TEST_BINARY` unset exits non-zero and prints a line saying no
  functional scenario ran and how to run the suite. It never prints a passing
  line for the package.
- **R10. Unit runs that skip the suite say so.** CI's and the Makefile's
  plain unit-test invocations, which run the whole package tree without the
  binary today (`go test -race ./...` in the Linux job, the macOS unit
  shards' package list, and `make test-authority`'s unit step), keep passing.
  Each either leaves the functional package out or opts out of R9 explicitly,
  and an opt-out prints that the suite was deliberately not run.
- **R11. A run that selects nothing fails.** A functional run whose paths
  and tags select zero scenarios (a mistyped tag or path) exits non-zero and
  says no scenario was selected. godog itself exits zero in that case.
- **R12. One scenario by file and line.** `NIWA_TEST_PATHS` accepts a
  `path:line` entry and passes it to godog intact, so exactly the scenario at
  that line runs. It still accepts several paths in one value, as the
  Makefile targets and the macOS shards pass them today.

### Non-functional

- **R13. Tests, harness and CI only.** The change touches only files under
  `test/`, the `Makefile`, `.github/workflows/` and the docs and verification
  map that describe how the suite runs. No product code under `cmd/` or
  `internal/` changes behaviour.
- **R14. No extra CI cost.** The change installs no agent binary and makes no
  billed model call in CI, and the Linux and macOS functional jobs take no
  noticeably longer than today.

## Acceptance Criteria

- [ ] With one added scenario whose step matches no definition, the
  functional suite run as CI runs it (`make test-functional`) exits non-zero
  and its output names the undefined step; with that scenario removed, the
  same run passes.
- [ ] With a scenario that isn't exempt made to return pending, the run exits
  non-zero and names the scenario; the same pending result in an exempt
  scenario doesn't fail the run.
- [ ] A green run on a host without `codex` or `claude` reports zero
  undefined and zero pending scenarios, or lists each pending scenario in the
  printed exemption record, and the record names all five live-agent
  scenarios with a reason each.
- [ ] Renaming one exempt scenario so its exemption entry matches nothing
  makes the full-suite run fail and name the stale entry.
- [ ] A run in which a non-exempt scenario skips prints that scenario's name
  and skip reason. With `CI` set and no declared expectation for that skip,
  the run exits non-zero; without `CI` set, it passes.
- [ ] The macOS functional shards pass with strict checking on, and the
  watch-schedule cron scenario no longer reports pending there.
- [ ] `go test ./test/functional/` with `NIWA_TEST_BINARY` unset exits
  non-zero and prints a line saying no functional scenario ran; no `ok` line
  is printed for the package.
- [ ] CI's Linux unit step, the macOS unit shards and `make test-authority`
  still pass, and each run's output says the functional suite was not run
  there or doesn't list the package.
- [ ] A run with `NIWA_TEST_TAGS` set to a tag no scenario carries exits
  non-zero and says no scenario was selected.
- [ ] `NIWA_TEST_PATHS=features/<file>.feature:<line>` runs exactly one
  scenario; a value joining two feature files still runs both files.
- [ ] The diff touches no file under `cmd/` or `internal/`.
- [ ] The pull request references tsukumogami/niwa#305, #304 and #515, and
  closes those it resolves.

## Out of Scope

- Fixing the `@codex-discovery` scenario itself or the delivery behaviour it
  tests; that stays tracked in tsukumogami/niwa#304, and the scenario is
  exempt here like the other live-agent scenarios.
- Installing Codex or Claude in CI so the live-agent scenarios run there; the
  existing Claude integration step, which runs `@claude-integration` when its
  API-key secret is set, is left as it is.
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
- **The package-run check fails rather than warns.** A loud warning with a
  zero exit would still let `go test ./...` print `ok`, which is the false
  signal the brief names. The callers that legitimately run the package tree
  without the binary opt out explicitly (R10).

## Known Limitations

- The five live-agent scenarios still don't run in CI. The exemption record
  makes their absence visible on every run; it doesn't measure them.
- Two scenarios skip on every CI host today (the git-older-than-2.45 keep and
  the second-uid owner scenarios), and the job-directory scenarios that need
  `hdiutil` or root skip on Linux. Under R7 each needs a declared
  expectation; they remain unmeasured in CI.
- godog's strict mode also fails a step that matches more than one
  definition. Any step that is ambiguous today becomes a failure and has to
  be disambiguated as part of this change.
- The Claude integration step's condition reads an API-key variable that is
  defined only in that step's own environment, so it may not fire as
  intended. That is noted, not fixed, here: the exemption record still names
  the scenario on the main functional run either way.
