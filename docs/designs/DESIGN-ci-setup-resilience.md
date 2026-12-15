---
schema: design/v1
status: Draft
problem: |
  koto, niwa and shirabe each fetch tools in CI from GitHub release assets and
  the GitHub API in steps that try once: a bare setup-tsuku use, a bare
  `tsuku install`, a bare `curl`, or cargo-audit compiled from crates.io. Retry,
  where it exists at all, is copied inline per step with no final message
  naming the download, and nothing stops a new workflow from adding another
  bare install. The design has to give each repository one install path that
  retries, warns and names a failed download, carries the workflow's token,
  can be made to fail on purpose for a proof run, and is enforced by a static
  check.
upstream: docs/prds/PRD-ci-setup-resilience.md
---

# DESIGN: Retried tool downloads in koto, niwa and shirabe CI

## Status

Draft

## Context and Problem Statement

Every CI job in koto, niwa and shirabe starts by fetching tools it doesn't
build, and those fetches fail now and then: a signed release-asset redirect
expires, a request stalls, or an anonymous GitHub API call runs out of the
runner's shared budget. When that happens the job goes red on a setup step
and the run reports nothing about the change under test. The requirements
this design answers ask for four things of every such fetch, which they call
a covered download: a setup or post-test step, or a command inside one, that
fetches a tool from a GitHub release asset, through the GitHub API, or from
crates.io. Steps other work owns (koto's recipe step,
`scripts/ci/tsuku-distributed-install.sh`, with its aggregate `validate`
check, and niwa's functional suite job) are not covered downloads.

The four asks are these. The whole command is retried, two or three attempts
in all, at least 5 seconds apart, whatever the failure, with the pauses
adding up to no more than 60 seconds and no pause at all when the first
attempt works. A failed attempt with a retry left emits a `::warning`
containing the tool and `attempt <n> of <N> failed`; the last failure emits a
`::error` containing the tool, the pinned version or ref (or `latest`), and
`failed after <N> attempts`, and the step exits non-zero. Every setup or
post-test step that runs `tsuku install`, `gh` or a `curl` to
`api.github.com` has the workflow's token in its step, job or workflow
environment. And a `workflow_dispatch` boolean input makes the first attempt
of every covered download fail on purpose, so one hand-triggered run per
repository can show the retry working; pull request and push runs never
inject anything.

Today the three repositories are in different places:

- **koto** has no retry and no token anywhere in CI. `validate.yml` pins
  setup-tsuku at d45bd52 (tsuku 0.15.2), which predates tsuku's retry of an
  expired-redirect response; niwa and shirabe pin 2e84519 (tsuku 0.15.6),
  which has it. `scripts/ci/floor-koto.sh` fetches the pinned `install.sh`
  and older koto releases with a single `curl`. `taiki-e/install-action`
  fetches cargo-llvm-cov and cargo-nextest with no token.
  `check-template-freshness.yml`, a reusable workflow shirabe calls at
  `@main`, fetches `install.sh`, which for `latest` asks api.github.com. The
  audit is a `static-checks.list` entry, `cargo install cargo-audit --locked
  && cargo audit`, which compiles cargo-audit from crates.io on every run and
  then clones the RustSec advisory database, both unretried.
- **niwa** has one workflow with covered downloads, `test.yml`. Its setup-tsuku
  step has no step-level retry; its Infisical install has the token but no
  retry; its "Verify recipe installs via tsuku" step runs
  `tsuku install tsukumogami/niwa:niwa --force` with neither (niwa#556).
- **shirabe** already has the model in its composite actions setup-suites and
  setup-floor-koto: two attempts, a 10-second pause, a first-attempt warning,
  the token on its `tsuku install` steps. But five workflows
  (check-skill-gate three times, check-koto-open, check-preflight-scripts,
  check-skill-session, run-evals) call setup-tsuku and `tsuku install`
  directly with no retry, `build-and-test.yml` copies the retry inline four
  times, `macos-floor.yml` and `cancel-closed-pr-macos-runs.yml` download yq
  with a single `curl`, and none of it prints a final message naming the
  download. Its `check-tsuku-install-token.sh` checks only that workflow
  `tsuku install` steps carry `GITHUB_TOKEN`; it doesn't read composite
  actions or check retry, which is how the five workflows kept bare installs.

The technical problem is to give each repository one install path, used by
every covered download, that behaves the same way; to make the proof run
reach every covered download in a repository from a single dispatch, even
though shirabe's downloads are spread over ten workflows and koto's include a
reusable workflow that runs in other repositories' checkouts; to replace
koto's from-source cargo-audit with a prebuilt binary whose checksum is
verified, keeping the audit in the same job, on the same events, with the
same effect on the result; and to add a static check per repository that
fails a pull request adding a bare install. All of it has to stay inside CI
workflow files, composite actions, CI helper scripts and their tests: no
product code, no installer shipped to users, and no change to tsuku.

## Decision Drivers

- **The proof is a single hand-triggered dispatch per repository.** The
  acceptance run is a `workflow_dispatch` run on a scratch branch, triggered
  once, whose log shows an injected failure, a warning and a later success
  for every covered download in the repository's inventory, with no job
  re-run. Whatever shape the install path takes, one dispatch has to reach
  all of it.
- **`uses:` steps can't loop.** setup-tsuku and taiki-e/install-action are
  actions, so a shell retry loop can't wrap them; their retry has to be built
  from repeated steps, which bounds how many attempts are practical.
- **One behavior, stated once.** Retry count, pauses, message text and the
  injection switch should live in one place per repository, so the warning
  and error lines the acceptance criteria grep for can't drift between steps.
- **Bounded cost.** No pause on the happy path, at most three attempts and
  60 seconds of pauses per download, so a real outage still fails fast and a
  passing run is no slower than today.
- **No cross-repository coupling.** koto's and niwa's CI must not start
  depending on shirabe's release refs, and tsuku is out of reach, so each
  repository carries its own copy of the install path.
- **Verification stays intact.** Retry wraps the download and its checksum
  check together; it never skips a check, and a checksum mismatch that
  persists still fails the step.
- **Untrusted input stays data.** Tool lists, versions and the injection
  input reach shell through environment variables, never through `${{ }}`
  interpolation inside a script body.
- **Minimal disturbance to what other work owns.** koto's `validate`
  aggregate job, its recipe step and niwa's functional suite steps aren't
  edited, beyond the trigger lines a workflow needs to be dispatched or
  called.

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
