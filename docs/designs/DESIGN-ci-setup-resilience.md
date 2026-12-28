---
schema: design/v1
status: Planned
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
decision: |
  Each repository gets a small Bash helper, `retry-download.sh`, that runs a
  download command up to three times with 5- and 10-second pauses, prints a
  warning per failed attempt and an error naming the tool and version at the
  end, and fails attempt 1 on purpose when `CI_INJECT_DOWNLOAD_FAILURE` is
  true. koto and niwa wrap it in a `ci-download` composite action that also
  carries their `uses:` downloads as guarded two-attempt pairs; shirabe puts it
  in its existing setup actions. Every `tsuku install` and install-action step
  carries the workflow's read-only token, koto installs a prebuilt cargo-audit
  and clones the advisory database through the helper, and a static check per
  repository flags any install that skips the shared path. The proof is one
  dispatch per repository of a workflow already on `main`, with an
  `inject-download-failure` input that proof jobs pass to the workflows they
  call. niwa is built first and merged last, so niwa#556 closes when all three
  are done.
rationale: |
  One helper per repository keeps the three repositories independent while
  giving every download the same attempt count, messages and switch, and an
  environment variable reaches workflow steps, composite steps and scripts
  without threading an input through each. Inline retry per step is what
  shirabe does today and is what drifted; a shared action across repositories
  would couple koto and niwa to shirabe's refs. Dispatching a workflow already
  on `main` is the only way a scratch branch can run the proof before the
  change merges, and calling the real workflows proves the real steps. The
  static check makes the shared path the default for workflows added later,
  as a guard against drift rather than a security boundary.
upstream: docs/prds/PRD-ci-setup-resilience.md
decision_provenance: inline-resolved
---

# DESIGN: Retried tool downloads in koto, niwa and shirabe CI

## Status

Planned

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
attempt works; Decision 2 names one exception to the two limits. A failed attempt with a retry left emits a `::warning`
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
  60 seconds of pauses per download (Decision 2 names one exception), so a
  real outage still fails fast and a passing run is no slower than today.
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

### Decision 1: Shape of each repository's shared install path

Resolved inline.

The requirements want one shared install step per repository, a composite
action or a CI helper script called from one, that every covered download
runs through and that applies the retry, the warning, the final error and
the token. There are two kinds of download. Commands (`tsuku install`,
`curl`, `git clone`, `bash install.sh`) can be wrapped by a shell loop.
Actions used with `uses:` (setup-tsuku, taiki-e/install-action) can't. shirabe
already has setup-suites and setup-floor-koto, which the requirements name as
its shared path. koto and niwa have nothing yet. koto's
check-template-freshness.yml is a reusable workflow that runs in the caller's
checkout, so it can't reach files in koto's tree at the ref under test.

Key assumptions:

- Composite actions honor `continue-on-error` and `steps.<id>.outcome` on
  their own steps; shirabe's setup-suites relies on both today.
- Sourcing a script from the repository's own checkout works for every
  covered download except the reusable workflow.

#### Chosen: A retry helper plus a composite action per repository

Each repository gets one helper script, `retry-download.sh`, that wraps a
command download with the retry, pauses, warning, error and injection
switch. Run as a script it takes `--tool`, `--version`, `--` and the
command; sourced, it defines a `retry_download <tool> <version> <command...>`
function for CI scripts that need several commands in one attempt. It lives
in the composite action's directory: koto and niwa add
`.github/actions/ci-download/` (`action.yml` and `retry-download.sh`), and
shirabe adds it to `.github/actions/setup-suites/`, where setup-floor-koto
calls it too. The composite action holds the `uses:` downloads, each built as
a guarded pair of attempts (Decision 2), and sets `GITHUB_TOKEN` from
`github.token` on its own steps. Workflow steps and CI scripts that run a
command download call the helper by its path in the repository, so a step
with its own checks (niwa's Infisical version check, koto's floor-koto.sh)
keeps them and only the fetch moves under the helper.

koto's check-template-freshness.yml is the one exception. It can't reach the
helper, so it carries an inline copy of the helper's function with the same
attempt count, pauses and messages.

This covers both kinds of download with one behavior per repository, leaves
each workflow's surrounding checks where they are, and extends the shirabe
actions the requirements name. Keeping the helper inside the action
directory makes the action self-contained and gives every caller one path to
name, which the static check (Decision 5) keys on.

#### Alternatives Considered

- **Inline retry in each step, shirabe's pattern today.** Rejected: it's how
  messages drift and how five shirabe workflows ended up with no retry, and it
  gives no final error naming the download.
- **One action shared across repositories, in shirabe or in tsuku's
  setup-tsuku.** Rejected: the requirements rule out coupling koto and niwa to
  shirabe's refs, and rule out tsuku changes.
- **A composite action only, with every tool as an input.** Rejected: koto's
  per-version floor installs, shirabe's per-`TSUKU_HOME` pinned koto installs
  and niwa's version-checked Infisical install would each need a bespoke
  input. A helper they call in place is smaller.
- **Reimplementing the tsuku install in the helper with `curl` and a
  checksum, instead of wrapping setup-tsuku.** Rejected: it duplicates
  setup-tsuku's committed checksum logic and would drift from it.

### Decision 2: Attempt count, pauses and messages

Resolved inline.

The requirements allow two or three attempts, at least 5 seconds before each
retry, at most 60 seconds of pauses, no pause on the happy path, and fixed
text in the warning (`attempt <n> of <N> failed`) and the error
(`failed after <N> attempts`). shirabe's actions use two attempts and a
10-second pause. `tsuku install` has no retry for the GitHub API recipe
listing, while setup-tsuku already retries its `curl` three times inside and
taiki-e/install-action retries its own fetches.

Key assumptions:

- Transient failures (an expired redirect, a stalled request, a momentary
  rate limit) clear within seconds, as the December failures did on re-run.
- A `uses:` retry needs a step per attempt, so a third `uses:` attempt costs
  three more steps for little gain over the action's internal retry.

#### Chosen: Three attempts for command downloads, two for `uses:` downloads

Command downloads, through the helper, make up to 3 attempts, pausing 5
seconds before the second and 10 before the third: 15 seconds at most.
`uses:` downloads make 2 attempts with a 10-second pause. The messages, with
`<tool>` and `<version>` as the caller passes them (`latest` when nothing is
pinned):

- warning: `::warning title=download::<tool> <version>: attempt <n> of <N> failed; retrying in <s>s`
- error: `::error title=download::downloading <tool> <version> failed after <N> attempts`
- injected failure: `download: injected failure for <tool> <version> on attempt 1 of <N>`

The first attempt runs with no pause and prints nothing beyond the command's
own output. The helper exits with the last attempt's status.

Three attempts give the unretried API listing in `tsuku install` a real second
and third chance while staying far under the 60-second cap. Two attempts for
actions that already retry inside match shirabe's working pattern and keep
the composite action short. Fixed message text is what the acceptance runs
search for.

**The one exception: niwa's Infisical CLI install.** It makes 6 attempts with
pauses of 10, 50, 60, 60 and 120 seconds, 300 in all, because its step comes
before the long suites now, so a long wait costs minutes and saves a 50-minute
job.
Each attempt is stopped after 60 seconds, and killed 10 seconds later if it
ignores that, so the install takes at most 12 minutes. A failure that waiting
can't mend (a wrong checksum, a version that isn't there, a failed
verification) gets the usual three attempts, and any other failure counts as an
outage. No other download's attempts or pauses change.

#### Alternatives Considered

- **Two attempts everywhere, as shirabe does today.** Rejected: one shirabe
  workflow failed 44 times in a week despite setup-tsuku's internal retry, and
  `tsuku install` has no internal retry at all.
- **Three attempts everywhere.** Rejected: a third `uses:` attempt doubles the
  action's guard steps for actions that already retry their own fetch.
- **Exponential backoff up to the 60-second cap.** Rejected: longer waits
  only help long outages, which should fail fast and visibly.

### Decision 3: Injecting the first-attempt failure and reaching every download from one dispatch

Resolved inline.

The proof run is one hand-triggered `workflow_dispatch` per repository whose
log shows, for every covered download in the inventory, an injected failure,
a warning and a later success, with every job that holds a covered download
passing. niwa's covered downloads all sit in `test.yml`. koto's sit in
`validate.yml` and the reusable `check-template-freshness.yml`. shirabe's sit
in ten workflows, several of which run only on pull requests or on a
schedule.

Key assumptions:

- In a workflow reached through `workflow_call`, `github.event_name` is the
  caller's event, so a dispatch of the caller reads as `workflow_dispatch` in
  every callee.
- A workflow can gain a `workflow_call` trigger without changing how it runs
  on its existing events.
- In a callee, a workflow-level concurrency group built from
  `github.workflow` resolves to the caller's name, so every callee would share
  one group unless it names its own.
- GitHub dispatches only a workflow file that already exists on the default
  branch, running the version of it on the ref named. So the proof's entry
  point must be a workflow that is on `main` before the change lands; a new
  file can't be dispatched from a scratch branch.

#### Chosen: An environment switch the helper reads, and proof jobs in a workflow already on main

Each workflow with covered downloads declares a boolean input
`inject-download-failure`, default false, under `workflow_dispatch` (and under
`workflow_call` where a proof job calls it), and sets one workflow-level
environment variable:

```yaml
env:
  CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}
```

The helper fails attempt 1 without running the command when the variable is
`true`. Each `uses:` pair in the composite action starts with a guard step
that fails the same way, so the first `uses:` attempt is skipped and counted
as failed. On `pull_request` and `push` the expression is `false`, and so is a
dispatch with the input left off.

To reach everything in one run, each repository's proof dispatches a workflow
already on `main`, and that workflow calls the rest:

- **niwa** dispatches `test.yml`, which already has `workflow_dispatch` and
  holds every niwa covered download.
- **koto** dispatches `validate.yml`, which gains `workflow_dispatch` (it
  exists on `main` already) and one proof job, `template-freshness-proof`,
  that runs only when `inputs.inject-download-failure` is true and calls
  `./.github/workflows/check-template-freshness.yml` with
  `template-paths: plugins/koto-skills/skills/*/koto-templates/*.md` and the
  input. The aggregate `validate` job doesn't list it.
- **shirabe** dispatches `build-and-test.yml`, which already has
  `workflow_dispatch` (the release uses it with no inputs). It gains one proof
  job per other inventoried workflow, each running only when
  `inputs.inject-download-failure` is true and calling
  `./.github/workflows/<file>` with the input. A release dispatch leaves the
  input false, so it calls nothing.

The proof jobs pass no secrets: every callee's downloads use `github.token`,
and a callee that needs a secret for a later step gets that one secret by
name. Each proof job carries the `permissions` its callee declares, no more.
Three small edits make a callee safe to call:

- a concurrency group that starts with `github.workflow` uses the workflow's
  literal name instead, which leaves its own runs grouped exactly as before;
- a job holding a covered download that is gated on
  `github.event.pull_request` gains a `workflow_dispatch` arm, as niwa's macOS
  jobs already have;
- a step that must not run outside a pull request (shirabe's
  cancel-closed-pr step, which cancels runs) is gated on
  `github.event_name == 'pull_request'`.

An environment variable reaches workflow steps, composite action steps and CI
scripts alike without threading an input through each, and the event guard
means a pull request can't turn injection on. Calling the real workflows
proves the real steps, which a synthetic exercise of the helper wouldn't.

#### Alternatives Considered

- **A synthetic proof workflow that runs the helper with each inventory
  entry's arguments.** Rejected: the acceptance criteria name the real jobs
  and steps, which it never runs.
- **One dispatch per workflow.** Rejected: the proof is one hand-triggered
  run per repository.
- **A new dispatch-only proof workflow per repository.** Rejected: a file
  that isn't on `main` yet can't be dispatched, so the proof couldn't run
  from the scratch branch before the change merges.
- **A choice input (`first` or `all`) that can also fail every attempt.**
  Rejected as more than asked. The all-attempts case is shown by pointing one
  download at a version that doesn't exist, on the scratch branch.

### Decision 4: Installing cargo-audit and fetching the advisory database

Resolved inline.

koto's audit is the `audit` entry of `scripts/ci/static-checks.list`,
`cargo install cargo-audit --locked && cargo audit`, run by the static-checks
job on `pr` and `push`. It compiles cargo-audit from crates.io on every run,
then `cargo audit` clones the RustSec advisory database from GitHub, both
unretried. The requirements ask for a prebuilt binary whose checksum the
installer verifies against a published value, in the same job, on the same
events, with the same effect on the job's result, and a retried database
fetch. koto's tests and debug-suites jobs already install cargo-llvm-cov and
cargo-nextest through taiki-e/install-action pinned at v2.88.1 with
`fallback: none`.

Key assumptions:

- taiki-e/install-action at the pinned ref lists cargo-audit and verifies its
  download against a recorded SHA-256, failing on a mismatch, as it does for
  koto's other two cargo tools.
- `cargo audit` accepts `--db <path>` and `--no-fetch`, so the database can
  be fetched in a separate, retried command.

#### Chosen: install-action through koto's composite action, and a retried shallow clone of the database

The static-checks job gains a ci-download step that installs
`cargo-audit@<pinned version>` through taiki-e/install-action at the same
pinned ref, with `fallback: none` and the token set, as a guarded pair of
attempts. The list entry becomes `bash scripts/ci/audit.sh`, which passes
`retry_download rustsec-advisory-db main` a function that removes any partial
`"$db"`, runs `git clone --depth 1 https://github.com/rustsec/advisory-db.git "$db"`
into a fresh temporary directory, and fails the attempt unless `"$db/crates"`
exists and holds at least one advisory. Only then does the script run
`cargo audit --no-fetch --db "$db"`, so an empty or partial clone can't let
the audit pass on no data. The entry's events stay `pr,push`, and
`scripts/ci/run-suites_test.sh`'s pins table changes with it.

It reuses the pattern koto already trusts for two other cargo tools, removes
the compile, and separates the fetch from the audit, so a retry repeats only
the fetch and a real advisory finding fails once, as it does today.

#### Alternatives Considered

- **Retrying the whole `cargo audit`.** Rejected: a real advisory finding
  would be retried and then reported as a failed download.
- **Caching the advisory database with actions/cache.** Rejected: a cold
  cache still fetches unretried, and a warm one can go stale.
- **Moving the audit to a scheduled run.** Rejected by the requirements,
  since it would change what blocks a merge.
- **Downloading the cargo-audit release asset through the helper against a
  checksum the repository records.** Rejected: install-action already holds
  the checksum, and koto already uses it.

### Decision 5: What the static check enforces and where it runs

Resolved inline.

Each repository needs a check that runs on every pull request and fails,
naming the file and line, when a workflow or composite action holds a
`tsuku install` or a setup-tsuku use outside the shared path, or a
`tsuku install` with no `GITHUB_TOKEN` in its step, job or workflow
environment, with out-of-scope steps on an allowlist. shirabe's
`check-tsuku-install-token.sh` (bash, yq to JSON, a jq filter) does the token
half for workflow files only. niwa has no CI scripts yet, and koto runs its
static checks as list entries.

Key assumptions:

- The ubuntu-latest image provides mikefarah yq v4 and jq, which koto's CI
  already relies on. The check exits 2, failing the step, if either is
  missing, rather than passing.
- A `tsuku install` that runs through the helper names the helper on the
  same line.

#### Chosen: shirabe's check extended, and a copy of it in koto and niwa

The check reads every `.github/workflows/*.y*ml` and
`.github/actions/**/action.y*ml` and reports `<file>:<line>: <reason>` for:

- a `uses:` of `tsukumogami/tsuku/.github/actions/setup-tsuku` anywhere but
  the repository's shared action files;
- a `run:` line containing `tsuku install` that doesn't also contain
  `retry-download.sh` or `retry_download`, the shared action files included;
- a `run:` holding `tsuku install` with no non-empty `GITHUB_TOKEN` in its
  step env, its job env or the workflow env (a composite step needs it in its
  own env).

An allowlist in the script, of `<file> <job> <step>` triples, skips
out-of-scope steps. It's empty today, since neither koto's recipe step nor
niwa's functional suite steps hold a `tsuku install` in YAML. shirabe keeps
the script's name and its static-checks list entry, adding `.github/actions/**`
to the entry's paths. koto adds `scripts/ci/check-ci-downloads.sh` and its
test as a static-checks list entry on `pr` with paths `*`. niwa adds
`scripts/ci/check-ci-downloads.sh`, its test, and
`.github/workflows/check-ci-downloads.yml`, which runs on every pull request.

This extends the check shirabe already runs instead of adding a second one,
and keying on the helper's name keeps the rule simple to read and to grep.
Copying it into koto and niwa follows the no-coupling driver.

#### Alternatives Considered

- **A reusable workflow in shirabe that checks the caller's files.**
  Rejected: it couples koto and niwa to shirabe's refs.
- **Detecting retry by structure, a loop around the install.** Rejected: any
  loop would pass, which is the drift the shared path exists to stop.
- **Writing niwa's check as a Go test.** Rejected: the check is CI tooling,
  and a Go test would ride the product test suite.

### Decision 6: Order of the three pull requests

Resolved inline.

The three repositories' changes don't depend on each other: each carries its
own helper, action and check. niwa#556 tracks the whole effort, and the
requirements say niwa's pull request closes it.

Key assumptions:

- A pull request that says it closes an issue closes it when it merges, so
  the merge order decides when niwa#556 closes.

#### Chosen: niwa is built first and merged last

niwa's change is built and proven first, because it has one workflow and
shows the helper and the action pair working before they're copied into koto
and shirabe. Its pull request merges after koto's and shirabe's, so niwa#556
closes when all three have landed.

#### Alternatives Considered

- **Merge in build order, niwa first.** Rejected: niwa#556 would close while
  koto and shirabe still go red.
- **Build shirabe first, since it has the most failures.** Rejected: shirabe
  has the most callee edits, and proving the shape on one niwa workflow first
  is cheaper if it needs changing.

## Decision Outcome

Each repository gets one install path in two parts: a helper,
`retry-download.sh`, for any download a shell command makes, and a composite
action for the downloads that are actions. Both behave the same way. A command
download (but Decision 2's one exception) gets three attempts with 5- and
10-second pauses, or 10 and 50 seconds in niwa; an action download gets two
attempts with a 10-second pause, or 50 seconds in niwa. Each failed attempt with a retry
left warns with `attempt <n> of <N> failed`, the last failure raises
`downloading <tool> <version> failed after <N> attempts` and fails the step,
and a first attempt that works costs nothing extra. The composite action sets
the workflow's token on its own steps, and the steps that call the helper keep
the token in their environment, so every `tsuku install` runs authenticated.

The pieces meet in the injection switch. One workflow-level variable,
`CI_INJECT_DOWNLOAD_FAILURE`, is `true` only on a dispatch whose
`inject-download-failure` input is on; the helper and the action's guard steps
read it and fail attempt 1 on purpose. Because the variable reaches workflow
steps, composite steps and CI scripts alike, one dispatch reaches every
download. Each repository dispatches a workflow already on `main` (niwa's
`test.yml`, koto's `validate.yml`, shirabe's `build-and-test.yml`), whose
proof jobs, idle unless the input is on, call the inventory's other
workflows. koto's audit stops
compiling cargo-audit and installs the prebuilt, checksum-verified binary
through the same composite action, and its database fetch runs through the
helper, so the audit itself runs once, unretried, as today.

The static check closes the loop. It fails a pull request that adds a
setup-tsuku use outside the shared action or a `tsuku install` that doesn't go
through the helper, and it still requires the token. So the protection
reaches workflows added later without anyone having to remember it. The cost
is three copies of a small helper and a small check, kept in step by hand,
plus one inline copy of the helper's function in koto's reusable workflow.

## Solution Architecture

### Overview

In each repository, every covered download goes through one of two entry
points into the same behavior. A shell command download is passed to the
helper, `retry-download.sh`; an action download is a guarded pair of `uses:`
steps inside the repository's composite action. Both read
`CI_INJECT_DOWNLOAD_FAILURE`, which each workflow with covered downloads sets
from its `inject-download-failure` dispatch input. A static check, run on
every pull request, refuses a setup-tsuku use or a `tsuku install` that
bypasses them, or a `tsuku install` with no token.

### Components

**The helper, `retry-download.sh`** (koto and niwa:
`.github/actions/ci-download/retry-download.sh`; shirabe:
`.github/actions/setup-suites/retry-download.sh`). Bash, `set -euo pipefail`
safe when sourced.

- Executed: `retry-download.sh --tool <name> --version <version|latest> -- <command> [args...]`.
  Exit 0 when an attempt succeeds; otherwise the last attempt's exit status
  (never 0), after the `::error` line. Exit 64 on a usage error.
- Sourced: `retry_download <tool> <version> <command> [args...]`, the same
  behavior as a function, for scripts that need a shell function or several
  commands as one attempt (the caller passes a function name as the command).
- Constants: 3 attempts, pauses `5` then `10` seconds (`10` then `50` in
  niwa). Tests may
  shorten the pauses through `RETRY_DOWNLOAD_PAUSES` (a space-separated list);
  workflows never set it.
- In niwa only, the executed form takes `--pauses`, `--attempt-limit` and
  `--short-on`, which change that one call. They exist for Decision 2's
  exception, and niwa's test fails when another step uses them. An attempt
  stopped by `--attempt-limit` ends with GNU timeout's status, 124 or 137.
  With `--short-on` the command's error output goes to standard output, an
  attempt's output appears when the attempt ends, and the call can end after
  three attempts although its warnings count to more.
- Reads `CI_INJECT_DOWNLOAD_FAILURE`; only the exact value `true` injects.
- Escapes `%`, CR and LF in the tool and version before printing them in a
  workflow command, as GitHub's workflow-command encoding requires, so a
  caller-supplied version can't forge another command.
- Never echoes the command it runs, never runs `set -x`, and never prints an
  environment value: the only lines it adds are the three message forms.
- Has a test, `retry-download_test.sh`, in the repository's CI script
  directory (koto and niwa `scripts/ci/`, shirabe `scripts/`), which sources
  the helper from the action directory, stubs the command and checks attempt
  counts, pauses as passed to a stubbed `sleep`, the three message forms, exit
  status, the happy path's silence, injection, and that a command argument
  never appears in the helper's own output.

**The composite action.** koto and niwa: `.github/actions/ci-download/action.yml`.
shirabe: the existing `setup-suites` and `setup-floor-koto` actions.

- Each `uses:` download is five steps: a guard (`id: inject-<x>`,
  `continue-on-error: true`) that exits 1 after printing the injected-failure
  line when the switch is on; attempt 1 (`id: <x>-1`, `continue-on-error`,
  run only if the guard succeeded); a pause step (only if the guard or
  attempt 1 failed) that prints the warning and sleeps 10 seconds; attempt 2
  (`id: <x>-2`, `continue-on-error`, same condition); and a closing step (only
  if attempt 2 failed) that prints the `::error` line and exits 1.
- koto's and niwa's action inputs: `setup-tsuku` (`'true'` to install tsuku
  through `tsukumogami/tsuku/.github/actions/setup-tsuku@2e84519be265180b1fb32493e31915cdfcae73fc`,
  tsuku 0.15.6), and in koto only `cargo-tools` (a comma-separated
  install-action `tool` value, installed with `fallback: none`). Inputs reach
  shell steps through `env:`, never as `${{ }}` inside a script.
- Steps that call `tsuku install` or install-action set
  `GITHUB_TOKEN: ${{ github.token }}` in their own `env`.
  A koto job that gains the token and has no `permissions` block
  (static-checks, release-suites) declares `permissions: contents: read`.
- shirabe's setup-suites changes its existing pairs to this five-step shape,
  replaces its inline `if ! ...; then sleep 10; ...; fi` blocks with helper
  calls, and gains one input, `tools`: newline-separated `tsuku install`
  targets (for example `tsukumogami/niwa`), each installed through the helper
  after koto. setup-floor-koto does the same with its own tsuku pair and its
  floor install.

**The proof jobs.** koto: one job in `validate.yml`,
`template-freshness-proof`. shirabe: one job per other inventoried workflow in
`build-and-test.yml`, named `proof-<file stem>`. Each runs only when
`inputs.inject-download-failure` is true, calls
`uses: ./.github/workflows/<file>` with
`with: inject-download-failure: ${{ inputs.inject-download-failure }}`,
passes no secrets beyond any one a callee names, and declares the callee's
own `permissions`. The called workflows gain a `workflow_call` trigger
holding the same input.

**The static check.** shirabe: `scripts/check-tsuku-install-token.sh` and its
test, extended. koto and niwa: `scripts/ci/check-ci-downloads.sh` and
`scripts/ci/check-ci-downloads_test.sh`, copies with the shared action path
changed. niwa also adds `.github/workflows/check-ci-downloads.yml`. Exit 0
clean, 1 on findings, 2 when yq or jq is missing or a file can't be parsed.
It matches `tsuku` and `install` separated by any whitespace, after removing
comment lines. It is a guard against drift by contributors working in good
faith, not a security boundary: an install spelled through a variable, a
same-line trailing comment naming the helper, or an edit to the check itself
gets past it, and a reviewer is the control for those.

### Key Interfaces

- **Helper command line:** `retry-download.sh --tool <name> --version <version|latest> -- <command...>`.
- **Helper function:** `retry_download <tool> <version> <command...>`.
- **Injection switch:** `CI_INJECT_DOWNLOAD_FAILURE=true|false`, set at
  workflow level as shown in Decision 3.
- **Workflow input:** `inject-download-failure`, boolean, default false, under
  `workflow_dispatch` and, for workflows a proof job calls,
  `workflow_call`.
- **Messages:** the three lines in Decision 2, with `title=download`.
- **Static check finding:** `<file>:<line>: <reason>` on stdout, one per
  finding.

### Inventories

The acceptance criteria check against these lists. Each entry is a covered
download, by file, job and step; the last column says how it runs after the
change. "Helper" means a call of `retry-download.sh` or `retry_download`;
"action pair" means a guarded `uses:` pair in the composite action.

**niwa** (proof: dispatch `test.yml` with the input on)

| File | Job | Step | Download | After |
|------|-----|------|----------|-------|
| `.github/workflows/test.yml` | test | Install tsuku | setup-tsuku 0.15.6 | ci-download action pair |
| `.github/workflows/test.yml` | test | Install Infisical CLI | `tsuku install infisical@0.43.132` | helper with Decision 2's exception, before the suites; a later step adds it to PATH |
| `.github/workflows/test.yml` | test | Verify recipe installs via tsuku | `tsuku install tsukumogami/niwa:niwa --force` (latest) | helper, token added (niwa#556) |

**koto** (proof: dispatch `validate.yml` with the input on; its
`template-freshness-proof` job calls `check-template-freshness.yml`)

| File | Job | Step | Download | After |
|------|-----|------|----------|-------|
| `.github/workflows/validate.yml` | tests | install-action step | cargo-llvm-cov 0.9.1, cargo-nextest 0.9.150 | ci-download action pair, token set |
| `.github/workflows/validate.yml` | static-checks | Install tsuku | setup-tsuku, moved from d45bd52 (0.15.2) to 2e84519 (0.15.6) | ci-download action pair |
| `.github/workflows/validate.yml` | static-checks | new: Install cargo-audit | cargo-audit, prebuilt | ci-download action pair, token set |
| `.github/workflows/validate.yml` | static-checks | Run the static checks (`audit` entry) | RustSec advisory database clone | helper in `scripts/ci/audit.sh` |
| `.github/workflows/validate.yml` | debug-suites | install-action step | cargo-nextest 0.9.150 | ci-download action pair, token set |
| `.github/workflows/validate.yml` | debug-suites | Fetch and verify the v0.23.0 binary | koto v0.23.0 | helper in `scripts/ci/floor-koto.sh` |
| `.github/workflows/validate.yml` | release-suites | Install koto v0.12.2, v0.14.1 and v0.38.0 | koto v0.12.2, v0.14.1, v0.38.0 (three entries) | helper in `scripts/ci/floor-koto.sh` |
| `.github/workflows/check-template-freshness.yml` | check-freshness | Install koto | koto at `inputs.koto-version` (default `latest`) | inline copy of the helper function, token set |

In `floor-koto.sh install`, one attempt is the whole fetch-verify-install
unit for a version (the installer fetch, its SHA-256 check and its run, or the
asset fetch and its check), passed to `retry_download` as a function, so the
tool is `koto` and the version is the one being installed. `validate.yml`
gains a `workflow_dispatch` trigger with the input, the workflow-level switch
and the `template-freshness-proof` job; its `validate` aggregate job isn't
edited.
`check-template-freshness.yml` gains the input under `workflow_call`; callers
that pass nothing get `false`.

Not in koto's inventory: the `tsuku-distributed-install` entry (the recipe
step, owned elsewhere), `claude-code-conventions.yml`'s npm fetch (not
GitHub), and release workflows.

**shirabe** (proof: dispatch `build-and-test.yml` with the input on; its
proof jobs call the other nine workflows below)

| File | Job | Step | Download | After |
|------|-----|------|----------|-------|
| `check-skill-gate.yml` | test-check-skill | Install tsuku; Install koto | setup-tsuku, newest koto | setup-suites `koto: true` |
| `check-skill-gate.yml` | skill-gate-suites | Install tsuku; Install koto | setup-tsuku, newest koto | setup-suites `koto: true` |
| `check-skill-gate.yml` | skill-gate | Install tsuku; Install koto | setup-tsuku, newest koto | setup-suites `koto: true` |
| `check-koto-open.yml` | test-koto-open | Install tsuku (Linux); Install project tools (Linux) | setup-tsuku, newest koto | setup-suites `koto: true` |
| `check-preflight-scripts.yml` | test-preflight-scripts | Install tsuku; Install koto; Install niwa | setup-tsuku, newest koto, niwa (latest) | setup-suites `koto: true`, `tools: tsukumogami/niwa` |
| `check-skill-session.yml` | test-skill-session | Install tsuku (Linux); Install project tools (Linux) | setup-tsuku, newest koto | setup-suites `koto: true` |
| `run-evals.yml` | run-evals | Install tsuku; Install koto | setup-tsuku, newest koto | setup-suites `koto: true` |
| `build-and-test.yml` | build-and-test | Set up the tools, the toolchain and the newest koto | setup-tsuku, newest koto, yq | setup-suites (pairs reshaped) |
| `build-and-test.yml` | build-and-test-hosted | Set up the tools, the toolchain and the newest koto | setup-tsuku, newest koto | setup-suites (pairs reshaped) |
| `build-and-test.yml` | build-and-test-hosted | Install niwa | niwa (latest) | helper |
| `build-and-test.yml` | build-and-test-hosted | Install the pinned koto releases | koto at each pinned version | helper, one call per version |
| `build-and-test.yml` | build-and-test-hosted | Download koto at the repository floor | koto at the floor release | helper |
| `build-and-test.yml` | build-and-test-hosted | Install the latest released shirabe (best effort) | shirabe (latest) | helper, `continue-on-error` kept |
| `macos-floor.yml` | suites | Install pinned mikefarah yq | yq v4.47.1 | setup-suites `yq: true` |
| `macos-floor.yml` | floor | Set up the suite's tools; Install niwa | setup-tsuku, newest koto, niwa (latest) | setup-suites, `tools: tsukumogami/niwa` |
| `macos-floor.yml` | folded | Set up the folded suites' tools | setup-tsuku, newest koto | setup-suites |
| `cancel-closed-pr-macos-runs.yml` | cancel | Install pinned mikefarah yq | yq v4.47.1 | setup-suites `yq: true` |
| `ci-static.yml` | static-checks | Set up jq and the pinned yq | yq v4.47.1 | setup-suites (yq through the helper) |
| `check-koto-entry-floor.yml` | entry-floor | Set up jq, the toolchain and shirabe | setup-suites inputs in use | setup-suites (pairs reshaped) |
| `check-koto-entry-floor.yml` | entry-floor | Install koto at the floor | setup-tsuku, koto at the floor | setup-floor-koto (reshaped) |

All shirabe paths are under `.github/workflows/`. In `cancel-closed-pr-macos-runs.yml`
the cancel step gains `if: github.event_name == 'pull_request'`, so the proof
run installs yq and cancels nothing; the proof run's log is where that shows
(the step reads as skipped). shirabe's jq installs through apt or Homebrew
stay as they are: they don't fetch from GitHub.

### Data Flow

On a pull request or push, `CI_INJECT_DOWNLOAD_FAILURE` is `false`. Each
covered download makes its first attempt at once; if it works, the step goes
on exactly as today. If it fails, the helper or the action's pause step
prints the warning, waits, and tries again; a later success lets the step
pass, and a final failure prints the `::error` line and fails the step on
that download, before any test runs.

On the proof dispatch, the input sets the switch to `true` in the dispatched
workflow and, through each proof job's `with:`, in every workflow it calls.
Every helper call and every action guard fails attempt 1 with the injected
line and the warning, waits, and succeeds on attempt 2. The run's log then
holds, per inventory entry, the injected line, `attempt 1 of`, and the later
success.

The static check reads only the repository's YAML files and writes findings
to stdout; it holds no state.

## Implementation Approach

The three repositories change independently, one pull request each. Within a
repository the steps run in the order listed, and the order is what keeps each
commit's CI green: the helper and action land before anything calls them, the
workflows move onto them next, and the static check lands last, once nothing
it would flag is left.

### Phase 1: niwa

The smallest repository goes first, so the helper and the action pair are
proven on one workflow before they're copied.

1. `.github/actions/ci-download/action.yml` (the `setup-tsuku` input) and
   `.github/actions/ci-download/retry-download.sh`, with
   `scripts/ci/retry-download_test.sh`.
2. `.github/workflows/test.yml`: the input under its existing
   `workflow_dispatch`, the workflow-level switch, setup-tsuku replaced by the
   ci-download action, the Infisical install and the recipe install through
   the helper, `GITHUB_TOKEN` on the recipe step.
3. `scripts/ci/check-ci-downloads.sh`, `scripts/ci/check-ci-downloads_test.sh`
   and `.github/workflows/check-ci-downloads.yml`.
4. On a scratch branch: the proof dispatch of `test.yml`, and an
   all-attempts-fail dispatch with one download pointed at a version that
   doesn't exist.

### Phase 2: koto

1. `.github/actions/ci-download/` (the `setup-tsuku` and `cargo-tools`
   inputs) and its helper, with `scripts/ci/retry-download_test.sh`.
2. `scripts/ci/floor-koto.sh` through `retry_download`, and
   `scripts/ci/audit.sh`.
3. `.github/workflows/validate.yml`: the `workflow_dispatch` trigger, the
   input and the switch; install-action steps and setup-tsuku (moved to
   2e84519) through the action; the new cargo-audit step;
   `permissions: contents: read` on static-checks and release-suites; and
   with it the `audit` entry in `scripts/ci/static-checks.list` and the pins
   in `scripts/ci/run-suites_test.sh`.
4. `.github/workflows/check-template-freshness.yml`: the inline helper
   function, the token, the `workflow_call` input; then the
   `template-freshness-proof` job in `validate.yml`.
5. `scripts/ci/check-ci-downloads.sh` and its test, as a static-checks list
   entry, with its pin.
6. On a scratch branch: the proof dispatch of `validate.yml` and the
   all-attempts-fail dispatch.

### Phase 3: shirabe

1. `.github/actions/setup-suites/retry-download.sh` and its test under
   `scripts/`; setup-suites and setup-floor-koto reshaped to the five-step
   pairs and helper calls; the `tools` input.
2. The five direct-call workflows moved to setup-suites;
   `build-and-test.yml`'s inline installs, `macos-floor.yml`'s yq and niwa
   installs, and `cancel-closed-pr-macos-runs.yml`'s yq moved to the shared
   path.
3. The input and the switch on all ten workflows, and on the nine that
   `build-and-test.yml` calls, the `workflow_call` trigger, the concurrency
   literal, dispatch arms and the pull-request-only gate where they apply;
   then the proof jobs in `build-and-test.yml`.
4. `scripts/check-tsuku-install-token.sh` and its test extended; the list
   entry's paths widened.
5. On a scratch branch: the proof dispatch of `build-and-test.yml` and the
   all-attempts-fail dispatch.

Each pull request references tsukumogami/niwa#556. niwa's closes it, and
because closing is the last step of the effort, niwa's pull request merges
after the other two even though its work is done first.

## Security Considerations

**Downloaded executables stay verified.** The design retries downloads of
executables (tsuku, older koto releases, yq, cargo-audit, niwa, Infisical,
shirabe) and a clone of the RustSec advisory database. Each attempt is the
whole fetch-and-verify unit: setup-tsuku's committed checksum,
install-action's recorded SHA-256, floor-koto's recorded SHA-256 for the
installer and the asset, setup-suites' yq SHA-256. A mismatch fails the
attempt and, if it persists, the step. No retry path skips a check.

**Printed values can't forge workflow commands.** The helper prints the tool
and version inside `::warning` and `::error` lines. In koto's
check-template-freshness.yml the version comes from a consuming repository's
`koto-version` input, and a value holding a newline or `%` could otherwise
emit a second workflow command. The helper and its inline copy escape `%`, CR
and LF in those values, as GitHub's workflow-command encoding requires, and
every such value reaches shell through `env:`, never through `${{ }}` inside a
script body.

**The token reaches more steps, read-only.** niwa's recipe-install step,
koto's install-action, setup-tsuku and audit paths, and the composite actions'
install steps now hold `GITHUB_TOKEN`, so the commands they run (tsuku,
install-action, cargo-audit, git) can see it. niwa's test.yml already limits
the token to `contents: read`, as do koto's tests and debug-suites jobs. koto's
static-checks and release-suites jobs set no `permissions` and would inherit
the repository default, so each declares `permissions: contents: read`. Pull
requests from forks get a read-only token regardless. The helper never runs
`set -x` or prints environment values, and GitHub masks the token in logs.

**Injection can't be turned on from a pull request.** The switch is `true`
only on `workflow_dispatch`, which needs write access to trigger. A pull
request that edits the expression changes only its own run's first attempts
and gains nothing.

**The proof jobs hold only their callee's permissions.** Each proof job
declares the `permissions` its callee does, so the one with
`actions: write` is the job that calls cancel-closed-pr-macos-runs. Proof jobs
run only on a dispatch with the input on, which needs write access, and the
cancel step is gated to `pull_request` events, so a proof run cancels nothing;
the proof run's log shows the step skipped. No proof job passes
`secrets: inherit`: the downloads use `github.token`, and a callee that needs
a secret for a later step is handed that one secret by name.

**The trust root for cargo-audit moves.** koto stops building cargo-audit
from crates.io source and installs the release binary checked against the
SHA-256 in taiki-e/install-action's manifest. The action is pinned by commit
SHA (68a389c, tagged v2.88.1), not by the mutable tag, so neither the action's
code nor its manifest can change under koto without an edit to the pin. koto
already trusts that pin, without a token, for cargo-llvm-cov and
cargo-nextest; what's new is that install-action now holds the read-only
token, which a compromised pinned commit could read. koto's setup-tsuku pin
moves from d45bd52 to 2e84519, a commit niwa and shirabe already use, still
pinned by SHA. The advisory database clone stays unpinned, as `cargo audit`'s
own fetch was, and `audit.sh` fails the attempt on an empty or partial clone
before the audit runs, so the audit can't pass on missing data.

**The static check is a drift guard, not a boundary.** It catches a
contributor who adds a bare install by habit. It doesn't stop a pull request
that spells the install through a variable, hides the helper's name in a
same-line comment, or edits the check, and it doesn't look at `gh` or `curl`
downloads at all. Review is the control for those, as for any CI edit.

**Residual risk.** A compromised install-action commit at the pinned SHA
would deliver a bad cargo-audit binary and could read a read-only token: the
binary exposure koto already accepts for two other tools, plus a token whose
reach is `contents: read` on a public repository. Neither widens enough to
escalate.

## Consequences

### Positive

- A transient download failure costs 5 to 15 seconds instead of a red run,
  in every covered download of all three repositories.
- A download that really is broken fails on its own step with a line naming
  the tool and version, so nobody mistakes it for a test failure.
- Every `tsuku install` runs with the token, including niwa#556's recipe
  step, so the anonymous rate limit stops deciding runs.
- koto's audit stops compiling cargo-audit, which removes a crates.io fetch
  and minutes of build from every static-checks run.
- The static check makes the protection the default for workflows added
  later.

### Negative

- Three copies of the helper and the check, plus an inline copy of the
  helper's function in koto's reusable workflow, can drift apart.
- Nine shirabe workflows gain a `workflow_call` trigger used only by the
  proof run, and a few gain a concurrency literal or a dispatch arm;
  `build-and-test.yml` and koto's `validate.yml` gain proof jobs that sit
  idle on every other run.
- The shirabe proof run is expensive: it runs every called workflow,
  macOS legs included.
- Retrying a 404 delays the failure of a bad pin by up to 15 seconds.
- The cargo-audit version becomes a pin someone has to bump.
- The static check can be got past on purpose, as Security Considerations
  says.

### Mitigations

- Each copy of the helper has its own test pinning the attempt count, pauses
  and message text, so a drift in behavior fails that repository's CI; the
  inline copy in check-template-freshness.yml carries a comment naming the
  helper it mirrors.
- The callee edits keep each workflow's own runs unchanged: the concurrency
  literal equals the old `github.workflow` value, the input defaults to
  false, and a proof job whose input is false is skipped.
- The proof run is triggered by hand, once per change to the install path,
  not on any schedule.
- The `::error` line names the version, so a bad pin is found from the first
  failed run.
- The static check strips comment lines and matches `tsuku` and `install`
  across any whitespace, which leaves the deliberate cases to review.
