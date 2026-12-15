---
schema: brief/v1
status: Draft
problem: |
  niwa's functional suite reports green when some of its scenarios never ran:
  an undefined or pending step leaves its scenario unrun without failing the
  run, and a plain package test run skips the whole suite and still passes.
  A green result can't be read as "every scenario ran and passed".
outcome: |
  A contributor or reviewer reads a green functional run, on a pull request,
  on main or locally, as proof that every scenario meant to run did run. A
  scenario that couldn't run either fails the run or is named, with its
  reason, in an exemption record the run prints.
---

# BRIEF: niwa strict functional suite

## Status

Draft

This brief frames what a green functional run must mean for niwa's
contributors and reviewers. The downstream PRD owns the exact rules for
exempt scenarios and for steps that skip on a missing tool.

## Problem Statement

niwa's end-to-end behaviour is covered by a functional suite of Gherkin
scenarios that drive the compiled binary. People treat that suite's result as
the answer to "does niwa still work?": CI gates pull requests and main on it,
and contributors run it before pushing.

The result overstates what was tested, in three ways.

First, a scenario can be left unrun without failing anything. When a step in a
scenario matches no step definition, or when a step declares itself pending
because a prerequisite is absent, the scenario stops and the run still
reports success. In the last measured green run on main, 5 of 237 scenarios
never ran (every scenario that needs a live Codex or Claude session), and the
job summary looked the same as one where all 237 passed. One of those five
fails wherever it can run (tsukumogami/niwa#304), and CI has never shown it.
A typo in a newly added step would go the same way: the new scenario would
never run, and nobody would see a red check.

Second, the suite's own entry point hides itself. A developer who runs the
whole Go test tree without the environment the suite expects gets the
functional package reported as passing, with zero scenarios executed.

Third, re-running a single scenario in isolation by naming its file and line
doesn't get through the suite's path handling (tsukumogami/niwa#515), so
narrowing a failure means copying a scenario into a scratch feature file.

The common shape is a check that reports success without testing anything
(tsukumogami/niwa#305). Nothing in the result separates "ran and passed" from
"didn't run".

## User Outcome

A niwa contributor or reviewer looks at a green functional run and can trust
it: every scenario that was supposed to run did run and passed. A scenario
that can't run, because a step has no definition or a prerequisite is
missing, turns the run red and is named. The exceptions are the few scenarios
that need a live agent session; the run lists each of those by name, with the
reason, in an exemption record it prints every time.

A developer who runs the plain package test tree without the suite's setup is
told the suite didn't run, through a failure rather than a passing line. And
when a scenario fails, the developer can re-run just that scenario by naming
its file and line.

## User Journeys

### A contributor's new scenario has a step that matches nothing

A contributor adds a scenario for a new command and mistypes one step, so it
matches no definition. Today the scenario never runs and CI stays green. With
this feature, the pull request's functional check fails and its output names
the undefined step, so the contributor fixes the wording before review.

### A reviewer reads a green run on main

A maintainer checks the functional job on main after a merge. The summary
shows no undefined and no pending scenarios. The live-agent scenarios that CI
can't run appear by name in the exemption record the run prints, each with
the reason it's exempt, so the maintainer knows exactly what the green result
does and doesn't cover.

### A developer runs the whole test tree

A developer runs every Go test in the repository before pushing, without the
functional suite's binary set up. Instead of a passing line for the
functional package, they get a failure that says no scenario ran and how to
run the suite properly.

### A developer narrows a failing scenario

A scenario fails in CI. The developer re-runs only that scenario locally by
naming its feature file and line, and the run executes that one scenario, not
the whole file.

## Scope Boundary

**In scope:**

- Making undefined and pending steps fail the functional run, on pull
  requests, on main and locally.
- A named, printed exemption for the scenarios that need a live agent
  session, with the reason each is exempt.
- How a step that skips because a host tool or privilege is missing is
  treated, decided once for CI and for local runs.
- Making a plain package test run report a failure, not a pass, when the
  functional suite ran no scenario.
- Letting a single scenario be selected by its file and line.
- Changes confined to tests, the test harness and CI workflow
  configuration.

**Out of scope:**

- Fixing the failing Codex skill-discovery scenario itself; it stays
  tracked in tsukumogami/niwa#304 and is exempt here like the other
  live-agent scenarios.
- Installing Codex or Claude in CI so the live-agent scenarios run there.
- Isolating niwa's unit tests from the developer's session environment.
- The race between concurrent unnamed instance creations.
- Branch protection and required-check settings.
- Any change to niwa's product behaviour.

## Open Questions

- What form the exemption takes for the live-agent scenarios, and how the
  run shows it printed every exempt scenario.
- Whether a step that skips on a missing host tool or privilege fails the
  run only in CI or everywhere.
