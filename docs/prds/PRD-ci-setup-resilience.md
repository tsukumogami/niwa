---
schema: prd/v1
status: Draft
problem: |
  Pull requests and main runs in koto, niwa and shirabe go red when a tool the
  CI job downloads can't be fetched on the first try, or when a setup or
  post-test step calls the GitHub API without the workflow's token and runs out
  of the runner's shared anonymous budget. In one week of December 2026 one
  tsuku install step failed 118 times across the three repositories.
goals: |
  A transient download or API failure during setup no longer decides a run: the
  run goes on to report what the change did, or fails with a message naming the
  download. Every setup and post-test GitHub API call runs with the workflow's
  token, and jobs added later get the same protection without extra effort.
upstream: docs/briefs/BRIEF-ci-setup-resilience.md
source_issue: 556
---

# PRD: CI runs that survive a failed tool download

## Status

Draft

## Problem Statement

Every CI job in koto, niwa and shirabe starts by fetching tools it doesn't
build: tsuku, then koto, yq, older koto releases for floor checks, cargo-audit,
and recipe installs that list a repository's recipes through the GitHub API.
Those fetches go to GitHub release assets and the GitHub API, and both fail now
and then for reasons no contributor controls. A release-asset request comes back
with an expired signed redirect (an HTTP 618-style status) or stalls; an API
call made without the workflow's token draws on the runner IP's
60-requests-an-hour budget, which every other job on the same shared runner is
also spending.

When one of these fetches fails, the job fails, and so does the required check.
During December 7 to 14, 2026, one tsuku install step failed 118 times across
the three repositories. shirabe's skill-gate workflow lost 44 runs to the step
that sets up tsuku and about 30 more to the tool and koto installs after it,
because five of its workflows install tsuku and its tools directly, with no
retry, outside the shared setup step shirabe already has. niwa's setup step
failed nine times, and its recipe-install step runs with no token at all
(tsukumogami/niwa#556), so it fails whenever the runner's anonymous budget is
gone, and a rerun an hour later can fail the same way. koto's main went red
about eight times on an unauthenticated API call during setup; koto has no
retry anywhere in CI, and its tsuku setup is pinned to a release older than
the one that retries an expired redirect.

The cost isn't only the minutes. A red check on a setup step, or one that reads
like a test failure, sends the author digging through logs for a problem their
change didn't cause, and teaches them to re-run jobs. Once re-running is
routine, people stop trusting red, which is how a real failure gets re-run and
waved through.

## Goals

- A contributor's run in any of the three repositories is not decided by
  whether GitHub served a release asset or an API response on the first try.
- When a download really can't be fetched, the run's failure says which tool
  and which download failed, so nobody has to read a test log to rule out their
  change.
- No setup or post-test step depends on the runner's anonymous GitHub API
  budget.
- A job added later inherits the same protection from the repository's shared
  install path, and the repository's own CI flags a job that bypasses it.

## User Stories

- As a contributor opening a niwa pull request, I want a release-asset download
  that fails once during setup to be tried again, so that my check goes green
  without my re-running the job.
- As a maintainer reading a red shirabe main run during a GitHub release-asset
  outage, I want the failed step to name the tool and the download that failed,
  so that I wait out the outage instead of reverting the last merge.
- As a koto maintainer, I want setup steps that call the GitHub API to run with
  the workflow's token, so that main doesn't go red because another job on the
  shared runner spent the anonymous budget.
- As a maintainer adding a CI job to koto that needs tsuku and a tool, I want to
  call the repository's shared install step and have its CI refuse a bare
  install line, so that the new job is protected without my remembering how.

## Requirements

### Functional

- **R1. Every covered download is retried.** In koto, niwa and shirabe, every
  CI step that downloads or installs a tool from a GitHub release asset or
  through the GitHub API makes at least two attempts before failing the step,
  with a pause of at least 5 seconds between attempts. Covered steps: setting
  up tsuku; `tsuku install` calls; installs of koto, including older koto
  releases for floor checks; yq downloads; recipe installs; and the
  cargo-audit install and its advisory-database fetch. A step that retries
  internally (such as a downloader's own retry option) satisfies R1 only if
  that retry also covers expired-redirect and connection-reset failures.
- **R2. A final download failure names the download.** When every attempt of a
  covered download fails, the step emits a GitHub Actions `::error` annotation
  whose text names the tool, the version or ref when one is pinned, and says
  the download failed after all attempts. The annotation is emitted by the
  step itself, not left to the downloader's own error output.
- **R3. A first-attempt failure is visible but not fatal.** When an attempt
  fails and another remains, the step emits a `::warning` annotation naming the
  tool and the attempt, then retries. A run whose retry succeeds passes.
- **R4. Setup and post-test API calls carry the token.** Every setup or
  post-test step in the three repositories that calls the GitHub API, directly
  or through tsuku, runs with `GITHUB_TOKEN` set from the workflow's token,
  including niwa's "Verify recipe installs via tsuku" step (niwa#556).
- **R5. One shared install path per repository.** Each repository has one
  shared install step that applies R1 to R4, and every covered download in that
  repository's workflows goes through it or through a helper it uses. shirabe's
  existing setup-suites and setup-floor-koto actions count as its shared path.
- **R6. CI flags a covered install outside the shared path.** Each repository's
  static CI checks fail a pull request that adds a `tsuku install` or a
  setup-tsuku use outside the shared install path, or a covered install step
  without `GITHUB_TOKEN`, and the failure names the file and line. The checks
  read composite actions as well as workflow files.
- **R7. koto's setup-tsuku pin includes tsuku's redirect retry.** koto uses a
  setup-tsuku ref no older than the one shirabe and niwa use, which retries an
  expired-redirect response.
- **R8. cargo-audit is not built from source on every run.** koto's audit
  installs a prebuilt, checksum-verified cargo-audit binary instead of
  compiling it, and stays where it runs today, with the same events and the
  same effect on the job's result.
- **R9. Fault injection for the proof run.** Each repository can run its CI
  through `workflow_dispatch` with an input that makes the first attempt of
  every covered download fail on purpose, so R1 to R3 can be shown on a
  scratch branch without waiting for GitHub to fail. With the input unset (and
  on every `pull_request` and `push` run) no attempt is failed on purpose.

### Non-functional

- **R10. Scope of change.** The change touches only CI workflow files, composite
  actions and CI helper scripts in the three repositories. No product code,
  test, installer shipped to users, or tsuku source changes.
- **R11. No new runtime on the happy path.** On a run where every download
  succeeds first time, the retry adds no sleep, and the koto static-checks job
  is no slower than before (R8 should make it faster).
- **R12. Bounded retries.** A covered download makes at most three attempts and
  waits at most 60 seconds in total between them, so a real outage fails the
  job within about a minute of the first failure rather than burning the job's
  timeout.

## Acceptance Criteria

- [ ] In each of koto, niwa and shirabe, a `workflow_dispatch` run on a scratch
      branch, triggered once by hand with the fault-injection input set,
      completes with every job that installs tools passing, and its log shows a
      `::warning` for the injected first-attempt failure of each covered
      download followed by a successful attempt. No job is re-run to get there.
- [ ] In each repository, forcing every attempt of one covered download to fail
      (on a scratch-branch `workflow_dispatch` run or a local run of the helper)
      fails the step with a `::error` annotation that names the tool and the
      download, and the job's failure is reported on that setup step, not on a
      test step.
- [ ] A search of each repository's `.github/workflows` and `.github/actions`
      finds no setup or post-test step that runs `tsuku install`, `gh`, or a
      `curl` to `api.github.com` without `GITHUB_TOKEN` (or `GH_TOKEN` for `gh`)
      in the step, job or workflow environment, apart from steps this PRD's
      Out of Scope section names.
- [ ] niwa's "Verify recipe installs via tsuku" step runs with `GITHUB_TOKEN`
      set and goes through niwa's shared install path.
- [ ] In each repository, a test commit that adds a bare `tsuku install` step
      outside the shared path, or one without `GITHUB_TOKEN`, makes that
      repository's static CI check fail with a message naming the file and line;
      removing it makes the check pass.
- [ ] koto's workflows reference a setup-tsuku ref equal to or newer than the
      one niwa and shirabe reference.
- [ ] koto's static-checks job log shows cargo-audit installed from a prebuilt
      binary with no `Compiling cargo-audit` lines, and the audit still runs on
      the same events with the same pass/fail effect on the job.
- [ ] On a `pull_request` run with no fault-injection input, no covered download
      logs an injected failure and no retry sleep occurs when every download
      succeeds first time.
- [ ] Each repository's diff touches only paths under `.github/` or CI helper
      script directories (koto `scripts/ci/`, shirabe `scripts/` CI checks),
      and no test file, product source file or user-facing installer.
- [ ] Each repository's pull request references tsukumogami/niwa#556, and the
      niwa pull request closes it.

## Out of Scope

- **Test changes.** A flaky test is a different problem; this work stops setup
  from failing, not tests.
- **Pinning versions for reproducibility.** A pin is in only where it is how a
  download becomes reliable, as with koto's setup-tsuku ref (R7).
- **niwa's functional suite job** and **koto's recipe step together with its
  aggregate required check** (`tsuku-distributed-install.sh` and the `validate`
  gate). Other work owns those. The koto recipe step is also the likeliest
  source of koto's unauthenticated API reds on main; its token and retry belong
  to that other work, and R4's acceptance search excludes it.
- **Changes to tsuku itself**, including setup-tsuku's own retry, an install
  input on setup-tsuku, or retrying the recipe listing inside tsuku. The fix
  lands in the three repositories' CI, which tsuku's release cadence doesn't
  gate.
- **Toolchain and package-manager setup** that actions manage themselves
  (setup-go, rust-toolchain, rust-cache), and `npm`, `apt` and `brew` installs
  that don't fetch from GitHub. They aren't where the failures were counted.
- **Release workflows** triggered by tags, which already run with the token and
  aren't pull request or main runs.
- **Other repositories** (tsuku, bunki, dot-niwa).

## Decisions and Trade-offs

- **Retry rather than cache or a vendored binary, except for cargo-audit.**
  The failures are transient: an expired redirect or a stalled request that
  succeeds seconds later. A retry fixes that for every tool with one pattern
  and already works in shirabe's setup-suites. A cache would still need a cold
  fetch and adds key management; a vendored binary is a pin made for
  reliability, which the brief rules in only when it's how the download
  becomes reliable. cargo-audit is the exception: compiling it from crates.io
  on every run is itself the fragile download, and koto already installs two
  other cargo tools as prebuilt, checksum-verified binaries, so R8 applies the
  same pattern there.
- **A shared install path per repository, not one action shared across
  repositories.** shirabe's setup-suites reads shirabe's own checkout files,
  so koto and niwa can't call it as is, and a cross-repository action would tie
  koto's and niwa's CI to shirabe's release refs. Putting the retry in tsuku's
  setup-tsuku would help all three after a ref bump, but tsuku changes are out
  of scope. Each repository gets its own small shared step modeled on
  setup-suites; the design decides its exact shape.
- **koto's audit stays where it runs today.** Moving it to a scheduled run
  would change what blocks a merge and touch the aggregate required check that
  other work owns. Installing a prebuilt binary and retrying the advisory fetch
  removes the fragile part without changing coverage.
- **Two to three attempts with a short pause.** shirabe's two attempts with a
  10-second pause already absorb most transient failures; R12 caps the total so
  an outage still fails fast. The design picks the count inside that range.
- **Fault injection is a workflow_dispatch input.** The acceptance proof must
  come from a run triggered once by hand, not from re-running jobs, and GitHub
  can't be made to fail on demand. An input that fails the first attempt on
  purpose, ignored on every other event, is the smallest way to show R1 to R3.
- **The token check grows to cover composite actions and the shared path.**
  shirabe's check-tsuku-install-token.sh reads only workflow files and checks
  only the token, which is how five workflows kept bare, unretried installs.
  R6 extends the same check rather than adding a second one.

## Known Limitations

- Retries don't help during a GitHub outage longer than about a minute; the run
  still fails, but R2 makes the failure say why.
- koto's main can still go red on the recipe step's unauthenticated call until
  the other work that owns that step lands.
- tsuku's own GitHub API recipe listing doesn't retry; R1 covers it by retrying
  the whole install command from outside.
