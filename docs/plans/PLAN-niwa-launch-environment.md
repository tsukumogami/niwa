---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-launch-environment.md
milestone: "niwa launch environment"
step_count: 4
---

# PLAN: niwa launch environment

## Status

Active

## Scope Summary

A program asking niwa for a session can hand `niwa dispatch --environment` a
list of PATH directories and plugin directories. A Claude Code worker starts
with those directories first on its PATH and those plugins loaded, and keeps
both across a supervisor respawn, `niwa resume` and `niwa retask`. Every input
niwa can't use is refused before an instance exists, with the reason word
`environment-unusable`.

A workspace can also set `[claude] leave_user_config = true`, which stops niwa
writing the person's Claude Code configuration. Under that setting, declared
plugins and niwa's own plugin reach the worker as plugin directories through
the same launch record field instead. With nothing supplied and the setting
off, every launch is what it was before.

## Decomposition Strategy

Walking skeleton. Step 1 runs one environment file, naming one PATH directory
and one plugin directory, through the dispatch input, the launch composition
(the process PATH, the settings document's PATH and `--plugin-dir`), the launch
record and `niwa resume`, against the functional suite's fake claude. That path
comes first because every later behaviour rides on the record field and its
replay, the declared plugins included.

Step 2 adds the refusals on top: every bad input stopped before an instance
exists, and resume and retask refusing a recorded environment that went bad or
drifted. Step 3 adds the leave-alone setting, which stands on its own. Step 4
joins the two, supplying declared plugins and niwa's own through step 1's
record field under step 3's setting. Tests and the guide page land with the
step whose behaviour they cover.

## Steps

### Step 1: a caller's PATH and plugin directory reach a dispatched Claude worker and come back on resume

**Goal**: A program can hand `niwa dispatch --environment <file>` a JSON document naming one PATH directory and one plugin directory (a directory holding a `.claude-plugin/plugin.json` manifest). The Claude Code worker then starts with that directory at the front of its PATH and with that plugin loaded, and `niwa resume` brings both back. This is the walking skeleton. It runs one input file through the dispatch input, the launch composition (the PATH in the process environment and in the settings document's `env`, plus `--plugin-dir` flags), the launch record's environment field, and resume's replay and admission of that record.

**Acceptance Criteria**:

- [ ] `niwa dispatch <task> --detach --environment env.json` exits 0 when `env.json` is `{"path": ["<bin dir>"], "plugin_dirs": ["<plugin dir>"]}`, both directories exist and aren't writable by everyone, and `<plugin dir>/.claude-plugin/plugin.json` names the plugin.
- [ ] On that dispatch, the launched claude's process environment has PATH equal to `<bin dir>`, then `:`, then the PATH niwa itself was started with. The settings document passed with `--settings` sets env `PATH` to exactly the same value.
- [ ] On that dispatch, the launched claude's argv holds `--plugin-dir` followed by `<plugin dir>` exactly once, and that pair comes after the `--settings` element and its document.
- [ ] After that dispatch, the dispatch's launch record holds an `environment` object with `path_dirs` equal to `["<bin dir>"]`, `plugin_dirs` equal to `["<plugin dir>"]`, and `base_path` equal to the PATH niwa was started with. Each entry is the string the caller wrote, not a resolved path.
- [ ] Once that worker's session has exited and its instance has been destroyed, `niwa resume <session id>` exits 0 and prints `Resumed session <session id>`. The fake claude's last launch resumed that session.
- [ ] On that resume, the launched claude's argv holds `--plugin-dir <plugin dir>` exactly once, after `--settings`. Its process PATH and its settings document's env `PATH` both equal the composed value the dispatch used.
- [ ] A dispatch from the same workspace without `--environment` launches with no `--plugin-dir` in its argv and no `PATH` key in its settings document's env, and its launch record has no `environment` field.
- [ ] `go test ./internal/cli -run TestDispatchProfile_NoProfileMatchesFixtures` passes without `-update-profile-fixtures`, and `git status --porcelain internal/cli/testdata/dispatch_profile/` prints nothing afterwards. A launch with nothing supplied is byte-identical to what it was before.
- [ ] The existing `@critical` resume scenario, which dispatches without `--environment` and resumes, still passes unchanged.

**Check**: Run `make build-test`, then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@launch-environment go test -v -count=1 ./test/functional/...`. The new scenario creates a bin directory and a plugin directory with its manifest inside the sandbox, writes the environment file, and dispatches with `--environment` against the fake claude for dispatch. It reads the recorded argv, where `--plugin-dir` and the plugin directory come after `--settings`; the recorded process PATH, which starts with `<bin dir>:` followed by niwa's own PATH; and the settings document's env `PATH`, which holds the same value. It checks that the launch record's `environment` lists the two directories and the base PATH. It then marks the session exited, destroys the instance, runs `niwa resume <session id>`, and looks for exit 0, `Resumed session <id>`, and the same `--plugin-dir` pair, process PATH and settings env `PATH` on the resumed launch. It ends with a plain dispatch that shows no `--plugin-dir` and no settings env `PATH`. The scenario needs no network and runs only the fake claude. Also run `go test ./internal/cli -run TestDispatchProfile_NoProfileMatchesFixtures` and `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@critical go test ./test/functional/...`, and confirm `git status --porcelain internal/cli/testdata/dispatch_profile/` is empty.

**Dependencies**: None

**Files**: `internal/cli/dispatch_environment.go`, `internal/cli/dispatch_environment_test.go`, `internal/cli/dispatch.go`, `internal/cli/dispatch_env.go`, `internal/cli/dispatch_launcher.go`, `internal/agentplan/dispatch.go`, `internal/agentplan/capability.go`, `internal/agentplan/declaration.go`, `internal/agentplan/gaplist.go`, `internal/workspace/launch_store.go`, `internal/cli/dispatch_reentry.go`, `internal/cli/resume.go`, `internal/cli/retask.go`, `internal/clidoc/reasons.go`, `docs/guides/program-results.md`, `test/functional/dispatch_steps_test.go`, `test/functional/features/launch-environment.feature`

### Step 2: a bad environment is refused before any instance exists, and resume and retask refuse one that no longer holds

**Goal**: A program that passes `niwa dispatch --environment` a document or directory niwa can't use, or asks a Codex worker to carry one, gets a non-zero exit and the reason word `environment-unusable`, and no instance is created. `niwa resume` and `niwa retask` accept a recorded environment only while its directories still pass the dispatch checks and the saved launch matches the record exactly. A record written before this feature behaves as it does today.

Step 1 already landed the dispatch-side checks in `internal/cli/dispatch_environment.go` (`resolveLaunchEnvironment`, `readEnvironmentSource`, `decodeEnvironmentDocument`, `checkEnvironmentEntry`, `checkEnvironmentDirs`, `readPluginName`), the `environment-unusable` reason word and its program-results row, the Codex refusal through the `DispatchLaunchEnvironment` capability, resume's exact PATH match in `checkResumeEnv`, and retask's in-order `--plugin-dir` comparison in `savedOptionsDrift`. Resume today checks only the shape of recorded entries (`checkRecordedLaunchEnvironment`). This step adds what is missing: resume and retask run `checkEnvironmentDirs` on the recorded directories before anything is launched or woken and refuse with `environment-unusable`; the functional and unit coverage for every refusal below; and the guide page. It fixes what a test shows wrong in step 1's checks rather than rewriting them.

**Acceptance Criteria**:

- [ ] Each of these `--environment` inputs makes `niwa dispatch` exit non-zero before anything is created, and afterwards no dispatch instance remains and the workspace root entries are unchanged:
  - a file that can't be read
  - an input file that is a FIFO rather than a regular file
  - an empty file, or empty standard input given as `-`
  - invalid JSON
  - a JSON value that isn't an object
  - a field other than `path` and `plugin_dirs`
  - a field with the wrong type
  - a document over 64 KiB
- [ ] A `path` or `plugin_dirs` entry that is empty, relative, contains `:`, a NUL byte or a character in U+0001 to U+001F or U+007F, or repeats an earlier entry in the same list is refused the same way, nothing is created, and the message names the field and the entry. An entry holding a control character is shown escaped and cut to a fixed length, never raw, and the message never repeats the whole document.
- [ ] A PATH or plugin directory that doesn't exist, is a regular file, is a dangling symlink, is writable by everyone, or can't be opened and listed is refused before creation, and the message names the directory. The unreadable case is skipped when the tests run as root. A symlink that points to a usable directory is accepted.
- [ ] Each of these plugin directories is refused before creation, and the message names the directory or the plugin:
  - one with no `.claude-plugin/plugin.json`
  - one whose manifest gives no `name`
  - one whose manifest is not a regular file
  - two plugin directories whose manifests give the same name
- [ ] `niwa dispatch --agent codex --environment <valid file>` is refused with `environment-unusable` and nothing is created. A Codex dispatch without `--environment` runs as it did before.
- [ ] With `--detach --json`, every refusal above prints one `niwa.refusal/v1` document whose `reason` is `environment-unusable`. The reason table in the program-results guide lists that word with the same meaning text niwa's reason list gives it, the existing reason-list and guide-page tests pass, and no existing word or meaning changes.
- [ ] After a dispatch with an environment, deleting one of its recorded PATH or plugin directories, or making one writable by everyone, makes both `niwa resume` and `niwa retask` on that session exit non-zero with `environment-unusable`. The message names the directory, and no worker is launched or woken.
- [ ] Resume and retask refuse a launch whose saved state doesn't match the record exactly:
  - Resume refuses with `invalid-record` when the recorded PATH, in either the process environment or the settings document, is anything other than the recorded directories, `:`, and the recorded base PATH. That covers an added tail and a near-match such as `/opt/tools/bin-other`.
  - Retask refuses with `options-drift` when the saved `--plugin-dir` values carry one more directory than the record, one fewer, a different path, or the recorded ones in a different order.
  - A record with no environment, whose saved options carry a `--plugin-dir` or an extra PATH, is refused as it is today.
- [ ] A launch record written before the `environment` field existed resumes and retasks with no new output or refusal.
- [ ] The launch-environment guide covers the `--environment` document and its two fields, what resume and retask keep, each refusal and its reason word, and that the caller should trust the named directories as it would trust code; the contributor guide index in `CLAUDE.md` links it.

**Check**: Run `make build-test`, then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@launch-environment go test ./test/functional/...`, then `go test ./internal/clidoc/... ./internal/cli/...`. Look for every `@launch-environment` scenario passing, step 1's included, with each refusal scenario ending in "the refusal reason is \"environment-unusable\"" (or `invalid-record` / `options-drift` for the exact-match cases) and "no dispatch instance remains". The clidoc page test and the existing resume and retask golden tests should also pass. Then the walkthrough: build with `make build`, write `{"path":["relative/bin"]}` to a scratch file `env-bad.json`, and from the root of a scratch workspace run `./niwa dispatch hello --detach --json --environment env-bad.json` followed by `./niwa list`. Look for a `niwa.refusal/v1` document on stdout with `"reason": "environment-unusable"` and a detail naming `path` and `relative/bin`, a non-zero exit, and a `niwa list` that shows the same instances as before. Nothing here uses the network or downloads anything.

**Dependencies**: Step 1

**Files**: `internal/cli/resume.go`, `internal/cli/retask.go`, `internal/cli/dispatch_reentry.go`, `internal/cli/dispatch_environment.go` (only where a test shows a check wrong), `internal/cli/dispatch_environment_test.go`, `internal/cli/resume_test.go`, `internal/cli/retask_test.go`, `docs/guides/launch-environment.md`, `CLAUDE.md`, `test/functional/features/launch-environment.feature`, `test/functional/launch_environment_steps_test.go`

### Step 3: with leave_user_config on, niwa leaves the person's Claude Code configuration byte-identical

**Goal**: A workspace that sets `[claude] leave_user_config = true`, in its config or its overlay, runs create, apply, reset, destroy, dispatch, resume, retask, watch and the session-start provisioner without writing the person's Claude Code configuration: no marketplace registration or registry update, no plugin install, update, record repair or prune, no install of niwa's own plugin, no trust entry added or withdrawn, and no write to the person's settings. A merged config that turns on both the setting and `trust_instances` is refused with `config-invalid`. With the setting off, every operation writes exactly what it writes today.

Steps 1 and 2 landed the launch environment: `--environment`, the launch record's `environment` object, the exact PATH match and in-order `--plugin-dir` comparison, and the re-check of recorded directories that resume and retask run before launching or waking anything. Step 3 needs none of that in code. It adds the setting only. Declared plugins and niwa's own plugin reaching the worker as plugin directories is step 4, which puts them on the same record field so step 2's re-check covers a removed copy. Step 2 also landed `docs/guides/launch-environment.md`, which this step extends with a section on the setting rather than starting another page.

**Acceptance Criteria**:

- [ ] `[claude] leave_user_config` is a `*bool` beside `trust_instances` in the workspace config and in the overlay, merged the same way (a value in the workspace config wins over the overlay's), and `(*WorkspaceConfig).LeavesUserConfig()` answers whether it is on. The setting set only in the overlay takes effect.
- [ ] A merged config that turns on both `leave_user_config` and `trust_instances` fails validation with `config-invalid` and a message naming both settings, whether both are in the workspace config or the setting is in the overlay and `trust_instances` in the workspace config. Either one alone validates.
- [ ] With the setting on, apply records `leave_user_config` in the instance state (`InstanceState` in `internal/workspace/state.go`), and the apply pipeline skips both calls of the `Applier.PrewarmDeclaredPlugins` hook in `internal/workspace/apply.go`, the delivery of niwa's own plugin to Claude Code, `healDanglingPluginRecords`, `reconcileMarketplaceRegistry`, and the trust grant and withdrawal. `buildSettingsDoc` leaves `enabledPlugins` and `extraKnownMarketplaces` out of the instance's settings. Destroy skips `prunePluginRecords` and `withdrawClaudeTrust` when the instance state says so, and watch skips `seedReviewTrust` and the review-trust withdrawal the same way.
- [ ] In a workspace with the setting on, a fake-HOME test finds the person's user config file, `settings.json` and `plugins/` tree (excluding the plugin data directories Claude Code itself creates) byte-identical before and after each of create, apply, reset, destroy, dispatch and watch.
- [ ] A workspace applied with `trust_instances` on, then switched to the setting with trust off and applied again, keeps the earlier trust entry in the user config file.
- [ ] A workspace that doesn't set the setting runs every operation as today: the existing tests of plugin install, record repair, marketplace reconcile, destroy prune and instance trust pass unchanged, and the dispatch, resume and retask golden files don't change.
- [ ] `docs/guides/launch-environment.md` gains a section on the setting: what it stops, that turning it on doesn't undo earlier writes, the conflict with `trust_instances`, and that declared plugins aren't available to workers until the plugin-directory supply lands. `docs/guides/instance-trust.md` names the conflict, and the contributor-guide index entry for `launch-environment.md` in `CLAUDE.md` mentions the setting.

**Check**: Run `make build-test`, then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@leave-user-config go test ./test/functional/...`, then `go test ./internal/config/... ./internal/workspace/... ./internal/cli/...`. Look for every `@leave-user-config` scenario passing, with each one comparing the fake HOME's Claude Code files before and after the operation and finding them byte-identical, the conflict scenarios exiting non-zero with a message naming both settings, and the existing `@instance-trust` and plugin-record scenarios still passing. Nothing here uses the network or downloads anything.

**Dependencies**: Step 2

**Files**: `internal/config/config.go`, `internal/config/overlay.go`, `internal/workspace/override.go`, `internal/workspace/apply.go`, `internal/workspace/materialize.go`, `internal/workspace/claude_trust.go`, `internal/workspace/destroy.go`, `internal/workspace/niwaplugin.go`, `internal/workspace/state.go`, `internal/cli/watch.go`, their `_test.go` files, `test/functional/features/leave-user-config.feature` and its steps file, `docs/guides/launch-environment.md`, `docs/guides/instance-trust.md`, `CLAUDE.md`

### Step 4: under leave_user_config, declared plugins and niwa's own reach the worker as plugin directories and survive resume

**Goal**: In a workspace with `[claude] leave_user_config` on, every Claude Code worker niwa dispatches that isn't a review session gets the workspace's declared plugins and niwa's own plugin as `--plugin-dir` entries, after the caller's `--environment` plugin directories, from copies niwa keeps. The launch record keeps the full list, so resume and retask replay and re-check it the way they already do for the caller's directories, and a copy that is missing or unresolved refuses the dispatch (and, later, the resume or retask). With the setting off, apply writes no plugin list, dispatch reads none, and every launch, record and golden file stays as it is.

Step 3 landed the setting: `ClaudeConfig.LeaveUserConfig` and its overlay field, `(*WorkspaceConfig).LeavesUserConfig()`, the `config-invalid` conflict with `trust_instances`, and `InstanceState.LeaveUserConfig`. Under it, apply already skips both prewarm calls, the heal and reconcile, trust, and the Claude half of `deliverNiwaPlugin` in `internal/workspace/apply.go`, and `buildSettingsDoc` drops `enabledPlugins` and `extraKnownMarketplaces`. So under the setting today a worker gets none of the declared plugins and not niwa's own; this step closes that. Steps 1 and 2 landed the launch environment: `launchEnvironment{PathDirs, PluginDirs, PluginNames}` in `internal/cli/dispatch_environment.go`, the record's `environment.plugin_dirs`, `buildLaunchArgs`, and the resume and retask re-check of every recorded plugin directory (exists, not world-writable, manifest names the plugin) with the in-order `--plugin-dir` comparison. Declared plugins join that same `plugin_dirs` list rather than a second one, so the existing re-check covers a removed copy with no new resume or retask code. `docs/guides/launch-environment.md` already has the setting's section, which says declared plugins don't reach a worker yet; this step changes that paragraph.

**Acceptance Criteria**:

- [ ] Apply with the setting on resolves the declared plugins with `ResolvePluginTrees` (`internal/workspace/pluginskills.go`, as skill delivery already does), materializes niwa's own plugin in the instance with `ensureNiwaPluginTree` (`internal/workspace/niwaplugin.go`), and writes `.niwa/launch-plugins.json` (schema `niwa.launch-plugins/v1`): the `plugins` list of `{name, root}` in the order the config declares them (`ResolvePluginTrees` returns its trees sorted by name, so the order is rebuilt from the config's list), niwa's own last, plus the names that didn't resolve under `unresolved`. It's written atomically at 0600. Apply with the setting off removes a file an earlier apply left and writes none. Nothing in this touches the person's Claude Code configuration; step 3's byte-identical scenarios still pass.
- [ ] Dispatch decides whether to read the file from the effective config's `LeavesUserConfig()`, never from whether the file exists. For a Claude Code worker that isn't a review session, it appends the file's plugins after the caller's `plugin_dirs`, drops any whose name the caller already supplied (niwa's own included), and checks each root with the same checks `--environment` plugin directories get (a directory, not world-writable, a manifest naming that plugin). A root may resolve into the host plugin store under `~/.niwa` when plugin sharing is on; that is not a refusal. A missing file, an `unresolved` entry, a root that is gone, a manifest naming a different plugin, a file that isn't a regular file, or a file another user owns or others can write refuses the dispatch with `environment-unusable`, naming the plugin, through the rollback that already removes the instance on a failed launch. A Codex worker and a `niwa watch` review session get no declared plugins and aren't refused for them.
- [ ] The launch record's `environment.plugin_dirs` holds the merged list (caller's first, then declared, then niwa's own), and a dispatch with the setting on writes an `environment` object even without `--environment`. Resume and retask replay and re-check that list with the step 2 code unchanged: a declared copy removed after dispatch refuses resume and retask with `environment-unusable`.
- [ ] With the setting off, dispatch, resume and retask produce the same argv, launch record and refusals as before; the dispatch, resume and retask golden files don't change, and `TestDispatchRefusalPathsAreListed` has an entry for any new `niwa:` error `dispatch.go` builds.
- [ ] `docs/guides/launch-environment.md`'s setting section says declared plugins and niwa's own reach the worker as plugin directories after the caller's, a caller's plugin with the same name wins, a removed copy refuses resume and retask, and Codex and review sessions get none. It names `.niwa/launch-plugins.json` and its protections. The `CLAUDE.md` index entry for the guide mentions the plugin list.

**Check**: Run `go test ./internal/workspace/... ./internal/cli/...`, then `make build-test` and `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS='@leave-user-config or @launch-environment' go test ./test/functional/...`. Look for: the plugin list in config order with niwa's own last and the name-clash drop; each refusal (missing file, unresolved entry, gone root, wrong manifest name, file others can write); the Codex and review exclusions; a resume after removing a declared copy refused; a fake-claude argv carrying the declared and niwa `--plugin-dir` pairs after the caller's; and every existing golden file unchanged. Nothing reads the network; a `repo:` marketplace from the local git server supplies the declared plugin.

**Dependencies**: Step 3

**Files**: `internal/workspace/apply.go`, a new `internal/workspace/launch_plugins.go` (`writeLaunchPlugins`, the reader and its checks), `internal/workspace/niwaplugin.go` if the tree needs an entry point for the Claude half, `internal/cli/dispatch.go` and `internal/cli/dispatch_environment.go` (the merge and its rollback), `internal/cli/dispatch_golden_test.go`, their `_test.go` files, `test/functional/features/leave-user-config.feature` or `launch-environment.feature` and their steps files, `docs/guides/launch-environment.md`, `CLAUDE.md`

## Implementation Sequence

The steps run in order in one pull request, each landing as its own commits.
Step 3 needs nothing from steps 1 and 2 in code, but it runs after them so the
pull request builds in one direction. Step 4 needs step 3's setting and step
1's record field and replay. The plan's owner details step 3 after step 2's
work reaches its terminal, and step 4 after step 3's, in a commit that touches
only this plan.

Survival across a Claude Code supervisor respawn can't be shown with the fake
claude. It's checked once, by hand, on the finished build, in a run that has
the machine to itself.
