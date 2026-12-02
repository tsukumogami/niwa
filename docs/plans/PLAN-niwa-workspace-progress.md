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

git never prompts on the make path, nothing from a listed repository runs, and no agent trust entry or MCP approval is written.

### Step 4: make keeps the workspace when a clone fails

A failed clone is reported with a reason word while the others finish, the run exits 7, and the kept instance shows in `niwa list` and is removed by `niwa destroy`.

### Step 5: `niwa workspace retry` clones one failed repository

retry clones only the named repository into a kept workspace, streams its steps, and lists every repository's outcome in its final line.

### Step 6: retry refuses unsafe targets and restores on failure

retry refuses a locked, unknown, already cloned or occupied target, and a failed content step restores the instance files it changed.

## Implementation Sequence

The steps run in order, 1 through 6, in one pull request. Step 3 needs only
step 1's command in principle, but it follows step 2 so the rollback path exists
before unattended runs are tested against hostile repositories. Retry (steps 5
and 6) comes last because it reuses the kept instance step 4 produces.
