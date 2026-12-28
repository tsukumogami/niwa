---
schema: prd/v1
status: In Progress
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
source_issue: 556
absorbed:
  - docs/briefs/BRIEF-ci-setup-resilience.md
---

# PRD: CI runs that survive a failed tool download

## Status

In Progress

Absorbed [the brief](docs/briefs/BRIEF-ci-setup-resilience.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because pull requests and main runs in koto, niwa and
shirabe go red for reasons unrelated to the change under test: a tool the job
downloads from a GitHub release asset or through the GitHub API fails on the
first try, or a setup step calls the API without the workflow's token and runs
out of the runner's shared anonymous budget. The red check names a setup step,
or reads like a test failure, and contributors learn to re-run jobs until red
stops meaning anything. This document's Problem Statement states that in full,
with the December 2026 counts.

The outcome it asked for is a contributor whose run absorbs a passing download
or API hiccup and goes on to report what the change did, or fails with a
message naming the download rather than a test; a maintainer who reads a red
main run and knows at once whether a download or the code failed; and a
maintainer who adds a job and gets the same protection from the repository's
shared install path without remembering it. The Goals and User Stories carry
that, along with the paths it was framed around: a PR that survives a flaky
asset download, a red main run that really is a download, a recipe install
that no longer spends the anonymous budget, and a new CI job.

Its boundary holds the install and download steps and the setup and post-test
API calls in the three repositories' CI, changed only in CI workflow files and
helper scripts. It leaves out test changes, pinning for reproducibility alone,
niwa's functional suite job, koto's recipe step and aggregate check, changes to
tsuku itself, and other repositories. The Requirements and Out of Scope carry
that boundary.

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
- As a koto contributor, I want the audit to install a ready-made cargo-audit
  instead of compiling it, so that a crates.io hiccup during that build doesn't
  fail my static checks.
- As a maintainer adding a CI job to koto that needs tsuku and a tool, I want to
  call the repository's shared install step and have its CI refuse a bare
  install line, so that the new job is protected without my remembering how.
- As the engineer landing this change, I want to trigger one run by hand with
  the first attempt of every covered download forced to fail, so that I can
  show the retries work without waiting for GitHub to fail on its own.

## Requirements

### Terms

- **Setup step**: a workflow step, or a step inside a composite action, that
  installs or configures something the job uses and runs no test, build or
  check of the repository's own code.
- **Post-test step**: a step that runs after the job's test, build or check
  commands and isn't one of them (for example a recipe-install verification).
- **Covered download**: a setup or post-test step, or a command inside one,
  that fetches a tool from a GitHub release asset, through the GitHub API, or
  from crates.io: setting up tsuku; every `tsuku install`; installs of koto,
  including older koto releases for floor checks; yq downloads; recipe
  installs; the cargo-audit install; and cargo-audit's advisory-database
  fetch. Steps named under Out of Scope (koto's recipe step and its aggregate
  check, and niwa's functional suite job) are not covered downloads, in every
  requirement and criterion below.
- **Inventory**: the list of every covered download in a repository, by file
  and step name. The design publishes it for each repository; the acceptance
  criteria check against it.

### Functional

- **R1. Every covered download is retried.** Each covered download makes at
  least two and at most three attempts (R12 names one exception) before
  failing its step, with a pause
  of at least 5 seconds before each retry. A failure of any kind is retried,
  including an HTTP error such as 404, because the step can't tell a transient
  asset-host error from a permanent one; R2's message covers the permanent
  case. A downloader's own internal retry doesn't count toward R1: the retry
  wraps the whole command.
- **R2. A final failure names the download.** When the last attempt of a
  covered download fails, the step emits a GitHub Actions `::error` annotation
  and exits non-zero. The annotation text contains the tool name, the pinned
  version or ref (or the word `latest` when none is pinned), and the phrase
  `failed after <N> attempts`, for example
  `::error title=install::downloading koto v0.14.1 failed after 3 attempts`.
  The step emits it itself, not the downloader.
- **R3. A failed attempt that has a retry left warns and retries.** The step
  emits a `::warning` annotation containing the tool name and
  `attempt <n> of <N> failed`, then pauses and retries. A step whose retry
  succeeds passes, and so does its job if nothing else fails.
- **R4. Setup and post-test API calls carry the token.** Every setup or
  post-test step in the three repositories that runs `tsuku install`, `gh`, or
  a `curl` to `api.github.com` has `GITHUB_TOKEN` (or `GH_TOKEN` for `gh`) set
  from the workflow's token in its step, job or workflow environment. This
  includes niwa's "Verify recipe installs via tsuku" step (niwa#556).
- **R5. One shared install path per repository.** Each repository has one
  shared install step, a composite action or a CI helper script called from
  one, that applies R1 to R3 and sets the token for R4. Every covered download
  in the repository runs through it. shirabe's existing setup-suites and
  setup-floor-koto actions are its shared path, extended where needed.
- **R6. Each repository's static CI checks refuse a bypass.** Each repository
  has a static check (shirabe extends its check-tsuku-install-token.sh; koto
  and niwa add one modeled on it) that runs on every pull request and fails,
  naming the file and line, when a workflow file or composite action contains
  a `tsuku install` or a setup-tsuku use outside the shared install path, or a
  `tsuku install` with no `GITHUB_TOKEN` in its step, job or workflow
  environment. Steps named under Out of Scope are on the check's allowlist.
- **R7. koto's setup-tsuku ref includes tsuku's redirect retry.** koto's
  setup-tsuku ref is the same commit as, or a descendant of, the newest ref
  niwa or shirabe uses when the change lands (today both use the tsuku 0.15.6
  commit, which retries an expired-redirect response).
- **R8. cargo-audit is not built from source.** koto's audit installs a
  prebuilt cargo-audit binary whose checksum the installer verifies against a
  published value, failing the step on a mismatch, and keeps running in the
  same job, on the same events, with the same effect on the job's result.
- **R9. Fault injection for the proof run.** Each repository's workflows that
  contain covered downloads accept a `workflow_dispatch` boolean input that,
  when true, makes the first attempt of every covered download fail before it
  fetches anything, logged as an injected failure. On `pull_request` and
  `push` runs, and on dispatch runs with the input false, no attempt is failed
  on purpose.

### Non-functional

- **R10. Scope of change.** The change touches only CI workflow files,
  composite actions, CI helper scripts and tests of those helper scripts in
  the three repositories. No product code, product test, installer shipped to
  users, or tsuku source changes.
- **R11. No pause on the happy path.** When every attempt of a covered
  download succeeds first time, the step makes one attempt and pauses not at
  all, and logs no retry line.
- **R12. Bounded retries.** The pauses between the attempts of one covered
  download add up to at most 60 seconds, so a persistent failure fails the
  step after at most three attempts and a minute of waiting, plus the time the
  attempts themselves take. One download is an exception to this limit and to
  R1's three attempts: niwa's Infisical CLI install, whose pauses may add up to
  300 seconds, because its step comes before the long suites now, so a long
  wait costs minutes and saves a 50-minute job. Each of its attempts has a time
  limit, so the step still has a firm end. A failure whose output shows that
  waiting can't help, a wrong checksum for example, still gets three attempts
  at most.

## Acceptance Criteria

- [ ] (R1, R3, R9) In each of koto, niwa and shirabe, a `workflow_dispatch`
      run on a scratch branch, triggered once by hand with the fault-injection
      input true, finishes with every job that contains a covered download
      passing. Its log shows, for every entry in that repository's inventory,
      an injected-failure line, a `::warning` containing `attempt 1 of`, and a
      later successful attempt. No job is re-run to get there.
- [ ] (R1, R12) In that same run, the log timestamps show at least 5 seconds
      between each injected failure and the retry that follows it.
- [ ] (R2, R12) In each repository, a scratch-branch `workflow_dispatch` run in
      which every attempt of one covered download is made to fail (for example
      by pointing it at a version that doesn't exist) fails on that setup step,
      not on a test step. The step's log shows no more than three attempts and
      pauses totalling no more than 60 seconds (R12's exception has its own
      limits), a non-zero exit, and a `::error`
      annotation containing the tool name, the version, and
      `failed after <N> attempts`.
- [ ] (R1) In koto's static-checks job, the cargo-audit advisory-database fetch
      appears in the inventory and shows the injected failure and retry in the
      first criterion's run.
- [ ] (R4) Each repository's R6 static check passes on the final branch, and a
      search of its `.github/workflows` and `.github/actions` finds no setup or
      post-test step running `tsuku install`, `gh` or a `curl` to
      `api.github.com` without the token in its step, job or workflow
      environment, apart from the steps under Out of Scope.
- [ ] (R4, R5) niwa's "Verify recipe installs via tsuku" step runs through
      niwa's shared install path with `GITHUB_TOKEN` set.
- [ ] (R5) No workflow file in shirabe's check-skill-gate, check-koto-open,
      check-preflight-scripts, check-skill-session or run-evals workflows
      contains a `tsuku install` or setup-tsuku use outside the shared path.
- [ ] (R6) In each repository, each of three test commits makes the static
      check fail with a message naming the file and line, and reverting it
      makes the check pass: a bare `tsuku install` step in a workflow, a bare
      setup-tsuku use in a workflow, and a `tsuku install` without
      `GITHUB_TOKEN` inside a composite action.
- [ ] (R7) koto's setup-tsuku ref is the same commit as, or a descendant of,
      every setup-tsuku ref niwa and shirabe use (checked with
      `git merge-base --is-ancestor` in a tsuku checkout).
- [ ] (R8) koto's static-checks job log shows cargo-audit installed from a
      prebuilt binary with a checksum check and no `Compiling cargo-audit`
      lines, and the audit still runs on `pull_request` and `push` with the
      same effect on the job's result.
- [ ] (R9, R11) A `pull_request` run and a `push` run to main after the change
      log no injected failure and, where every download succeeds first time,
      no retry line.
- [ ] (R10) Each repository's diff touches only paths under `.github/`, or CI
      helper script directories (koto `scripts/ci/`, shirabe `scripts/`, niwa
      `scripts/ci/` if added) and tests of scripts there, and no product source
      file, product test or user-facing installer.
- [ ] Each repository's pull request references tsukumogami/niwa#556, which
      tracks this effort across the three repositories, and the niwa pull
      request closes it.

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
- **Every failure is retried, a 404 included.** The asset host's transient
  errors arrive as HTTP statuses too, and tsuku's install command doesn't
  report which kind it hit, so telling permanent from transient would need
  parsing each tool's output. Retrying a bad pin costs about a minute (R12)
  and R2's message still names the version that failed. Only R12's exception
  reads the output, since its retries would cost five minutes.
- **Fault injection is a workflow_dispatch input.** The acceptance proof must
  come from a run triggered once by hand, not from re-running jobs, and GitHub
  can't be made to fail on demand. An input that fails the first attempt on
  purpose, ignored on every other event, is the smallest way to show R1 to R3.
- **The token check grows to cover composite actions and the shared path.**
  shirabe's check-tsuku-install-token.sh reads only workflow files and checks
  only the token, which is how five workflows kept bare, unretried installs.
  R6 extends the same check rather than adding a second one.

## Known Limitations

- Retries don't help during a GitHub outage longer than about a minute (about
  five for niwa's Infisical CLI install, R12's exception); the run still fails,
  but R2 makes the failure say why.
- koto's main can still go red on the recipe step's unauthenticated call until
  the other work that owns that step lands.
- On a pull request from a fork the workflow's token is read-only, but it still
  authenticates API reads, so R4's rate-limit protection holds there too.
- tsuku's own GitHub API recipe listing doesn't retry; R1 covers it by retrying
  the whole install command from outside.
