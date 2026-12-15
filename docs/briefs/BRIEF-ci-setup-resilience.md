---
schema: brief/v1
status: Draft
problem: |
  Pull requests and main runs in koto, niwa and shirabe go red when a tool the
  CI job downloads can't be fetched on the first try, or when a setup or
  post-test step calls the GitHub API without a token and runs out of the
  runner's shared anonymous budget. The red check has nothing to do with the change.
outcome: |
  A contributor whose run hits a passing download or API hiccup sees the run go
  green anyway, or sees it fail with a message that names the download that
  failed rather than a test. Re-running jobs stops being part of landing a PR.
motivating_context: |
  In one week of December 2026, one tsuku install step failed 118 times across
  the three repositories, and koto's main went red about eight times on an
  unauthenticated API call in setup. tsukumogami/niwa#556 reports the niwa case.
---

# BRIEF: CI runs that survive a failed tool download

## Status

Draft

## Problem Statement

Every CI job in koto, niwa and shirabe starts by fetching tools it doesn't
build: tsuku itself, then koto, yq, an older koto release for floor checks,
and recipe installs that list a repository's recipes through the GitHub API.
Those fetches go over the network to GitHub release assets and the GitHub API,
and both fail now and then for reasons no contributor controls. A release
asset download returns an error page or stalls; an API call made without the
workflow's token draws on the runner IP's 60-requests-an-hour budget, which
every other job on the same shared runner is also spending.

When one of these fetches fails, the job fails, and so does the required
check. During the week of December 7 to 14, 2026, one tsuku install step
failed 118 times across the three repositories. Most of those were in
shirabe, where the step that sets up tsuku failed 44 times in one job alone,
and the tool and koto installs that follow it about 30 more. niwa's setup
step failed nine times, and its recipe-install step runs with no token at all
(tsukumogami/niwa#556), so it fails whenever the runner's anonymous budget is
gone, and a rerun an hour later can fail the same way. koto's main went red
about eight times on an unauthenticated API call during setup.

The cost isn't only the minutes. A red check on a setup step, or one that
lands right after the tests and reads like a test failure, sends the author
digging through logs for a problem their change didn't cause. The fix they
learn is to re-run the job, and once re-running is routine, people stop
trusting red at all, which is the point at which a real failure gets
re-run and waved through.

The three repositories don't handle this the same way. shirabe already has a
shared setup step that retries its installs and passes the token, plus a
check that refuses an install step running without one, but several of its
own install steps sit outside that step and get neither. niwa and koto have
nothing comparable, and koto's setup is pinned to an older tsuku that doesn't
retry at all.

## User Outcome

A contributor opening a pull request in any of the three repositories no
longer has their run decided by whether GitHub served a release asset on the
first try. A transient download or API failure during setup is absorbed and
the run goes on to report what the change actually did. When a download
really can't be fetched, the run still fails, but the message names the tool
and the download that failed, so the contributor knows in one glance that
their code isn't the problem and doesn't have to read a test log to find out.

Maintainers reading a red main run get the same clarity: red means a test, a
build or a check failed, or it says plainly that a download did. And a
maintainer adding a new CI job reuses the same install step the existing jobs
use, so the new job gets the same protection without anyone remembering to
add retries or the token by hand.

## User Journeys

### A contributor's PR survives a flaky asset download

A contributor pushes a change to a niwa pull request. While the job sets up
tsuku, GitHub returns an error for the release asset on the first request.
The step tries again, gets the asset, and the run carries on to the tests.
The contributor sees a green check and never learns anything went wrong.

This validates that a transient download failure no longer turns a PR red.

### A maintainer reads a red main run that really is a download

GitHub has a longer outage on release assets, and a shirabe main run can't
fetch koto after every try. The run goes red. The maintainer opening it sees
a failed setup step whose last line says which tool's download failed and
from where, not a failing test or a bare exit code. They know to wait out
the outage rather than revert the last merge.

This validates that an unrecoverable download fails with a message that
points at the download.

### A recipe install no longer spends the anonymous API budget

koto's setup lists recipes through the GitHub API on a busy shared runner
whose anonymous budget is already spent by other jobs. Because the step now
runs with the workflow's token, the call draws on the repository's own
budget, succeeds, and the job proceeds. Neither the contributor nor the
maintainer has to wait an hour for a reset and re-run.

This validates that no setup or post-test step depends on the anonymous
API budget.

### A maintainer adds a new CI job

A maintainer adds a job to koto that needs tsuku and yq. They call the
repository's shared install step instead of writing their own `tsuku install`
lines, and the job inherits the retries and the token. If they write a bare
install line anyway, the repository's CI check says so before the PR merges.

This validates that the protection holds for jobs written after this work.

## Scope Boundary

**In scope:**

- The steps in koto, niwa and shirabe CI workflows that download or install a
  tool the job needs: setting up tsuku, the tool installs that follow it,
  installs of koto and of older koto releases for floor checks, and recipe
  installs.
- Setup and post-test steps that call the GitHub API, and whether they run
  with the workflow's token.
- How a failed download reports itself: what the failing step says when a
  tool can't be fetched after the job's attempts.
- Keeping jobs added later on the same protected install path, so the
  protection doesn't depend on someone remembering it.
- The advisory dependency audit in koto that rebuilds its audit tool on every
  run, as far as its install is one of these downloads.
- CI workflow files and CI helper scripts in the three repositories, and
  nothing else.

**Out of scope:**

- Test changes. A flaky test is a different problem; this work stops setup
  from failing, not tests.
- Pinning tool versions for reproducibility. Pinning is in only where it is
  how a download becomes reliable.
- niwa's functional suite job, and koto's recipe step together with its
  aggregate required check. Other work owns those; this one keeps to install
  and setup steps.
- Changes to tsuku itself, such as making the CLI retry on its own. The fix
  lands in the three repositories' CI, which tsuku's release cadence doesn't
  gate.
- Other tsukumogami repositories (tsuku, bunki, dot-niwa). Their CI may share
  the pattern, but this work covers the three where the failures were counted.

## Open Questions

- Whether the reliable path for each download is a retry, a cache, or a
  pinned binary fetched once. The PRD and design decide per tool.
- Where the shared install step lives: one copy per repository, or a single
  action the three repositories share.
- Whether koto's advisory audit moves to a scheduled run instead of running
  on every pull request.

None of these block the brief; each is a choice the downstream PRD or design
owns.

## References

- tsukumogami/niwa#556, the unauthenticated recipe-install step in niwa's
  test workflow.
