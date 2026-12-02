---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-workspace-progress.md
milestone: "niwa workspace progress"
step_count: 6
---

# PLAN: niwa workspace progress

## Status

Active

## Scope Summary

Two program-facing subcommands, `niwa workspace make` and `niwa workspace retry`,
make a workspace from a name, a repository list and a folder. They stream
versioned progress per step and per repository, keep the workspace when a clone
fails (exit 7), and retry one repository later. All of it runs through
zero-value-safe options on the existing create pipeline, so `niwa create`,
`niwa apply`, the instance hook and dispatch behave exactly as before.

## Decomposition Strategy

Walking skeleton. Step 1 runs `niwa workspace make --json` on two local
repositories: it parses the `--repo` list, writes the generated configuration
with setup scripts off, root state and the registry entry, calls `CreateWith`
with a JSON Lines sink, and prints step and per-repository progress and then one
`niwa.workspace.make/v1` line. The default commands' output is pinned by golden
files before `Create` becomes `CreateWith` with zero options. Later steps add,
in order, refusals with rollback, the unattended run (no prompts, nothing from a
listed repository runs, no trust written), keep-going with reason words and
exit 7, and the retry command with its refusals and restore. The stream settles
first and retry comes last, as the design orders it.

## Steps

### Step 1: `niwa workspace make --json` makes a workspace from a repository list and streams its progress

**Goal**: A program can hand niwa a name, a folder and a list of repositories in one invocation and watch the workspace get made. The command line writes the generated configuration and root state, adds the registry entry, and runs `CreateWith` with a progress sink over two local fixture repositories, printing `niwa.create.progress/v1` lines and then one `niwa.workspace.make/v1` result. This step covers the run where every clone succeeds; a failing clone may simply fail the run the way `niwa create` does today.

**Acceptance Criteria**:

- [ ] `niwa workspace make --json --repo <fixture-a> --repo <fixture-b> acme <tmp-folder>` prints, in this order: `step-started` and `step-finished` (`result` `ok`) for `config`, the same pair for `register`, `step-started` for `clone`, one `repos` line with `step` `clone` naming both repositories in the order given, a `repo-started` and a `repo-finished` with `outcome` `cloned` for each repository (each repository's `repo-started` before its own `repo-finished`; lines for the two repositories may interleave), `step-finished` `clone` `ok`, then `step-started` and `step-finished` `ok` for `content`. Every one of these lines has `schema` `niwa.create.progress/v1` and the fields the design's stream example shows for its event.
- [ ] The last line is a `niwa.workspace.make/v1` document with `workspace` `acme`, `workspace_root` the folder's absolute path, `instance_name` `acme`, `instance_path` `<folder>/acme`, and `repos` listing both repositories in the order given, each with its derived `name` (the URL's last path element, a trailing `.git` dropped), `group` `repos` and `outcome` `cloned`, and no `reason` or `detail`.
- [ ] The run exits 0, the folder (created when it was missing, used as is when it was an empty directory) holds `.niwa/workspace.toml`, and both repositories are checked out under `<folder>/acme/repos/` at their fixture commits.
- [ ] Every line on standard output parses as one JSON document carrying a `schema` field and ends in a newline; git's own output and any other text go to standard error.
- [ ] The same command without `--json` makes the same workspace and exits 0, prints short progress lines to standard error, and leaves standard output empty.
- [ ] The generated `<folder>/.niwa/workspace.toml` opens with a comment saying niwa wrote it from a repository list and that setup scripts are off, names the workspace `acme`, declares the `repos` group, and lists exactly the two given repositories, in order, each with its `url`, `group = "repos"` and `setup_dir = ""`; a fixture repository holding a `scripts/setup/` script that would write a marker file leaves no marker after the run.
- [ ] Running `niwa list` from the folder after the run shows the instance `acme`.
- [ ] `niwa init`, `niwa create` and `niwa create --json` produce output byte-identical to golden files recorded before `Create` was turned into a call to `CreateWith` with zero options, and a test fails if the instance hook or dispatch provisions through anything other than `Create` with zero options.
- [ ] `docs/guides/program-results.md` documents the `niwa.workspace.make/v1` and `niwa.workspace.retry/v1` kinds and the progress kind's fields, the step, outcome and clone-reason sets, exit status 7 (with a note that it was chosen because 3 to 6 already mean other things on other niwa commands), the new refusal reasons, and the reader rules; removing a word from any of those sets in the guide, or adding one to the package without the guide, makes `go test ./internal/clidoc/` fail.
- [ ] The README's command table has a row for `niwa workspace make` pointing at the program-results guide.

**Check**: Build the test binary with `make build-test`, then run the new scenario with `NIWA_TEST_BINARY=<worktree>/niwa-test NIWA_TEST_PATHS=features/workspace-make.feature go test -v ./test/functional/...`. The scenario sets up two repositories on the suite's local git server, runs `niwa workspace make --json --repo <fixture-a> --repo <fixture-b> acme <tmp-folder>`, and passes when standard output is the ordered `niwa.create.progress/v1` lines for `config`, `register`, `clone` and `content`, a `repo-finished` with `outcome` `cloned` for each repository, and a last `niwa.workspace.make/v1` line naming both; the exit is 0; and `niwa list` run from the folder shows `acme`. By hand, the same command against two local `git init` repositories with a commit each shows the same lines, and `<folder>/.niwa/workspace.toml` lists the two repositories with `setup_dir = ""`.

**Dependencies**: None

**Files**: `internal/cli/workspace_make.go`, `internal/cli/workspace_cmd.go`, `internal/cli/progress_stream.go`, `internal/workspace/progress.go`, `internal/workspace/apply.go`, `internal/workspace/scaffold.go`, `internal/clidoc/clidoc.go`, `internal/clidoc/reasons.go`, `internal/clidoc/page_test.go`, `internal/cli/create_test.go`, `internal/cli/init_test.go`, `internal/cli/testdata/`, `test/functional/features/workspace-make.feature`, `docs/guides/program-results.md`, `README.md`

### Step 2: `niwa workspace make` refuses bad input with a reason word and leaves nothing behind

**Goal**: Every input the design lists as refused ends in one `niwa.refusal/v1` line naming its reason and exit 1 before anything is written, and a failure after the folder is claimed rolls back only what the run recorded.

Step 1 left in place: `listedRepos` in `internal/cli/workspace_make.go` already produces `repos-empty`, `name-invalid`, `repo-name-invalid`, `derived-name-invalid`, `group-name-invalid`, `repo-name-duplicate`, `derived-name-duplicate` and `url-empty`; `resolveMakeFolder` and `claimMakeFolder` produce `folder-invalid` and `folder-not-empty`; the registry lookup produces `name-registered`; `runWorkspaceMake` already closes the open step with a failed `step-finished` line before the refusal; and the guide and `internal/clidoc` already carry a row for every reason. This step adds `url-invalid`, `url-credentials`, `folder-in-workspace` and `folder-in-instance`, makes the symlinked-folder case hold, turns a failed registry or root-state write into this refusal everywhere, and adds the recorded rollback, which doesn't exist yet: today a failure after the claim leaves the folder, `.niwa`, the registry entry and the instance directory behind. It changes nothing in `internal/workspace/apply.go`.

**Acceptance Criteria**:

- [ ] Each refused input below makes `niwa workspace make --json` print exactly one line on standard output, a `niwa.refusal/v1` document with `command` `workspace make`, `request` holding `name` and `folder` as given, and the listed `reason`, and exit 1. Afterwards a missing folder still doesn't exist, an existing folder holds exactly what it held before, and the registry file is byte-for-byte unchanged:
  - no `--repo` at all: `repos-empty`
  - a workspace name that breaks the name grammar (`.git`, `.NIWA`, `..`, `-x`, `a/b`, an empty string): `name-invalid`
  - a `name=` value that breaks it: `repo-name-invalid`; a URL whose derived name breaks it (`https://host/org/.git`): `derived-name-invalid`; a `group=` value that breaks it: `group-name-invalid`
  - two specs with the same `name=`: `repo-name-duplicate`; two URLs that derive the same name: `derived-name-duplicate`
  - `url=` with nothing after it: `url-empty`
- [ ] URLs that could make git run a command never reach git: a URL starting with `-`, an `ext::` or other `<helper>::` form, a URL holding a space, tab or control character, and an `ssh://` or scp-like URL whose host starts with `-` each end in one refusal line with `url-invalid` and exit 1, with nothing written.
- [ ] URLs carrying secrets are refused as `url-credentials` with exit 1 and nothing written: a password in any scheme (`https://u:p@host/o/r`, `ssh://git:p@host/o/r`, `git:p@host:o/r`), any user information in an `http` or `https` URL (`https://token@host/o/r`), and any query string in one (`https://host/o/r?token=x`). The refusal line never contains the password, token or query text. A bare login name (`ssh://git@host/o/r`, `git@host:o/r`) passes the checks: the run goes on to print the `config` step's progress lines.
- [ ] Folder problems are refused before anything is written, each with exit 1: a folder path that is itself a symlink, or names a regular file, is `folder-invalid` and nothing is written through the link; a folder holding any entry, a lone hidden file such as `.DS_Store` included, is `folder-not-empty`; a folder inside an existing workspace root is `folder-in-workspace`; a folder inside an instance is `folder-in-instance`; a workspace name already in the registry is `name-registered`. Of two runs started into the same empty folder, at most one gets past the claim, and the other ends in `folder-not-empty` without touching what the first wrote.
- [ ] Without `--json`, the same inputs exit 1 with the reason on standard error and nothing on standard output.
- [ ] A repository name, group or URL that passes the checks but holds characters significant in TOML (`"`, `]`, `=`, `#`, `'`) comes back out of the generated `.niwa/workspace.toml` unchanged: reading the file back lists exactly the repositories given, with the given names, groups and URLs, and no table or key beyond the ones the design specifies.
- [ ] A failure after the folder is claimed ends the run with the open step's `step-finished` line at `result` `failed`, then one `niwa.refusal/v1` line with `reason` `failed`, and exit 1. A clone failure is one such failure in this step, ending the run as `niwa create` does. A registry or root-state write that fails is another: it ends in this same refusal, never in a warning and a success.
- [ ] After that refusal, everything the run created is gone: the instance directory, `.niwa`, the folder when the run made it, and the registry entry when its name and root still match what the run wrote. A folder that existed and was empty before the run is still there and empty again.
- [ ] Rollback removes only what the run recorded: a file someone else adds inside the folder during the run is still there afterwards, along with the folder holding it, and when the folder is swapped for a symlink during the run, rollback removes nothing through that link and the link's target is unchanged.
- [ ] The program-results guide keeps a reason row for each of the fifteen reasons above (step 1 added them), lists `workspace make` among the refusal's commands with its `name` and `folder` request keys, and `go test ./internal/clidoc/` fails when any of those rows is removed. Each of the fifteen is now produced by a test in `internal/cli/workspace_make_test.go`, so no documented reason is left that the command can't print.

**Check**: In a scratch directory `S` (`S=$(mktemp -d)`), run every command below with `HOME=$S XDG_CONFIG_HOME=$S/cfg` set so the registry is `$S/cfg/niwa/config.toml`. Run `niwa init taken` inside `$S` once to get a registered name, then copy the registry file to `$S/registry.before`. Make `$S/full` holding only a file `.keep`. Then run each of these and look at standard output and the exit status:

- `niwa workspace make --json acme $S/w1` gives one line with `"reason":"repos-empty"`, exit 1
- `niwa workspace make --json --repo=-uhack acme $S/w1` gives `url-invalid`, exit 1
- `niwa workspace make --json --repo ext::sh acme $S/w1` gives `url-invalid`, exit 1
- `niwa workspace make --json --repo https://token@example.invalid/o/r.git acme $S/w1` gives `url-credentials`, exit 1, and the line doesn't contain `token`
- `niwa workspace make --json --repo https://example.invalid/o/r.git .git $S/w1` gives `name-invalid`, exit 1
- `niwa workspace make --json --repo https://example.invalid/o/r.git acme $S/full` gives `folder-not-empty`, exit 1
- `niwa workspace make --json --repo https://example.invalid/o/r.git taken $S/w1` gives `name-registered`, exit 1

After all of them, `$S/w1` doesn't exist, `ls -A $S/full` shows only `.keep`, and `cmp $S/registry.before $S/cfg/niwa/config.toml` reports no difference. Then `mkdir $S/w2` and run `niwa workspace make --json --repo file://$S/missing.git acme $S/w2`: the output shows the `config` and `register` steps finishing `ok`, the `clone` step finishing `failed`, and a last line `niwa.refusal/v1` with `"reason":"failed"`, exit 1. `ls -A $S/w2` prints nothing and the `cmp` above still reports no difference. Run it again with the missing folder `$S/w3`: same output, and `$S/w3` doesn't exist afterwards. Finally, `go test ./internal/cli/ ./internal/workspace/ ./internal/clidoc/` shows the TOML round-trip, the file added during a run, the folder swapped for a symlink and the guide-row cases passing.

**Dependencies**: Step 1

**Files**: `internal/cli/workspace_make.go`, `internal/cli/workspace_make_rollback.go` (new), `internal/cli/workspace_make_test.go`, `internal/workspace/scaffold_list.go`, `internal/workspace/scaffold_list_test.go`, `internal/clidoc/page_test.go`, `docs/guides/program-results.md`, `test/functional/features/workspace-make.feature`, `test/functional/workspace_make_steps_test.go`

### Step 3: make runs unattended

**Goal**: A `niwa workspace make` run started by a program can't stop to ask anyone anything, runs nothing a listed repository ships, and writes no agent trust entry or MCP server approval, whatever another configuration layer says. git, mirror fetches, plugin prewarm and marketplace clones on the make path all get the null device as standard input, no terminal prompt, an askpass program that always fails and a per-clone deadline, credential helpers still answer, and nothing a child prints reaches standard output.

Steps 1 and 2 left in place: `runClaimedMake` in `internal/cli/workspace_make.go` calls `CreateWith` with `CreateOptions{Progress: sink}` only, on the command's context with no disposable or unattended mark. `CreateOptions` (`internal/workspace/progress.go`) has only `Progress`. The generated configuration already sets `setup_dir = ""` on every repository. `CloneWith` (`internal/workspace/clone.go`) appends the URL with no `--`. `url-invalid` and `url-credentials` already keep hostile URL forms, `ext::` and every `<helper>::` form included, from reaching git, and a failure after the claim already rolls back what the run recorded. This step adds `WithholdTrust` to `CreateOptions` and its `withholdTrust` branch to `pipelineOpts` and `runPipeline` in `internal/workspace/apply.go` (every existing caller passes the zero value, and nothing on the default path is reordered), `WithUnattendedGit` in `internal/workspace/gitproc.go`, the mirror step's share of it, and the clone separator. It changes nothing in `cmd/niwa/`: niwa's own binary is not the askpass program and gains no mode or check, so what runs when any other command, dispatch included, starts is unchanged.

**Acceptance Criteria**:

- [ ] A make run marks its context with `WithDisposableGit` and then `WithUnattendedGit`, and every git child it starts (clone, mirror fetch, plugin prewarm, marketplace clone) runs with standard input the null device, `GIT_TERMINAL_PROMPT=0`, `SSH_ASKPASS_REQUIRE=never`, `GCM_INTERACTIVE=never`, and `GIT_ASKPASS` and `SSH_ASKPASS` set to the first of `/usr/bin/false` and `/bin/false` that exists, even when the caller's environment sets any of these to something else. The askpass path is absolute and never found through `PATH`; when neither file exists, `GIT_ASKPASS` and `SSH_ASKPASS` are removed from the child's environment instead. A test pins each value with a hostile caller environment on each child kind.
- [ ] No protocol allowlist is set: the mark adds no `GIT_ALLOW_PROTOCOL`, so make clones every transport `niwa create` clones. A test makes a workspace from a `file://` fixture and from a plain local path and both clone.
- [ ] When the user has set neither `GIT_SSH_COMMAND` in the environment nor `core.sshCommand` in their git configuration, those children get `GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ForwardAgent=no`. When either is set, ssh is left exactly as the user set it, and the other settings above still apply. A test covers all three cases: neither set, only `GIT_SSH_COMMAND` set, only `core.sshCommand` set (through a test-local git configuration). Host key checking is not turned off.
- [ ] Credential helpers still run under the mark. A test serves a bare fixture repository over a local HTTP server that answers 401 without the right basic-auth credentials, configures a credential helper in a test-local git configuration that answers those credentials, and the make run clones it. The same run without the helper ends without waiting: the clone step finishes `failed`, the run ends in one `niwa.refusal/v1` line with `reason` `failed` and exit 1, and rollback leaves the folder as step 2 requires. The test bounds the run's wall time so a hang fails it.
- [ ] Each clone on the make path has a ten-minute deadline on its context. A test with a shortened deadline shows a clone that never finishes ending as a failed clone rather than a stuck run. `niwa create` keeps no deadline.
- [ ] The clone on the make path runs as `git clone [options] -- <url> <dir>`. `niwa create`, `niwa apply`, the instance hook and dispatch run the clone command line they ran before, with no `--` and none of the settings above, and the create goldens still match.
- [ ] A listed repository that ships a `scripts/setup/` script writing a marker file, a `.claude/settings.json` with a hook writing a marker, and a `.mcp.json` declaring a server leaves no marker after a make run. The run writes no trust entry for the instance or any repository, and no MCP server approval, with `[claude] trust_instances = true` set in the user's global configuration. The same repository made with `niwa create` under the same configuration still gets its trust entry, so the test proves the option, not a missing setting.
- [ ] A child on the make path that prints to its standard output (plugin prewarm, or a stand-in started through the same child-process helper) can't reach the stream: every line on standard output still parses as one JSON document with a `schema` field.
- [ ] A clone failure under the mark reaches standard output only through stable fields: the clone step's `step-finished` line with `result` `failed` and the `niwa.refusal/v1` line with `reason` `failed`. git's own wording never appears in a field a program parses. (The per-repository reason words `unreachable`, `network` and `other` arrive with step 4.)
- [ ] `CreateOptions{}` keeps every caller's behaviour: `niwa create` still writes trust entries and MCP approvals when `trust_instances` is on, and the step 1 test that fails when the instance hook or dispatch provisions through anything other than `Create` with zero options still passes. `cmd/niwa/main.go` is unchanged.

**Check**: Hosted CI runs `go test ./internal/workspace/ ./internal/mirror/ ./internal/cli/` and the functional suite. The new tests show: the unattended environment on each child kind (clone, mirror fetch, plugin prewarm) with a hostile caller environment; the askpass path absolute and not from `PATH`; no `GIT_ALLOW_PROTOCOL` and a `file://` and a local-path clone succeeding; the three ssh cases; a credential helper answering a 401 server so the clone succeeds, and the same server without the helper ending the run promptly with `failed` and a rolled-back folder; a shortened per-clone deadline ending a stalled clone; the `--` separator present on the make path and absent from the default path's command line; and the hostile listed repository leaving no marker, trust entry or MCP approval under `trust_instances = true`. A `@critical` scenario in `test/functional/features/workspace-make.feature` makes a workspace from a fixture repository holding a setup script that writes a marker, and passes when the run exits 0 and no marker exists. `git diff` against step 2's head shows no change under `cmd/`.

**Dependencies**: Step 2

**Files**: `internal/cli/workspace_make.go`, `internal/cli/workspace_make_test.go`, `internal/workspace/progress.go`, `internal/workspace/apply.go`, `internal/workspace/claude_trust.go`, `internal/workspace/gitproc.go`, `internal/workspace/gitproc_test.go`, `internal/workspace/clone.go`, `internal/workspace/clone_test.go`, `internal/mirror/git.go`, `internal/mirror/gitproc.go`, `test/functional/features/workspace-make.feature`, `test/functional/workspace_make_steps_test.go`

### Step 4: make keeps the workspace when a clone fails

**Goal**: On the make path a failed clone no longer ends the run. Every other clone finishes, the failed repository gets a reason word from a closed set, content is installed for the repositories that cloned, the instance is kept with each failed repository recorded `cloned: false`, the final `niwa.workspace.make/v1` line lists every repository's outcome, and the run exits 7. The kept instance shows in `niwa list`, is removed by `niwa destroy` and is left alone by `niwa reap`. The two `git ls-remote` calls a declared GitHub marketplace reaches also run unattended under the mark, so a make run can't hang on them.

Steps 1 to 3 left in place: `CreateOptions` (`internal/workspace/progress.go`) has `Progress` and `WithholdTrust`; `CreateOutcome` has only `InstanceRoot`. The orchestrator loop in `runPipeline` (`internal/workspace/apply.go`, at the `cloneErr = fmt.Errorf("cloning repo %s: %w", ...)` branch) cancels the fan-out on the first clone error, and the sink's `RepoFinished` is only ever called with `cloned`. `ProgressSink.RepoFinished(name, outcome, reason, detail)` and the JSON sink already carry `reason` and a `detail` passed through `clidoc.Clean`. `runClaimedMake` (`internal/cli/workspace_make.go`) runs under `WithDisposableGit` and `WithUnattendedGit`, with a ten-minute deadline on each clone, and turns any `CreateWith` error into the `failed` refusal with the fixed detail `makeFailureDetail`, then rolls back what the run recorded. `UnattendedEnv(ctx, env)` (`internal/workspace/gitproc.go`) returns the unattended environment when the context carries the mark. `lsRemoteTips` (`internal/workspace/pluginskills.go`) and `defaultResolveLatestStableRelease` (`internal/workspace/workspace_context.go`) start `git ls-remote` with `exec.Command`/`exec.CommandContext` directly, without that environment, and `resolveLatestStableRelease` takes no context. This step adds `KeepGoing` to `CreateOptions` and its `keepGoing` branch to `pipelineOpts` and `runPipeline`, `classifyCloneFailure` in a new `internal/workspace/clone_reason.go`, the narrowed `repoSteps` slice, `CreateOutcome.Failed`, the make command's exit 7, the guide's rows for the clone reasons, and the mark on the two `ls-remote` calls. Every existing caller passes the zero value, and nothing under `cmd/` changes.

**Acceptance Criteria**:

- [ ] With `KeepGoing` set, a clone error neither cancels the other clones nor ends the pipeline: the orchestrator removes the failed repository's partial directory, records `RepoState{URL, Cloned: false}`, calls `RepoFinished(name, "failed", reason, detail)`, and goes on. `CreateWith` saves `.niwa/instance.json` with the failed entries and returns a `CreateOutcome` whose `Failed` names each failed repository with its reason and detail. With `KeepGoing` unset, the first clone error cancels the fan-out and removes the instance exactly as today. `runClaimedMake` passes `KeepGoing: true`.
- [ ] `classifyCloneFailure(err) (reason, detail string)` returns `unreachable`, `network` or `other`, matching git's kept text case-insensitively in the design's order. A table test runs real git against local fixtures and a local HTTP server and pins: a missing local path or `file://` URL, HTTP 401, 403 and 404, and a credential prompt cut off by the unattended mark as `unreachable`; a `.invalid` host and a port with no listener as `network`; a path that isn't a repository as `other`.
- [ ] `detail` is git's last kept line with every `scheme://user[:password]@` cut to `scheme://`, stripped of format characters (`unicode.Cf`), cut to 300 bytes on a rune boundary, and left out when `clidoc.Clean` rejects it. A test with a URL carrying user information shows the user information appears nowhere on either stream. `detail` is display text and never part of the contract; the guide says so. A failure that isn't a clone failure still reaches the refusal only with `makeFailureDetail`.
- [ ] The per-repository loops (content, plugin skills, materializers, setup scripts, trust) run over `repoSteps`, which equals `classified` unless `keepGoing` narrows it to the repositories that cloned; the instance-level steps keep the full classified list. A test runs each per-repository step on an instance with one failed repository, so a loop that still iterates `classified` fails it. `repoSteps` sits beside `classified` with a comment saying which loops use which.
- [ ] `niwa workspace make --json` with one listed repository that fails and one that clones prints the failed repository's `repo-finished` line with `outcome` `failed` and a reason word, the `clone` step finishing `ok`, the `content` step finishing `ok`, and a final `niwa.workspace.make/v1` line whose `repos` lists every repository in the order given, each `{name, group, outcome}` plus `reason` and `detail` for the failure; it exits 7. With no failure it exits 0 as before. Without `--json` the same run exits 7 with the failure on standard error.
- [ ] When every clone fails, the instance is still kept, its state file lists every repository `cloned: false`, the configuration and registry entry stay, and the run exits 7.
- [ ] Any failure other than a clone still rolls the whole make run back as step 2 requires: a test with a clone failure and a content failure in the same run ends in the `failed` refusal, exit 1, and nothing the run created left behind.
- [ ] The kept instance is ordinary: a test shows `niwa list` lists it, `niwa destroy <name>` removes it, and `niwa reap` leaves it.
- [ ] `lsRemoteTips` and the release lookup behind `resolveLatestStableRelease` take the run's context. When it carries the unattended mark, their `git ls-remote` gets `UnattendedEnv`'s environment and the null device as standard input. Without the mark the command is built exactly as today: no disposable process group, no `GIT_TERMINAL_PROMPT`, no change to its environment, so `niwa create`, `niwa apply`, the hook and dispatch run the same command. A test records the environment and standard input the command gets with and without the mark, through the package's existing seam or one added beside it.
- [ ] The program-results guide gains the clone-reason section (`unreachable`, `network`, `other`), says `detail` is display text, documents exit 7 for `workspace make`, and lists `GIT_SSH_COMMAND`, `GIT_SSH` and `core.sshCommand` as the user's own ssh choices that the unattended run leaves alone. `go test ./internal/clidoc/` fails when a reason row is removed or the package and guide disagree.
- [ ] `CreateOptions{}` keeps every caller's behaviour: `niwa create`, `niwa apply`, the instance hook and dispatch still stop on the first clone error and remove the instance, their text output is unchanged, and the create goldens still match. `cmd/niwa/main.go` is unchanged.

**Check**: Hosted CI runs `go test ./internal/workspace/ ./internal/cli/ ./internal/clidoc/` and the functional suite. The new tests show: the classifier's table against real git output; keep-going with one failure and with every clone failing; the `repoSteps` loop test; a clone failure plus a content failure rolled back; the final line's `repos` and exit 7; `niwa list`, `niwa destroy` and `niwa reap` on the kept instance; and the `ls-remote` command's environment and standard input with and without the mark. A `@critical` scenario in `test/functional/features/workspace-make.feature` makes a workspace from one fixture repository and one `file://` URL with nothing there, and passes when the run exits 7, the last line is `niwa.workspace.make/v1` with the missing repository `failed` and `unreachable`, and `niwa list` shows the instance. `git diff` against step 3's head shows no change under `cmd/`.

**Dependencies**: Step 3

**Files**: `internal/workspace/progress.go`, `internal/workspace/apply.go`, `internal/workspace/clone_reason.go` (new), `internal/workspace/clone_reason_test.go` (new), `internal/workspace/apply_test.go`, `internal/workspace/pluginskills.go`, `internal/workspace/workspace_context.go`, `internal/workspace/unattended_test.go`, `internal/cli/workspace_make.go`, `internal/cli/workspace_make_test.go`, `internal/clidoc/page_test.go`, `docs/guides/program-results.md`, `test/functional/features/workspace-make.feature`, `test/functional/workspace_make_steps_test.go`

### Step 5: `niwa workspace retry` clones one failed repository

retry clones only the named repository into a kept workspace, streams its steps, and lists every repository's outcome in its final line.

### Step 6: retry refuses unsafe targets and restores on failure

retry refuses a locked, unknown, already cloned or occupied target, and a failed content step restores the instance files it changed.

## Implementation Sequence

The steps run in order, 1 through 6, in one pull request. Step 3 needs only
step 1's command in principle, but it follows step 2 so the rollback path exists
before unattended runs are tested against hostile repositories. Retry (steps 5
and 6) comes last because it reuses the kept instance step 4 produces.
