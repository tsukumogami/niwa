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

#### Chosen: An environment switch the helper reads, and a dispatch-only proof workflow that calls the rest

Each workflow with covered downloads declares a boolean input
`inject-download-failure`, default false, under `workflow_dispatch` (and under
`workflow_call` where a proof workflow calls it), and sets one workflow-level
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

To reach everything in one run, niwa dispatches `test.yml` directly. koto and
shirabe each add `.github/workflows/ci-download-proof.yml`, triggered only by
`workflow_dispatch` with the same input. Its jobs call every workflow in that
repository's inventory with `uses: ./.github/workflows/<file>`, passing
`inject-download-failure: ${{ inputs.inject-download-failure }}` and
`secrets: inherit`, under a `permissions` block holding the union of what the
callees ask for. Three small edits make a callee safe to call:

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
attempts. The list entry becomes `bash scripts/ci/audit.sh`, which runs
`retry_download rustsec-advisory-db main git clone --depth 1 https://github.com/rustsec/advisory-db.git "$db"`
into a fresh temporary directory and then
`cargo audit --no-fetch --db "$db"`. The entry's events stay `pr,push`, and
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

## Decision Outcome

Each repository gets one install path in two parts: a helper,
`retry-download.sh`, for any download a shell command makes, and a composite
action for the downloads that are actions. Both behave the same way. A command
download gets three attempts with 5- and 10-second pauses; an action download
gets two attempts with a 10-second pause. Each failed attempt with a retry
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
download. niwa dispatches its one workflow; koto and shirabe dispatch a proof
workflow that calls each workflow in the inventory. koto's audit stops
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

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
