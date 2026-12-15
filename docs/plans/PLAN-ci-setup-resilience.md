---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Hard Constraint. The change lands in three repositories (tsukumogami/niwa,
  tsukumogami/koto and tsukumogami/shirabe), and a pull request can't span
  repositories, so the work lands as one pull request per repository.
tracking_level: none
upstream: docs/designs/DESIGN-ci-setup-resilience.md
milestone: "Retried tool downloads in koto, niwa and shirabe CI"
issue_count: 3
---

# PLAN: Retried tool downloads in koto, niwa and shirabe CI

## Status

Active

## Scope Summary

This plan builds the design for retried tool downloads in CI: koto, niwa and
shirabe each get one install path that retries a failed download, names the
download when it gives up, carries the workflow's token, and can be made to
fail once on purpose from a dispatch. A static check in each repository keeps
new workflows on that path. It closes tsukumogami/niwa#556.

## Decomposition Strategy

**Horizontal, one outline per repository.** The three repositories don't
depend on each other: each carries its own copy of the helper, its own shared
action, its own workflow conversions, its own proof entry point and its own
static check. One cohesive change per repository is the natural cut, and each
lands value alone: that repository's runs stop going red when a download
fails once.

niwa is built first, since it has one workflow and proves the helper and the
action pair before they're copied. Its pull request merges last, behind the
`niwa-merges-last` gate, so niwa#556 closes only when all three have landed.
The work is coordinated one repository at a time, niwa first, then koto, then
shirabe.

## Issue Outlines

### Issue 1: ci(niwa): retry tool downloads and prove it with an injected failure

**Repo**: tsukumogami/niwa

**Group**: default

**Goal**: Route every tool download in niwa's CI through one retrying install path (a `retry-download.sh` helper plus a `ci-download` composite action), give the recipe-install step the workflow token, add a static check that refuses bypasses, and prove the retry with an injected-failure dispatch of `test.yml`.

**Acceptance Criteria**:

**Helper**:

- [ ] `.github/actions/ci-download/retry-download.sh` exists, is Bash, and is safe to source under `set -euo pipefail`.
- [ ] Executed as `retry-download.sh --tool <name> --version <version|latest> -- <command> [args...]`, it exits 0 on the first successful attempt, otherwise exits with the last attempt's non-zero status after printing the `::error` line; a usage error (missing `--tool`, `--version`, `--` or command) exits 64.
- [ ] Sourced, it defines `retry_download <tool> <version> <command> [args...]` with the same behavior, where the command may be a shell function name.
- [ ] It makes at most 3 attempts, sleeping exactly 5 then 10 seconds between them; `RETRY_DOWNLOAD_PAUSES` (space-separated) overrides the pauses for tests only, and no workflow sets it.
- [ ] Each failed attempt with a retry left prints exactly `::warning title=download::<tool> <version>: attempt <n> of <N> failed; retrying in <s>s` with `<N>` = 3 and `<s>` = the pause about to be taken; the final failure prints exactly `::error title=download::downloading <tool> <version> failed after <N> attempts` with `failed after 3 attempts`.
- [ ] When `CI_INJECT_DOWNLOAD_FAILURE` is exactly `true`, attempt 1 does not run the command, prints the injected-failure line with `on attempt 1 of 3`, then the attempt-1 warning, pauses 5 s and runs attempt 2. Any other value (`false`, `TRUE`, `1`, empty, unset) injects nothing.
- [ ] Tool and version are escaped (`%` to `%25`, CR to `%0D`, LF to `%0A`) before being printed in a workflow command, so a version containing a newline can't emit a second `::` command.
- [ ] The helper never echoes the command or its arguments, never runs `set -x`, and never prints an environment value: the only lines it adds to output are the three message forms.

**Helper test**:

- [ ] `scripts/ci/retry-download_test.sh` sources the helper from `.github/actions/ci-download/`, stubs the command and `sleep`, and asserts: attempt counts for success-on-1, success-on-2, success-on-3 and fail-all; the pauses passed to the stubbed `sleep` (`5` then `10`, none on success-on-1); the exact warning, error and injected-failure text; exit status (0, the last attempt's status, 64 for usage); silence on the happy path; injection only for the exact value `true`; escaping of `%`, CR and LF; and that a distinctive command argument never appears in the helper's own output.
- [ ] The test runs in CI on every pull request that touches `.github/actions/ci-download/**` or `scripts/ci/**` (for example from `.github/workflows/check-ci-downloads.yml`), and fails if any assertion fails.

**Composite action**:

- [ ] `.github/actions/ci-download/action.yml` has a `setup-tsuku` input; when it is `'true'` the action installs tsuku through `tsukumogami/tsuku/.github/actions/setup-tsuku@2e84519be265180b1fb32493e31915cdfcae73fc` (tsuku 0.15.6, same pin as today).
- [ ] That install is the five-step guarded pair: a guard step (`id: inject-<x>`, `continue-on-error: true`) that prints the injected-failure line with `on attempt 1 of 2` and exits 1 when `CI_INJECT_DOWNLOAD_FAILURE` is `true`; attempt 1 (`id: <x>-1`, `continue-on-error: true`, runs only if the guard succeeded); a pause step (runs only if the guard or attempt 1 failed) that prints the warning with `attempt 1 of 2 failed; retrying in 10s` and sleeps 10; attempt 2 (`id: <x>-2`, `continue-on-error: true`, same condition); and a closing step (runs only if attempt 2 failed) that prints `::error title=download::downloading tsuku 0.15.6 failed after 2 attempts` and exits 1.
- [ ] Steps in the action that install tools set `GITHUB_TOKEN: ${{ github.token }}` in their own `env`, and inputs reach shell steps only through `env:`, never as `${{ }}` inside a `run:` body.

**test.yml**:

- [ ] `.github/workflows/test.yml` declares a boolean input `inject-download-failure` (default `false`) under its existing `workflow_dispatch` trigger, and a workflow-level `env:` with exactly `CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}`. The release's input-less dispatch therefore runs with the switch `false`.
- [ ] The "Install tsuku" step uses `./.github/actions/ci-download` with `setup-tsuku: 'true'` (keeping its `if: matrix.os == 'ubuntu-latest'`), and no direct `uses:` of setup-tsuku remains in any workflow.
- [ ] The "Install Infisical CLI" step runs `tsuku install "infisical@${INFISICAL_CLI_VERSION}"` through the helper (tool `infisical`, version `${INFISICAL_CLI_VERSION}` read from `env:`), keeps its existing `GITHUB_TOKEN`, and keeps its version check outside the retried command.
- [ ] The "Verify recipe installs via tsuku" step runs `tsuku install tsukumogami/niwa:niwa --force` through the helper (tool `tsukumogami/niwa:niwa`, version `latest`) and gains `GITHUB_TOKEN: ${{ github.token }}` in its step `env` (closes niwa#556).
- [ ] The macOS jobs, the functional-suite steps, the checkout `persist-credentials: false` and the workflow's `permissions: contents: read` are unchanged.

**Static check**:

- [ ] `scripts/ci/check-ci-downloads.sh` reads every `.github/workflows/*.y*ml` and `.github/actions/**/action.y*ml` (using yq v4 and jq), strips comment lines, matches `tsuku` and `install` separated by any whitespace, and prints one `<file>:<line>: <reason>` line per finding for: a `uses:` of `tsukumogami/tsuku/.github/actions/setup-tsuku` outside `.github/actions/ci-download/action.yml`; a `run:` line containing `tsuku install` that doesn't also contain `retry-download.sh` or `retry_download` (the action file included); and a `run:` holding `tsuku install` with no non-empty `GITHUB_TOKEN` in its step, job or workflow env (a composite step needs it in its own env).
- [ ] It exits 0 when clean, 1 on findings, and 2 when yq or jq is missing or a file can't be parsed (never 0 in those cases). It has an in-script allowlist of `<file> <job> <step>` triples, empty today.
- [ ] `scripts/ci/check-ci-downloads_test.sh` builds fixture trees and asserts: a clean tree exits 0; a bare `tsuku install` step in a workflow, a bare setup-tsuku use in a workflow, and a `tsuku install` without `GITHUB_TOKEN` inside a composite action each exit 1 with the right file and line; an allowlisted triple is skipped; and missing yq or jq exits 2.
- [ ] `.github/workflows/check-ci-downloads.yml` runs the check and its test (and the helper test) on every pull request, with `permissions: contents: read`, and the check passes on the final branch.

**Proof runs (on a scratch branch, recorded in the PR description)**:

- [ ] One hand-triggered `workflow_dispatch` of `test.yml` with `inject-download-failure: true`, not re-run, finishes with every job that holds a covered download passing, and its log shows, for each of the three inventory entries (Install tsuku, Install Infisical CLI, Verify recipe installs via tsuku), the injected-failure line, a `::warning` containing `attempt 1 of`, and a later successful attempt, with at least 5 seconds between the injected failure and the retry in the log timestamps.
- [ ] One `workflow_dispatch` in which one download is pointed at a version that doesn't exist (for example the Infisical version) fails on that setup step, not a test step, showing no more than three attempts, pauses totalling at most 15 seconds, a non-zero exit, and `::error title=download::downloading <tool> <bad version> failed after 3 attempts`.
- [ ] The PR's own `pull_request` run logs no injected-failure line and, where every download succeeds first time, no retry line.
- [ ] The scratch-branch changes used for the all-attempts-fail run are not part of the merged diff.

**Scope and PR**:

- [ ] The diff touches only `.github/` (workflows and `.github/actions/ci-download/`) and `scripts/ci/` (the two scripts and two tests): no Go source, no product test, no functional-test feature, no user-facing installer.
- [ ] The PR references and closes tsukumogami/niwa#556, and is held from merging until koto's and shirabe's pull requests for the same effort have merged.

**Dependencies**: None

**Type**: code
**Complexity**: testable
**Files**: `.github/actions/ci-download/`, `.github/workflows/test.yml`, `.github/workflows/check-ci-downloads.yml`, `scripts/ci/`

### Issue 2: ci(koto): retry tool downloads, install a prebuilt cargo-audit, prove it with an injected failure

**Repo**: tsukumogami/koto

**Group**: default

**Goal**: Route every covered download in koto's CI through one retrying install path (a `retry-download.sh` helper plus a `ci-download` composite action), install a prebuilt cargo-audit, add a static check that refuses bypasses, and prove the retries with a single injected-failure dispatch of `validate.yml`.

**Acceptance Criteria**:

**Helper: `.github/actions/ci-download/retry-download.sh`**:

- [ ] `.github/actions/ci-download/retry-download.sh` exists, is Bash, and is safe under `set -euo pipefail` when sourced.
- [ ] Executed as `retry-download.sh --tool <name> --version <version|latest> -- <command> [args...]` it exits 0 when an attempt succeeds, otherwise exits with the last attempt's non-zero status after printing the `::error` line; a usage error exits 64.
- [ ] Sourced, it defines `retry_download <tool> <version> <command> [args...]` with the same behavior, accepting a shell function name as the command so several commands run as one attempt.
- [ ] It makes at most 3 attempts, pausing 5 seconds before attempt 2 and 10 seconds before attempt 3 (15 seconds total); the first attempt runs with no pause. Tests may override pauses with `RETRY_DOWNLOAD_PAUSES` (space-separated); no workflow sets it.
- [ ] A failed attempt with a retry left prints exactly `::warning title=download::<tool> <version>: attempt <n> of 3 failed; retrying in <s>s`.
- [ ] The final failure prints exactly `::error title=download::downloading <tool> <version> failed after 3 attempts`.
- [ ] When `CI_INJECT_DOWNLOAD_FAILURE` is exactly `true`, attempt 1 does not run the command and prints `download: injected failure for <tool> <version> on attempt 1 of 3`, then the normal warning and pause follow. Any other value (unset, `false`, `TRUE`, `1`) injects nothing.
- [ ] `%`, CR and LF in the tool and version are escaped (`%25`, `%0D`, `%0A`) before they appear in a workflow command, so a caller-supplied version cannot forge a second command.
- [ ] The helper never echoes the command or its arguments, never runs `set -x`, and never prints an environment value: the only lines it adds are the three message forms above. On a first-attempt success it adds no line at all.
- [ ] `scripts/ci/retry-download_test.sh` sources the helper from `.github/actions/ci-download/`, stubs the command and `sleep`, and asserts: attempt counts; pauses passed to `sleep` are `5` then `10`; all three message forms verbatim; exit status (0 on success, the last attempt's status on failure, 64 on usage error); silence on the happy path; injection only on the exact value `true`; escaping of `%`, CR and LF; and that a distinctive command argument never appears in the helper's own output.

**Composite action: `.github/actions/ci-download/action.yml`**:

- [ ] Inputs: `setup-tsuku` (`'true'` installs tsuku through `tsukumogami/tsuku/.github/actions/setup-tsuku@2e84519be265180b1fb32493e31915cdfcae73fc`, tsuku 0.15.6) and `cargo-tools` (a comma-separated install-action `tool` value, installed through `taiki-e/install-action@68a389c788b2cd04016ce8c80ee23b80d2ab3d68` with `fallback: none`).
- [ ] Each `uses:` download is the five-step guarded pair: a guard step (`id: inject-<x>`, `continue-on-error: true`) that prints the injected-failure line with `of 2` and exits 1 when the switch is `true`; attempt 1 (`id: <x>-1`, `continue-on-error: true`, runs only if the guard succeeded); a pause step (runs only if the guard or attempt 1 failed) that prints `::warning title=download::<tool> <version>: attempt 1 of 2 failed; retrying in 10s` and sleeps 10 seconds; attempt 2 (`id: <x>-2`, `continue-on-error: true`, same condition); and a closing step (runs only if attempt 2 failed) that prints `::error title=download::downloading <tool> <version> failed after 2 attempts` and exits 1.
- [ ] Every action step that runs setup-tsuku, install-action or `tsuku install` sets `GITHUB_TOKEN: ${{ github.token }}` in its own `env`.
- [ ] Inputs reach shell steps only through `env:`; no `${{ inputs.* }}` or `${{ env.* }}` interpolation appears inside any `run:` body in the action.

**Workflows and scripts: the eight inventory rows**:

- [ ] `.github/workflows/validate.yml` gains a `workflow_dispatch` trigger with a boolean input `inject-download-failure` (default `false`) and the workflow-level variable `CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}`. Its `push` and `pull_request` triggers are unchanged.
- [ ] Row 1, `validate.yml` / tests / install-action step: cargo-llvm-cov 0.9.1 and cargo-nextest 0.9.150 install through the ci-download action (`cargo-tools: cargo-llvm-cov@0.9.1,cargo-nextest@0.9.150`), as an action pair with the token set.
- [ ] Row 2, `validate.yml` / static-checks / Install tsuku: the direct `setup-tsuku@d45bd520886554384942a6e017908bdf6b8cf0b9` use is gone; tsuku installs through the ci-download action at 2e84519 (0.15.6). No setup-tsuku ref d45bd52 remains anywhere in the repository's workflows.
- [ ] Row 3, `validate.yml` / static-checks / new Install cargo-audit step: cargo-audit installs through the ci-download action as `cargo-audit@<explicit x.y.z pin>` (install-action, `fallback: none`, token set). The job log shows install-action's checksum verification and no `Compiling cargo-audit` line.
- [ ] Row 4, `validate.yml` / static-checks / Run the static checks (`audit` entry): new `scripts/ci/audit.sh` clones the advisory database through `retry_download rustsec-advisory-db main <function>`. The attempt function removes any partial `"$db"`, runs `git clone --depth 1 https://github.com/rustsec/advisory-db.git "$db"` into a fresh temporary directory, and returns non-zero unless `"$db/crates"` exists and holds at least one advisory file. Only after a passing attempt does the script run `cargo audit --no-fetch --db "$db"`, exactly once and unretried, and exit with its status.
- [ ] `audit.sh` fails closed: a test or manual run with a stubbed clone that leaves an empty directory, or a `crates/` with no advisories, fails every attempt, prints the `::error` line naming `rustsec-advisory-db main`, and never invokes `cargo audit`. A real advisory finding from `cargo audit` fails the entry once, not as a failed download.
- [ ] The `audit` line in `scripts/ci/static-checks.list` becomes `bash scripts/ci/audit.sh`, keeping the name `audit`, events `pr,push` and paths `*`.
- [ ] Row 5, `validate.yml` / debug-suites / install-action step: cargo-nextest 0.9.150 installs through the ci-download action pair with the token set.
- [ ] Row 6, `validate.yml` / debug-suites / Fetch and verify the v0.23.0 binary: `scripts/ci/floor-koto.sh install v0.23.0` runs its asset fetch, SHA-256 check and install as one `retry_download koto v0.23.0 <function>` attempt.
- [ ] Row 7, `validate.yml` / release-suites / Install koto v0.12.2, v0.14.1 and v0.38.0: each of the three versions runs `floor-koto.sh install` with the installer fetch, its SHA-256 check and its run as one `retry_download koto <version> <function>` attempt, so the log carries three separate entries with tool `koto` and versions v0.12.2, v0.14.1 and v0.38.0.
- [ ] In `floor-koto.sh`, a checksum mismatch or failed fetch inside an attempt returns non-zero from the attempt function (it does not `exit` past the retry), so it counts as a failed attempt and a persistent mismatch still fails the step. No path skips a checksum check, and `floor-koto.sh`'s exit-code contract (0 done, 1 download/checksum/version failure, 2 usage) and `run` action are unchanged.
- [ ] Row 8, `.github/workflows/check-template-freshness.yml` / check-freshness / Install koto: the installer fetch-verify-install runs through an inline copy of the helper function with the same 3 attempts, 5- and 10-second pauses, three message forms, `%`/CR/LF escaping and injection switch, carrying a comment that names `.github/actions/ci-download/retry-download.sh` as the helper it mirrors. The step sets `GITHUB_TOKEN: ${{ github.token }}`, and `koto-version` reaches shell only through `env:`. The `::error` line names `koto` and the version as passed (the current default is `v0.50.0`; `latest` when the caller asks for it).
- [ ] `check-template-freshness.yml` gains `inject-download-failure` (boolean, default `false`) under `workflow_call`, and sets the same workflow-level `CI_INJECT_DOWNLOAD_FAILURE` expression. Existing callers that pass nothing get `false` and behave as before.
- [ ] `validate.yml` gains a `template-freshness-proof` job with `if: inputs.inject-download-failure` (true only on a dispatch with the input on) that calls `uses: ./.github/workflows/check-template-freshness.yml` with `template-paths: plugins/koto-skills/skills/*/koto-templates/*.md` and `inject-download-failure: ${{ inputs.inject-download-failure }}`, passes no secrets (no `secrets: inherit`), and declares `permissions: contents: read`. It is skipped on `push` and `pull_request`.
- [ ] The `validate` aggregate job is not edited: its `needs` list and result check do not mention `template-freshness-proof`.

**Token and permissions**:

- [ ] The static-checks and release-suites jobs, which gain the token and had no `permissions` block, each declare `permissions: contents: read`. The tests and debug-suites jobs keep their existing `contents: read`. No job gains any write permission.
- [ ] Every step in `.github/workflows` and `.github/actions` that runs `tsuku install`, setup-tsuku, install-action, `gh`, or a `curl` to `api.github.com` has `GITHUB_TOKEN` (or `GH_TOKEN` for `gh`) from `github.token` in its step, job or workflow environment, apart from the out-of-scope `tsuku-distributed-install` entry.

**Static check**:

- [ ] `scripts/ci/check-ci-downloads.sh` reads every `.github/workflows/*.y*ml` and `.github/actions/**/action.y*ml` and prints `<file>:<line>: <reason>` on stdout for: a `uses:` of `tsukumogami/tsuku/.github/actions/setup-tsuku` outside `.github/actions/ci-download/`; a `run:` line containing `tsuku` and `install` (any whitespace between, after removing comment lines) that does not also contain `retry-download.sh` or `retry_download`; and a `run:` holding `tsuku install` with no non-empty `GITHUB_TOKEN` in its step, job or workflow env (a composite step needs it in its own env). It exits 0 clean, 1 on findings, 2 when yq or jq is missing or a file can't be parsed (never passing in that case). Its in-script allowlist of `<file> <job> <step>` triples is empty.
- [ ] `scripts/ci/check-ci-downloads_test.sh` runs the check on the tree (passes) and on fixtures, and each of these fails with the right file and line, then passes when removed: a bare `tsuku install` step in a workflow; a bare setup-tsuku use in a workflow; a `tsuku install` without `GITHUB_TOKEN` inside a composite action. It also covers exit 2 when yq or jq is absent.
- [ ] `scripts/ci/static-checks.list` gains an entry running the check's test on `pr` only with paths `*`, placed before `tsuku-distributed-install`, which stays the last entry.
- [ ] `scripts/ci/run-suites_test.sh`'s pins table is updated in the same commit: the static-checks `pr` pin lists the new check entry in its run order and the static-checks `push` pin does not, while `audit` stays in both. `bash scripts/ci/run-suites_test.sh` passes, including the dropped-check guard and the "static-checks.list ends with tsuku-distributed-install" case.

**Proof runs (scratch branch)**:

- [ ] On a scratch branch, one hand-triggered `workflow_dispatch` of `validate.yml` with `inject-download-failure: true` finishes with tests, static-checks, debug-suites, release-suites and template-freshness-proof all passing, with no job re-run. Its log shows, for each of the eight inventory rows (row 7 as three entries, row 1 for both cargo tools), an injected-failure line, a `::warning` containing `attempt 1 of`, and a later successful attempt, including the `rustsec-advisory-db` clone in static-checks.
- [ ] In that run, log timestamps show at least 5 seconds between each injected failure and the retry after it.
- [ ] A second scratch-branch dispatch, with one covered download pointed at a version that doesn't exist, fails on that setup step, not a test step, after no more than three attempts and at most 60 seconds of pauses, with a non-zero exit and a `::error` line containing the tool, the version and `failed after <N> attempts`.
- [ ] A `pull_request` run of the final branch logs no injected-failure line and, where every download succeeds first time, no retry line.

**Scope and references**:

- [ ] Only CI workflow files and CI helper scripts change: the diff touches only paths under `.github/` and `scripts/ci/` (helpers and their tests). No product source, product test, or user-facing installer (`install.sh`) changes, and no tsuku change.
- [ ] Out of scope and untouched: the `tsuku-distributed-install` entry, `scripts/ci/tsuku-distributed-install.sh`, and the `validate` aggregate check (beyond the trigger lines `validate.yml` needs to be dispatched).
- [ ] The pull request references tsukumogami/niwa#556 without closing it (no `Closes`/`Fixes`/`Resolves` keyword); niwa's pull request closes it and merges after this one.

**Dependencies**: None

**Type**: code
**Complexity**: critical
**Files**: `.github/actions/ci-download/`, `.github/workflows/validate.yml`, `.github/workflows/check-template-freshness.yml`, `scripts/ci/`

### Issue 3: ci(shirabe): route every tool download through setup-suites with retries and prove it with an injected failure

**Repo**: tsukumogami/shirabe

**Group**: default

**Goal**: Route every covered tool download in shirabe's CI through the setup-suites and setup-floor-koto actions, backed by a new `retry-download.sh` helper (three attempts for commands, guarded two-attempt pairs for `uses:` steps), and prove it with one injected-failure dispatch of `build-and-test.yml` that reaches all ten inventoried workflows.

**Acceptance Criteria**:

**The helper**:

- [ ] `.github/actions/setup-suites/retry-download.sh` exists. Run as `retry-download.sh --tool <name> --version <version|latest> -- <command...>`, it makes up to 3 attempts, sleeping 5 seconds before attempt 2 and 10 seconds before attempt 3 (15 seconds of pauses at most). It exits 0 when an attempt succeeds and otherwise exits with the last attempt's non-zero status. A usage error exits 64.
- [ ] When the helper is sourced, it defines `retry_download <tool> <version> <command...>` with the same behavior, and the caller may pass a function name as the command. It is safe under `set -euo pipefail`.
- [ ] The helper prints exactly these forms and nothing else of its own:
  - `::warning title=download::<tool> <version>: attempt <n> of 3 failed; retrying in <s>s` after each failed attempt that has a retry left;
  - `::error title=download::downloading <tool> <version> failed after 3 attempts` after the last failure;
  - `download: injected failure for <tool> <version> on attempt 1 of 3` when it injects.
- [ ] A first attempt that succeeds prints nothing beyond the command's own output and never calls `sleep`.
- [ ] The helper injects only when `CI_INJECT_DOWNLOAD_FAILURE` is exactly `true`. In that case it fails attempt 1 without running the command, then retries normally. Any other value, unset included, injects nothing.
- [ ] The helper never echoes the command it runs, never runs `set -x`, and never prints an environment value. Before printing the tool and version in a workflow command, it escapes `%`, CR and LF as `%25`, `%0D` and `%0A`.
- [ ] `RETRY_DOWNLOAD_PAUSES` (a space-separated list) can shorten the pauses for tests only. No workflow or action sets it.
- [ ] `scripts/retry-download_test.sh` sources the helper from `.github/actions/setup-suites/` and stubs both the command and `sleep`. It checks: the attempt counts; the pauses `5` then `10` as passed to the stubbed `sleep`; all three message forms verbatim; the exit status (0 on a later success, the last attempt's status on final failure, 64 on a usage error); a silent happy path with no `sleep` call; that injection happens on `true` only; that `%`/CR/LF are escaped; and that a sentinel command argument never appears in the helper's own output. The test passes in CI.

**The shared actions**:

- [ ] In `.github/actions/setup-suites/action.yml` and `.github/actions/setup-floor-koto/action.yml`, every `uses:` download (each setup-tsuku use) is the five-step guarded pair:
  - a guard step `id: inject-<x>` with `continue-on-error: true`, which prints the injected-failure line and exits 1 when `CI_INJECT_DOWNLOAD_FAILURE` is `true`;
  - attempt 1 `id: <x>-1` with `continue-on-error: true`, run only if the guard succeeded;
  - a pause step, run only if the guard or attempt 1 failed, which prints `::warning title=download::<tool> <version>: attempt 1 of 2 failed; retrying in 10s` and sleeps 10;
  - attempt 2 `id: <x>-2` with `continue-on-error: true`, under the same condition as the pause step;
  - a closing step, run only if attempt 2 failed, which prints `::error title=download::downloading <tool> <version> failed after 2 attempts` and exits 1.
- [ ] Both actions keep the setup-tsuku pin `2e84519be265180b1fb32493e31915cdfcae73fc` (tsuku 0.15.6).
- [ ] Every inline `if ! ...; then sleep 10; ...; fi` retry block in setup-suites and setup-floor-koto is gone. Each command download there (the koto install, the yq fetch with its SHA-256 check, setup-floor-koto's floor install) runs through `retry-download.sh` or `retry_download`, with the checksum check inside the retried attempt.
- [ ] setup-suites gains a `tools` input: newline-separated `tsuku install` targets (for example `tsukumogami/niwa`). Each target is installed through the helper after koto, using tool `<target>` and version `latest` unless one is pinned. The input reaches shell through `env:`, never as `${{ }}` inside a script body.
- [ ] Every action step that runs `tsuku install` sets `GITHUB_TOKEN: ${{ github.token }}` in its own `env`.

**Workflows moved to the shared path (all twenty inventory rows)**:

- [ ] `check-skill-gate.yml`: jobs test-check-skill, skill-gate-suites and skill-gate each replace their "Install tsuku" and "Install koto" steps with setup-suites `koto: true`.
- [ ] `check-koto-open.yml` test-koto-open and `check-skill-session.yml` test-skill-session each replace "Install tsuku (Linux)" and "Install project tools (Linux)" with setup-suites `koto: true`.
- [ ] `check-preflight-scripts.yml` test-preflight-scripts replaces "Install tsuku", "Install koto" and "Install niwa" with setup-suites `koto: true` and `tools: tsukumogami/niwa`.
- [ ] `run-evals.yml` run-evals replaces "Install tsuku" and "Install koto" with setup-suites `koto: true`.
- [ ] `build-and-test.yml`: build-and-test and build-and-test-hosted get setup-tsuku, the newest koto and yq through the reshaped setup-suites pairs. In build-and-test-hosted:
  - "Install niwa" runs through the helper;
  - "Install the pinned koto releases" runs one helper call per pinned version, with tool `koto` and that version;
  - "Download koto at the repository floor" runs through the helper;
  - "Install the latest released shirabe (best effort)" runs through the helper and keeps `continue-on-error`.
  
  None of the four inline retry copies remain.
- [ ] `macos-floor.yml`: in suites, "Install pinned mikefarah yq" becomes setup-suites `yq: true`. In floor, the suite's tools and "Install niwa" become setup-suites with `tools: tsukumogami/niwa`. In folded, the tools come through setup-suites.
- [ ] `cancel-closed-pr-macos-runs.yml` cancel: "Install pinned mikefarah yq" becomes setup-suites `yq: true`.
- [ ] `ci-static.yml` static-checks: "Set up jq and the pinned yq" fetches yq through the helper via setup-suites.
- [ ] `check-koto-entry-floor.yml` entry-floor: "Set up jq, the toolchain and shirabe" uses the reshaped setup-suites, and "Install koto at the floor" uses the reshaped setup-floor-koto.
- [ ] Outside the two shared action files, no file under `.github/workflows/` contains a `uses: tsukumogami/tsuku/.github/actions/setup-tsuku`, a `run:` line with `tsuku install` that doesn't name `retry-download.sh` or `retry_download`, or a bare `curl` for yq. Check with `git grep -nE 'setup-tsuku@|tsuku[[:space:]]+install|curl.*yq' .github/workflows`, and review every hit.
- [ ] Apt and Homebrew jq installs are unchanged.

**Injection switch and callee edits**:

- [ ] All ten workflows (`build-and-test.yml` plus the nine below) declare a boolean input `inject-download-failure`, default `false`, under `workflow_dispatch`. Each also sets this at workflow level:
  `CI_INJECT_DOWNLOAD_FAILURE: ${{ github.event_name == 'workflow_dispatch' && inputs.inject-download-failure && 'true' || 'false' }}`
  A workflow that had no `workflow_dispatch` gains one only where a proof job or the design needs it, and its existing triggers are unchanged.
- [ ] The nine called workflows each gain a `workflow_call` trigger with the same `inject-download-failure` boolean input, default `false`: `check-skill-gate.yml`, `check-koto-open.yml`, `check-preflight-scripts.yml`, `check-skill-session.yml`, `run-evals.yml`, `macos-floor.yml`, `cancel-closed-pr-macos-runs.yml`, `ci-static.yml` and `check-koto-entry-floor.yml`.
- [ ] In each called workflow, a concurrency group that starts with `${{ github.workflow }}` now starts with the workflow's literal `name:` instead, which leaves its own runs grouped exactly as before. For example, `Check skill gate-${{ github.event.pull_request.number || github.run_id }}` in check-skill-gate, and `macOS floor-${{ github.run_id }}` in macos-floor.
- [ ] A job that holds a covered download and is gated on `github.event.pull_request` (for example check-skill-gate's draft gate `github.event_name != 'pull_request' || github.event.pull_request.draft == false`) runs on a `workflow_dispatch` caller event. Either the gate already admits it or a `workflow_dispatch` arm is added.
- [ ] `cancel-closed-pr-macos-runs.yml`'s step "Cancel the PR's unfinished macOS floor runs" gains `if: github.event_name == 'pull_request'`, so the proof run installs yq and cancels nothing.

**Proof jobs in build-and-test.yml**:

- [ ] `build-and-test.yml` gains nine jobs named `proof-<file stem>`, one per called workflow (`proof-check-skill-gate`, `proof-check-koto-open`, `proof-check-preflight-scripts`, `proof-check-skill-session`, `proof-run-evals`, `proof-macos-floor`, `proof-cancel-closed-pr-macos-runs`, `proof-ci-static`, `proof-check-koto-entry-floor`). Each one:
  - runs only when `inputs.inject-download-failure` is true;
  - uses `uses: ./.github/workflows/<file>` with `with: inject-download-failure: ${{ inputs.inject-download-failure }}`;
  - declares exactly the `permissions` its callee declares.
- [ ] No proof job uses `secrets: inherit`. A callee that needs a secret for a later step gets only that secret, by name.
- [ ] Only `proof-cancel-closed-pr-macos-runs` holds `actions: write`.
- [ ] A dispatch of `build-and-test.yml` with no inputs (the release's dispatch, input `false`) runs no proof job: every `proof-*` job shows as skipped. On `pull_request` and `push`, every proof job is also skipped.

**Static check**:

- [ ] `scripts/check-tsuku-install-token.sh` keeps its name. It now reads every `.github/workflows/*.y*ml` and `.github/actions/**/action.y*ml`, and prints `<file>:<line>: <reason>` on stdout for each of these:
  - a `uses:` of `tsukumogami/tsuku/.github/actions/setup-tsuku` outside `.github/actions/setup-suites/action.yml` and `.github/actions/setup-floor-koto/action.yml`;
  - a `run:` line containing `tsuku` and `install` separated by any whitespace (after comment lines are removed) that doesn't also contain `retry-download.sh` or `retry_download`, the shared action files included;
  - a `run:` holding `tsuku install` with no non-empty `GITHUB_TOKEN` in its step, job or workflow env (a composite step must have it in its own env).
- [ ] The check exits 0 when clean, 1 on findings, and 2 when yq or jq is missing or a file can't be parsed. Its allowlist of `<file> <job> <step>` triples exists and is empty.
- [ ] `scripts/check-tsuku-install-token_test.sh` covers three fixtures, each failing with the file and line and passing once reverted: a bare `tsuku install` step in a workflow; a bare setup-tsuku use in a workflow; and a `tsuku install` without `GITHUB_TOKEN` inside a composite action. It also covers the exit-2 path.
- [ ] The `check-suite-slices` entry in `scripts/ci/static-checks.list` (which runs the check and its test) adds `.github/actions/**` to its paths, and still runs on `pr`.
- [ ] The check passes on the final branch.

**Proof runs (scratch branch)**:

- [ ] One hand-triggered `workflow_dispatch` of `build-and-test.yml` on a scratch branch with `inject-download-failure: true` finishes with every job that holds a covered download passing, and with no job re-run. For each of the twenty shirabe inventory rows, its log shows the injected-failure line, a `::warning` containing `attempt 1 of`, and a later successful attempt. Log timestamps show at least 5 seconds between each injected failure and its retry.
- [ ] In that run, the cancel job's "Cancel the PR's unfinished macOS floor runs" step reads as skipped.
- [ ] A second scratch-branch dispatch points one covered download at a version that doesn't exist, so every attempt fails. The run fails on that setup step, not on a test step. The step log shows no more than three attempts, pauses totalling no more than 60 seconds, a non-zero exit, and `::error title=download::downloading <tool> <version> failed after <N> attempts` with the bad version. The bad pin isn't merged.
- [ ] A `pull_request` run and a `push` run to main after the change log no injected-failure line and, where every download succeeds first time, no `attempt` warning.

**Scope and tracking**:

- [ ] Only CI workflow files and CI helper scripts change: the diff touches only paths under `.github/` and `scripts/` (CI helper scripts, their tests and `scripts/ci/static-checks.list`), with no skill, reference, product source, product test or user-facing installer edits.
- [ ] The pull request references tsukumogami/niwa#556 without closing it (for example "Part of tsukumogami/niwa#556", never "Closes" or "Fixes"). niwa's pull request, which merges after this one, closes it.

**Dependencies**: None

**Type**: code
**Complexity**: critical
**Files**: `.github/actions/setup-suites/`, `.github/actions/setup-floor-koto/`, `.github/workflows/`, `scripts/`

### Gate: niwa-merges-last

**After**: Issue 2, Issue 3

**Before**: Issue 1

**Condition**: koto's and shirabe's pull requests for this effort have merged, so niwa's pull request, which closes tsukumogami/niwa#556, merges last. niwa's work and its proof dispatches may run before the gate opens; only its merge waits.

## Dependency Graph

```mermaid
graph TD
    I1["1: niwa (built first)"]
    I2["2: koto"]
    I3["3: shirabe"]
    G1{{"gate: niwa-merges-last"}}

    I2 --> G1
    I3 --> G1
    G1 --> I1

    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    class I1,I2,I3 ready
    class G1 blocked
```

**Legend**: Blue = ready, Yellow = blocked

The gate holds only Issue 1's merge; its work and proof dispatches can start
at once.

## Implementation Sequence

**Critical path**: Issue 2 and Issue 3 merge, then the gate opens, then
Issue 1 merges, then the coordination pull request merges last.

**Order of work**: Issue 1 (niwa) first, so the helper, the action pair and
the message forms are proven on one workflow, then Issue 2 (koto), then
Issue 3 (shirabe). All three have no build dependency, so they could run in
parallel; working them one repository at a time keeps a change to the shared
shape cheap.

**Proof**: each issue's pull request records its scratch-branch dispatch with
the injected failure on, and its all-attempts-fail dispatch, before it is
marked ready.
