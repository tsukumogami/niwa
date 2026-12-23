# work-on extension: niwa

niwa's verification map for shirabe's `/work-on` definition-of-done gate, in prose. The gate
itself reads `verification-map.json` beside this file, at the merge-base with main; this file
says why each command is there. Change the two together. Schema:
`skills/work-on/references/verification-map.md` in the shirabe repo. The default runs when any
changed file matches no entry. It copies the Linux steps of the Test job in
`.github/workflows/test.yml`, which point back here: change both together. Deliberate
differences, and checks PR CI does not run, are marked. Paths that carry behavior where no
command here checks what they do have their own entry at the end, which makes the gate
cannot-verify rather than letting the default pass them; this file is knowingly left to the
default, since halting every map edit would make the map painful to maintain. This file is
`@`-imported on every `/work-on` run, so it stays short; the reasons are in its commit history.

## Verification map

- `**/*.go`, `go.mod`, `go.sum`, `Makefile`, `cmd/**`, `internal/**`, `test/functional/**` ->
  every default command below
- `docs/**` -> all of:
  - `go test ./internal/agentplan/` (pins the generated gap list in `docs/guides/codex-agent.md`;
    the functional suite reads the same region)
  - `go test -count=1 ./internal/cli/` (its repository scan reads every `.md` outside
    `docs/prds` and `docs/designs`, so a guide can fail CI that the line above passes; see
    **Settling a timeout on hosted CI** below)
  - `B=$(git merge-base origin/main HEAD) && git diff --name-only --diff-filter=ACMR "$B" -- :/docs/ | grep -vE "(^|/)(evals|tests)/fixtures/" | xargs -r shirabe validate --visibility=public` (fails when `origin/main` is missing; see below)
  - `shirabe validate --visibility=public --lifecycle . --mode=draft` (not `ready`: an in-flight `/execute` chain keeps its PLAN, which the ready posture rejects)
- `.tsuku-recipes/**` -> `tsuku validate .tsuku-recipes/niwa.toml` (not in PR CI: CI's recipe step installs niwa from main over the network, so it never reads the changed recipe; this checks structure only, so a download or checksum change passes it)
- `.github/**`, `install.sh`, `scripts/**`, `.goreleaser.yaml`, `test/live/**` -> no local check
  exists, so the run stops for a person to check them: no command here checks what these files
  do (`test/live/**` is behind the `live` build tag and needs a real `claude` session) and most
  are not read by PR CI either. The JSON file says this with a command marked
  `unattended: false` (its `false` argv is a placeholder), which the gate never starts. The
  gate then stops before running any other selected command, so a change that touches one of
  these paths and also breaks a Go test finds out about the test only after the person's
  check.

In the JSON file, each command is an argv run with no shell, so the lines above that need one
run under `sh -c`. The Go-file glob is `**.go`, because the gate's `**/*.go` needs a directory
and would miss a `.go` file at the root. A command that exits non-zero is a failed change, not
cannot-verify, including the changed-docs line when `origin/main` is missing. The Go entry
and `default` carry the same command list: change both.

### Default verification command (when a changed file matches no entry; all must pass)

The Linux steps of the Test job in `.github/workflows/test.yml`. Its credentialed
vault step, the tsuku network install and the macOS leg are left out on purpose.

- `go mod tidy -diff` (unlike CI: reports an untidy module without rewriting `go.mod` or `go.sum`)
- `F=$(git ls-files --cached --others --exclude-standard "*.go") && [ -n "$F" ] && out=$(printf "%s\n" "$F" | xargs gofmt -l) && [ -z "$out" ]`
  (unlike CI: checks only the repo's own Go files, tracked or new, because `gofmt -l .` also walks
  gitignored nested worktrees under `.claude/worktrees/`, where another session's unformatted file
  would fail this change; an empty list fails rather than passing over nothing)
- `go vet ./...`
- `go test -race -timeout 30m ./...`
  (see **Settling a timeout on hosted CI** below; unlike CI's Linux "Test (sentinel HOME)" step, which runs this with `HOME` and
  `XDG_STATE_HOME` at two sentinel directories that must not exist afterwards: here they keep
  the developer's values, and the cli and workspace `TestMain`s keep those packages' tests out
  of them. CI also runs it under `umask 0002`; here it runs under the shell's umask.
  `internal/cli` sets umask 022 in its `TestMain` whichever it is, as the functional suite does)
- `H=$(git rev-parse HEAD) && S=$(git status --porcelain) && NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional && [ "$(git rev-parse HEAD)" = "$H" ] && [ "$(git status --porcelain)" = "$S" ]`
  (CI's checkout tripwire around the functional suite; CI also runs the suite under the
  sentinel `HOME` and `XDG_STATE_HOME` and checks them afterwards, which this line doesn't; "another functional test run holds" the
  lock means a run is already going in this checkout: rerun it, the change is not at fault.
  It runs on macOS as well as Linux, and CI runs it on both. The JSON file gives it a
  one-hour deadline, and it and `go test -race` a 1024-process bound.
  Unlike CI, three tags are skipped, for two different reasons. `@codex-live` and
  `@claude-integration` stay out for good: with a Codex login, or a Claude login or
  `ANTHROPIC_API_KEY`, they make real, billed model calls (CI runs neither; the Claude one is
  hand-run with `make test-functional-claude-integration`). `@codex-discovery` is out only because it fails
  wherever Codex is installed: remove it from the list when tsukumogami/niwa#304 is fixed. The
  hermetic `@codex-posture` isn't excluded, but it runs only where the Codex on PATH is codex-cli
  0.147.0 or later; anywhere else, CI's runners included, its steps skip and it still reads as
  passed. See **Settling a timeout on hosted CI** below.)
- `go build -o niwa-test ./cmd/niwa && for shell in bash zsh; do output=$(./niwa-test shell-init "$shell") && [ -n "$output" ] && echo "$output" | grep -q "niwa()" && echo "$output" | grep -q "__complete" || exit 1; done && rm niwa-test`
  (copied as CI has it, including its gap: `niwa()` also matches the generated completion
  functions, so a renamed wrapper still passes this check; fix CI and this line together when
  tsukumogami/niwa#309 is fixed)

### Settling a timeout on hosted CI

`go-test-race`, `docs-cli-scan` and `functional` in the JSON file carry `local_only: true` and a
`hosted` entry naming the `Test (ubuntu-latest)` job of `.github/workflows/test.yml`. `local_only`
keeps the check starting here, because a change can select each one without starting that workflow
(a README, a file under `internal/` that isn't Go, most of `docs/`). `hosted` is for a check that
timed out here: the run may settle it on that job at the same commit instead of ending. If the
workflow never starts, that wait ends in a refusal, not a pass. The route stays
closed when a check failed, when one with no `hosted` entry timed out, or when the run's total time
ran out before every command started. That last run ends blocked whatever these entries say, so
start it again when the machine is less busy.

The hosted job runs the same tests, with these differences:

- `go test` runs with `-timeout 20m` where the local commands have 30, under `umask 0002`, with
  sentinel `HOME` and `XDG_*` directories, and fails rather than skips without zsh. For
  `docs-cli-scan` it also has the race detector, and leaves out `-count=1`, so Go may reuse a
  cached result. It skips `TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` by
  name; both need the niwa binary, and the functional suite runs them, here and there.
- The functional suite runs with no tag filter; the scenarios filtered out here skip there.
- It is Linux. The macOS-only unit tests don't run there, and four scenarios that need `hdiutil`
  skip: "a reap moves a named file into a kept set on another volume", "a kept set on a volume
  attached read-only keeps the unit with nothing moved", "a move that would leave the kept set's
  volume under the free-disk floor keeps the unit with nothing moved" and "niwa reap keeps a clean
  unit whose listed session's job directory is on another device". **So a timeout of `go-test-race`,
  `docs-cli-scan` or `functional` settled on that job isn't complete until the macOS jobs pass at
  the same commit, before the merge.** They start when the pull request leaves draft. They aren't
  required checks, so GitHub doesn't hold the merge for them: this is a rule people follow.
- The runners have no koto, so four tests that run here with koto 0.56.0 or later skip there, and
  `TestReviewClearByCallerKind` uses a fake one. (`TestKotoStore_SessionViewLetsInstalledKotoStatusRun`
  also skips there; it runs here only with koto 0.49.0 up to 0.51.0. A few tests for a git older
  than the runners' skip there too.)
  **Whoever settles a timeout on hosted CI runs those four here, at the same commit, and says so in
  the pull request**; nothing enforces it. Each command exits non-zero unless every test it names ran
  and passed. For `go-test-race`:
  `[ "$(go test -count=1 -v -run '^(TestReviewNeedAgainstKoto|TestReviewFollowup_ClearAgainstKoto|TestNeedClientAgainstKoto|TestSharedWaitItemAgainstKoto)$' ./internal/cli/ ./internal/watch/ | tee /dev/stderr | grep -c '^--- PASS: ')" = 4 ]`
  and for `docs-cli-scan`:
  `[ "$(go test -count=1 -v -run '^(TestReviewNeedAgainstKoto|TestReviewFollowup_ClearAgainstKoto)$' ./internal/cli/ | tee /dev/stderr | grep -c '^--- PASS: ')" = 2 ]`
- The runners have no Codex, so the unit test `TestListAgentMCPServers_RealCodexWritesNoConfig` and
  the `@codex-posture` scenario "a dispatched Codex worker keeps its granted posture across a
  resume" skip there, and here too without a Codex (recent enough, for the scenario). Don't count
  either as covered unless its log shows it ran; say in the pull request where it ran, or that it
  ran nowhere.

`internal/verificationmap` fails when the parts of the workflow that decide what this job runs
change, and when a test named above as skipping there no longer exists; it can't notice a new skip.
A change to the map alone doesn't start the workflow that runs it, so run
`go test ./internal/verificationmap/` after editing either file.
