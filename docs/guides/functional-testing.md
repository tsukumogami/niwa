# Functional Testing

The functional test suite (`test/functional/`) runs the compiled `niwa`
binary end-to-end using [godog](https://github.com/cucumber/godog)
(Cucumber-style BDD). These tests catch integration regressions that unit
tests cannot: command wiring, config parsing across the full stack, and
behaviours that depend on git, the filesystem, and the process environment
acting together.

## When to add a functional test

Add a `@critical` scenario whenever you ship a user-facing CLI command
or fix a regression in the init → create → apply workflow. Unit tests
verify correctness of individual functions; functional tests verify
that the CLI behaves correctly when invoked as a black box.

Rule of thumb: if you had to manually run `niwa <command>` to verify
your change works, write a scenario so the next person doesn't have to.

## Running the tests

```
make test-functional          # full suite
make test-functional-critical # only @critical scenarios (faster)
```

Both targets build the binary first. Set `NIWA_TEST_BINARY`, and
`NIWA_TEST_TAGS` or `NIWA_TEST_PATHS` (see "Picking scenarios" below), to run
the suite directly with `go test` if needed.

`make test-functional` first runs `make test-tagged`'s check: the unit tests in
files built only with the `niwa_functional` tag (`//go:build niwa_functional`),
which `go test ./...` leaves out. This is where CI runs them, on Linux and
macOS. Give such a test a name that starts with `TestFunctional_`, and list its
package in the Makefile's `TAGGED_TEST_PACKAGES`; a guard in
`internal/testhook` fails under plain `go test` for one that misses either, or
whose build line no hosted runner meets. The check fails unless every tagged
test ran and passed, so one that skips fails it too, a subtest
included.

On Linux, `make test-functional` then makes the same check as
`make test-deciding-time`: how long the session watcher takes to decide,
without the race detector that CI's unit tests run under. The suite runs
whether or not these two pass, and the target then fails if any of the three
did, naming which.

On a pull request the Linux run is the job `Test (Linux functional)`. The check
`Test (ubuntu-latest)` runs nothing itself: it passes when every job named
`Test (Linux ...)` passed. While it's missing from the list, the run isn't
finished, or the change touches only paths that don't start `test.yml`. When it
shows as skipped, one of those jobs didn't pass, so look at them. Neither is a
pass. Don't make any of these a required status check: GitHub would take a
skipped `Test (ubuntu-latest)` for a passed one, and a change that doesn't start
`test.yml` would wait forever for the `Test (Linux ...)` jobs.

Two tests run the niwa binary: `TestFeatures` and
`TestDispatchAuthorityRefusalExitsNonZeroDirect`. With `NIWA_TEST_BINARY`
unset they can't run a scenario, and what they do depends on where they run.
When `CI` or `GITHUB_ACTIONS` is set they fail with `no functional scenario
ran`, naming `make test-functional`, so a CI command can't pass as though the
suite had run. Anywhere else they skip with `functional suite not run:
NIWA_TEST_BINARY unset`, so `go test ./...` on a developer machine stays green
and `go test -v` says plainly that the suite didn't run. There's no variable
that turns the CI failure off.

A CI command that runs the package without the binary leaves the two tests
out by name and echoes the not-run line itself, since `go test` hides a
passing package's output:

```
go test -skip '^(TestFeatures|TestDispatchAuthorityRefusalExitsNonZeroDirect)$' ./...
```

The Linux and macOS unit steps in `.github/workflows/test.yml` and the unit
step of `make test-authority` do this; the functional jobs run the two tests
with the binary. A new test that runs the binary should get it through
`functionalBinary(t)` and be added to those `-skip` patterns. The Linux step's
command is also the `runs` line of two rows in
`.claude/shirabe-extensions/verification-map.json`, and
`internal/verificationmap` pins it, so change all three together.

### Picking scenarios

`NIWA_TEST_TAGS` takes a godog tag expression such as `@critical`.
`NIWA_TEST_PATHS` takes feature files, relative to `test/functional/`, joined
with `:`. Any file can carry a line number after it, which runs only the
scenario at that line:

```
make build-test
NIWA_TEST_BINARY=$PWD/niwa-test \
NIWA_TEST_PATHS=features/install-integration.feature:26 \
go test -v -run TestFeatures ./test/functional/
```

Because the list and the line share the separator, a segment made only of
digits is read as the line of the file before it.
`features/a.feature:12:features/b.feature` runs the scenario at line 12 of
`a.feature` and all of `b.feature`. The lists the Makefile targets and the
macOS functional shards pass have no lines, so they split exactly as they
always have. Three forms are refused before any scenario runs, with a
`TestFeatures` failure that quotes the value: an empty entry (`a::b`, or a
leading or trailing `:`), a line with no file before it (`12:a.feature`), and
two lines in a row (`a.feature:12:34`).

A run whose paths and tags select no scenario at all fails with `no scenario
selected`, followed by the filters it was given, exactly as given:

```
no scenario selected: NIWA_TEST_TAGS='@critcal' NIWA_TEST_PATHS='features/install-integration.feature'
```

A variable that is unset or empty is left out. godog on its own passes a run
that selects nothing, so a misspelt tag or a line that holds no scenario would
otherwise look like a green suite.

### The live Claude scenario is hand-run

One scenario in `workspace-imports.feature`, tagged `@claude-integration`,
checks that a real Claude Code session loads the workspace context niwa
writes. No CI job runs it, so a green check says nothing about it. Run it by
hand when you change how the context files or their imports are written:

```
make test-functional-claude-integration
```

It needs the `claude` CLI on `PATH`, and either that CLI's own login or
`ANTHROPIC_API_KEY` in your environment. It starts two real sessions, which are
billed. If the CLI is missing the target fails with `required exempt scenario
did not run`; if the CLI has no login and no key, the sessions give no answer
and the scenario fails. The target also fails when `CI` or `GITHUB_ACTIONS` is
set. A plain `make test-functional` also runs the scenario
on a machine with `claude` on `PATH`, and skips it on one without.

What CI does check is the part niwa controls. `TestApplyCharacterization` in
`internal/workspace` creates an instance and pins the path and content of
`.claude/rules/workspace-imports.md` and of each file it imports. It doesn't
show that Claude Code loads them.

### The stock host containers are hand-run

Whether a job directory's group is private depends on the host's own account
files, which a scenario can't change on the machine it runs on.
`TestStockHostRemoval` builds three Ubuntu images and removes a finished,
made-up session in each, as an account whose umask is 002: Ubuntu as installed,
with sssd's packages and no domain set up, and with an entry in `/etc/userdb`,
where the session has to stay. No CI job runs it. Run it by hand when you
change `internal/privategroup` or the check before `claude rm`:

```
NIWA_STOCK_HOST_TEST=1 go test -count=1 -run '^TestStockHostRemoval$' ./test/functional/
```

It needs docker and, the first time, the network to build the images
`niwa-stock-host-test:*`, which stay on the machine. The containers have no
network and are removed at the end; set `NIWA_STOCK_HOST_NAME` to start their
names with a word of your own on a shared host. The scenarios are in
`test/functional/stockhost/removal.feature`, outside `features/`, so no other
run selects them.

### What a run reports

The suite runs godog in strict mode, so an undefined or pending step fails
its scenario. After the scenarios finish, `TestFeatures` prints two records to
standard output, unindented so `grep '^exempt:'` and `grep '^skipped:'` find
them in a `-v` log, and then fails on any problem the records found.

The exemption record has one `exempt:` line for each entry of the
`exemptions` table in `run_record_test.go`. The table lists the five
scenarios that need a live agent (the codex CLI and a Codex login, or the
claude CLI) and may not run on a host without one. Each line gives the
feature, the scenario, what became of it (`ran`, `skipped`, `pending` or `not
selected`) and the table's reason, which ends in `runs in:` and the CI job
that runs it, or `none`. `TestExemptionsHoldExactlyFive` pins the table at
five entries: adding one is a decision, not a way to make a run pass. An
exempt scenario can be made mandatory for one command. The hand-run Claude
target sets `NIWA_TEST_REQUIRE_CLAUDE=1`, and with it set the claude scenario
fails the run unless it ran.

The skip record has one `skipped:` line for each reason any other scenario
skipped for. A skip that the `expectedSkips` table declares for this
operating system, with the same reason text, ends in `(expected on
<goos>)`; any other ends in `(not declared)`. With `CI` or `GITHUB_ACTIONS`
set, an undeclared skip fails the run, so a gate that starts skipping on a
CI runner where it used to run can't pass quietly. Outside CI the line is
printed and nothing fails. A full run, with neither `NIWA_TEST_PATHS` nor
`NIWA_TEST_TAGS` set, also fails on an `exemptions` or `expectedSkips` entry
whose scenario no longer exists.

A step that can't run on this host skips its scenario with `skipBecause`:

```go
if _, err := exec.LookPath("hdiutil"); err != nil {
    return skipBecause("no hdiutil on this host, so no other filesystem can be attached without root")
}
```

Pass a string literal saying what's missing. The reason is printed and
matched against `expectedSkips` word for word, so it must never carry a
probe's output or an environment value. A skip that CI runners are meant to
hit needs an `expectedSkips` entry for each operating system it skips on.

## Structure

```
test/functional/
  features/            # Gherkin .feature files — one file per area
  suite_test.go        # TestMain, godog entry point, Before hook, step registration
  steps_test.go        # step implementations
  localrepo_test.go    # localGitServer — offline bare-repo test helper
  gitfixture_test.go   # the only place the fixture shells out to git
```

### The sandbox

`TestMain` allocates one sandbox root per test process with
`os.MkdirTemp("", "niwa-func-")`, and the Before hook carves a fresh
`scenario-*` directory out of it for each scenario. Nothing is ever wiped and
nothing lives at a predictable path, so two suites running at once can't see —
or delete — each other's files.

Everything a scenario touches is a child of its own sandbox:

- `homeDir` — sandboxed `$HOME` (holds `.config/niwa/`, `.bashrc`, etc.)
- `tmpDir` — sandboxed `$TMPDIR`
- `workspaceRoot` — where `niwa init` is run from and where instances land
- `gitserver/` — the bare repos `localGitServer` serves over `file://`

The sandbox root lives under the system temp dir, never inside the checkout.
That keeps `CheckInitConflicts` quiet on a developer machine whose repo has a
niwa workspace ancestor, and — more to the point — it means a scenario can't
write into, or delete out of, the working tree it was built from. `TestMain`
asserts at startup that no ancestor of the sandbox root contains a `.git`, and
refuses to run if one does.

The binary runs with `HOME`, `XDG_CONFIG_HOME`, and `TMPDIR` all pointing
into the sandbox so nothing leaks between scenarios or into real state. One
read doesn't follow `HOME`: niwa looks for the agent's own session records
under the home the user database names. A scenario about a session the agent
continued under a new id has to run `niwa looks for Claude Code's session
records under the scenario's home` before its dispatch. That step sets
`NIWA_TEST_CALLER_RECORDS_HOME`, which only the `niwa_functional` build reads
(`testhook.CallerRecordsHome`), and which must name an existing directory by its
absolute path.

Every scenario starts with a machine config that holds a launch floor of 1 GiB
(`[global.admission] disk_floor_gib = 1`), so the free-disk check stays live in
every scenario but no runner's disk falls under it. Without it a runner with
less than 15 GiB free would refuse every dispatch and create. The steps that
add to the machine config (`the niwa machine config global table contains`,
`the host config declares global settings`, and the two that register a
workspace or a personal overlay) merge into the file as TOML, so a scenario's
own `admission.disk_floor_gib` replaces the seed rather than defining it twice.
`the niwa machine config is replaced with` writes the body verbatim, so a
scenario that replaces the file and then launches must carry
`[global.admission]` with `disk_floor_gib = 1` in its body. A scenario that
tests a workspace floor clears the seed with `the niwa machine config sets no
launch floor`, because the machine floor outranks the workspace floor.

The sandbox root is removed when the process exits. Set
`NIWA_TEST_KEEP_SANDBOX=1` to keep it instead — the path is printed to stderr
at the end of the run, and the After hook prints the sandbox of each scenario
that failed.

The Makefile's `test-functional*` and `test-install` targets take a `flock` on
`.functional-test.lock` so a second run in the same checkout fails fast rather
than interleaving. (`flock` is util-linux; where it's absent the targets run
unguarded, which is safe on its own since each process gets its own sandbox.)

### Shelling out to git

Fixture code calls git through the helpers in `gitfixture_test.go` —
`fixtureGit`, `fixtureGitWorkTree`, `fixtureGitCommit`, `fixtureGitBare` — and
never through `exec.Command("git", ...)` directly.

The reason is that neither `git -C <dir>` nor `cmd.Dir` bounds anything. Both
only tell git where to *start* looking for a repository; if that directory has
been removed, or was never a repository, git keeps walking up until it finds
one. In a fixture that runs `git add -A`, `git commit`, and `git push`, the
repository it eventually finds is the checkout you're working in. That has
happened here: a suite committed a developer's working tree onto `main` and
pushed it.

The helpers refuse to run outside the process sandbox, set
`GIT_CEILING_DIRECTORIES` so discovery can't climb past it, and pin `GIT_DIR`
(plus `GIT_WORK_TREE`, where there is one) for commands that operate on an
ambient repository. They also point `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM`
at `/dev/null` so whoever's running the suite can't change its behaviour from
their `~/.gitconfig`. A plain `exec.Command("git", ...)` in a new step gets
none of that and reopens the hole.

## Testing commands that need a remote

Use `localGitServer` to create real bare git repos as fake remotes:

```go
// In a step function:
url, err := s.gitServer.ConfigRepo("myws", tomlContent)
// url is now file:///path/to/myws.git
```

Three helpers:

| Method | Creates | Use for |
|--------|---------|---------|
| `Repo(name)` | empty bare repo | source repos to clone |
| `ConfigRepo(name, toml)` | bare repo with `workspace.toml` | `niwa init --from` target |
| `OverlayRepo(name, toml)` | bare repo with `workspace-overlay.toml` | convention overlay discovery |

Store URLs in state via `s.repoURLs[name] = url`. Reference them in
workspace.toml bodies using the `{repo:<name>}` placeholder — the
`aConfigRepoExistsWithBody` step interpolates these before creating
the config repo.

### Convention overlay discovery

`DeriveOverlayURL` supports `file://` URLs, so the convention overlay
path (config repo → `<name>-overlay` repo) works in tests without any
special setup: create a `ConfigRepo("myws", ...)` and an
`OverlayRepo("myws-overlay", ...)`, then run `niwa init --from <myws URL>`.
`niwa init` will discover and clone the overlay automatically.

### Testing the GitHub tarball + ETag path

`localGitServer` covers any non-GitHub-specific behavior because it
serves real `file://` git repos. For tests that need to exercise the
GitHub-specific code paths (REST tarball endpoint, `If-None-Match`
ETag drift checks, `Accept: application/vnd.github.sha` HEAD
requests, 301 rename redirects), use `tarballFakeServer` instead.

`tarballFakeServer` wraps `httptest.NewServer` to mimic the GitHub
REST API endpoints `internal/github/fetch.go` consumes. Configure
responses per `(owner, repo, ref)` tuple:

```go
srv := newTarballFakeServer()
defer srv.Close()
srv.SetTarball("org", "repo", "HEAD", map[string]string{
    "wrap/":               "",
    "wrap/workspace.toml": `name = "demo"`,
})
srv.SetCommit("org", "repo", "HEAD", "1234567890abcdef...")
```

Wire it into the niwa binary by setting `NIWA_GITHUB_API_URL` to the
server's URL before the niwa subprocess starts. The fake answers on plain
http at a loopback address, which only the `niwa_functional` build accepts
(`testhook.ReleaseAPIURLAcceptsLoopbackHTTP`); a release build refuses it.
The removal path's pull request checks (`niwa destroy`'s lookups and the
worktree branch proof) read it only in the `niwa_functional` build, through
`testhook.RemovalGitHubAPIURL`; a release build always asks
`https://api.github.com` there. The fake records every request so tests can
assert "the second apply made zero tarball requests" or "the If-None-Match
header was sent." See
`test/functional/tarball_fake_server.go` and the integration test
in `tarball_fake_server_test.go` for the API.

## Anatomy of a @critical scenario

```gherkin
@critical
Scenario: brief description of what regresses if this breaks
  Given a clean niwa environment
  And a local git server is set up
  And a source repo "myapp" exists
  And a config repo "myws" exists with body:
    """
    [workspace]
    name = "myws"

    [groups.tools]

    [repos.myapp]
    url = "{repo:myapp}"
    group = "tools"
    """
  When I run niwa init from config repo "myws"
  Then the exit code is 0
  When I run "niwa create myws"
  Then the exit code is 0
  And the instance "myws" exists
  And the repo "tools/myapp" exists in instance "myws"
```

Key points:
- `a local git server is set up` — no-op step; makes the scenario readable
- Source repos must be defined before the config repo that references them
  (URL interpolation only substitutes already-stored URLs)
- Groups used by explicit repos must be declared in `[groups.<name>]`
- `the instance "<name>" exists` checks `workspaceRoot/<name>/`
- `the repo "<group>/<repo>" exists in instance "<name>"` checks
  `workspaceRoot/<name>/<group>/<repo>/`

## Adding a new step

1. Implement the function in `steps_test.go`
2. Register it in `initializeScenario` in `suite_test.go`
3. Keep step functions short — delegate to helpers, not the other way around

## Testing the worktree commands

Worktree-lifecycle scenarios live in `features/worktree.feature` (create,
apply, destroy, list) and `features/session_attach.feature` (attach, detach,
the deprecation-alias notice). They drive the compiled binary against a real
git repo cloned into a sandbox instance, so they cover the actual `git worktree
add`, content install, and branch-deletion paths.

The attach scenarios that need a real Claude Code transcript gate on `claude`
being on PATH; without it they skip rather than fail, so `@critical` CI stays
fast and offline.

For the user-facing description of the command surface, see
[worktree.md](worktree.md).
