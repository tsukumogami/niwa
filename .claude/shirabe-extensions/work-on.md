# work-on extension: niwa

niwa's verification map for shirabe's `/work-on` definition-of-done gate, in prose. The gate
itself reads `verification-map.json` beside this file, at the merge-base with main; this file
says why each command is there. Change the two together. Schema:
`skills/work-on/references/verification-map.md` in the shirabe repo. The default runs when any
changed file matches no entry. It copies steps of the Linux jobs in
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
  - `go test -count=1 -timeout 30m ./internal/cli/ -test.tests-from=../../scripts/ci/cli-docs-tests.txt`
    (left to hosted CI, see **Settling a timeout on hosted CI** below; the file lists the package's
    tests that read `docs/`, among them the repository scan, which reads every `.md` outside
    `docs/prds` and `docs/designs`, so a guide can fail CI that the line above passes.
    `scripts/ci/unit-suite.sh` fails when another of the package's tests opens a file there itself;
    it doesn't see what a program the test starts reads. Some other packages' tests read `docs/`
    too, and for a change to `docs/` alone only the hosted job runs those: tsukumogami/niwa#1899)
  - `koto-tests`, described there too
  - `B=$(git merge-base origin/main HEAD) && git diff --name-only --diff-filter=ACMR "$B" -- :/docs/ | grep -vE "(^|/)(evals|tests)/fixtures/" | xargs -r shirabe validate --visibility=public` (fails when `origin/main` is missing; see below)
  - `shirabe validate --visibility=public --lifecycle . --mode=draft` (not `ready`: an in-flight `/execute` chain keeps its PLAN, which the ready posture rejects)
- `.tsuku-recipes/**` -> `tsuku validate .tsuku-recipes/niwa.toml` (not in PR CI: CI's recipe step installs niwa from main over the network, so it never reads the changed recipe; this checks structure only, so a download or checksum change passes it)
- `install.sh` -> `go test -count=1 ./internal/installscript/` (runs the script with a stand-in
  curl in each shell it finds here: a full install from this repository's release URLs, by name
  and piped, and a wrong checksum refused. `-count=1` because Go's test cache doesn't see the script
  a shell opens. Not checked: a real download, the options, `INSTALL_DIR`, `GITHUB_TOKEN`, the zsh
  setup, the env file's shell-init lines, and any OS or architecture but this machine's)
- `.github/**`, `scripts/**`, `.goreleaser.yaml`, `test/live/**` -> no local check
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

The steps of the Linux jobs in `.github/workflows/test.yml`. The credentialed
vault step, the tsuku network install and the macOS leg are left out on purpose.

- `go mod tidy -diff` (unlike CI: reports an untidy module without rewriting `go.mod` or `go.sum`)
- `F=$(git ls-files --cached --others --exclude-standard "*.go") && [ -n "$F" ] && out=$(printf "%s\n" "$F" | xargs gofmt -l) && [ -z "$out" ]`
  (unlike CI: checks only the repo's own Go files, tracked or new, because `gofmt -l .` also walks
  gitignored nested worktrees under `.claude/worktrees/`, where another session's unformatted file
  would fail this change; an empty list fails rather than passing over nothing)
- `go vet ./...`
- `scripts/ci/unit-suite.sh`
  (left to hosted CI, see **Settling a timeout on hosted CI** below; CI's Linux "Test
  (sentinel HOME)" step runs the same script, one part of it in each of four jobs, with `HOME` and `XDG_STATE_HOME` at two sentinel
  directories that must
  not exist afterwards: here they keep the developer's values, and the cli and workspace `TestMain`s
  keep those packages' tests out of them. CI also runs it under `umask 0002`; here it runs under the shell's umask.
  `internal/cli` sets umask 022 in its `TestMain` whichever it is, as the functional suite does)
- `H=$(git rev-parse HEAD) && S=$(git status --porcelain) && NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional && [ "$(git rev-parse HEAD)" = "$H" ] && [ "$(git status --porcelain)" = "$S" ]`
  (left to hosted CI, like the race suite; CI's checkout tripwire, here around the functional suite
  only, in CI around the unit suite too; CI
  also runs the suite under the sentinel `HOME` and `XDG_STATE_HOME` and checks them afterwards,
  which this line doesn't; "another functional test run holds" the lock means a run is already going in this checkout: rerun it, the change is not at fault.
  The target also runs the unit tests behind the `niwa_functional` tag, which `go test ./...` leaves
  out, and on Linux `TestDecidingIsQuick`, which skips under `go test -race`.
  It runs on macOS as well as Linux, and CI runs it on both. The JSON file gives it a
  one-hour deadline and the race suite 2700 seconds (the measurement behind that is in the header
  of `scripts/ci/unit-suite.sh`), and both a 1024-process bound.
  Unlike CI, three tags are skipped, for two different reasons. `@codex-live` and
  `@claude-integration` stay out for good: with a Codex login, or a Claude login or
  `ANTHROPIC_API_KEY`, they make real, billed model calls (CI runs neither; the Claude one is
  hand-run with `make test-functional-claude-integration`). `@codex-discovery` is out only because it fails
  wherever Codex is installed: remove it from the list when tsukumogami/niwa#304 is fixed. The
  hermetic `@codex-posture` isn't excluded, but it runs only where the Codex on PATH is codex-cli
  0.147.0 or later; anywhere else, CI's runners included, its steps skip and it still reads as
  passed. See **Settling a timeout on hosted CI** below.)
- `koto-tests`: the four tests that need koto, which skip in CI (see **Settling a timeout on hosted
  CI** below)
- `(go build -o niwa-test ./cmd/niwa && H=$(mktemp -d /tmp/niwa-shell-init.XXXXXX) && trap 'rm -rf "$H" niwa-test' EXIT && trap 'exit 1' HUP INT TERM && for shell in bash zsh; do output=$(env -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u CLAUDE_CONFIG_DIR HOME="$H" ./niwa-test shell-init "$shell") && [ -n "$output" ] && echo "$output" | grep -q "niwa()" && echo "$output" | grep -q "__complete" || exit 1; done)`
  (unlike CI: the built niwa gets a temporary `HOME` and none of the caller's `XDG_CONFIG_HOME`,
  `XDG_STATE_HOME` and `CLAUDE_CONFIG_DIR`, because almost any niwa command can start a session
  watcher when its `HOME` has a session marked as watched and no watcher is running. Here that
  would be the build under test, still running after the check. The folder and `niwa-test` are
  removed when the check passes, fails or is stopped with HUP, INT or TERM. The folder is below
  `/tmp`, not `TMPDIR`, because niwa behaves differently below a `.claude` or `.niwa` folder, and
  the outer parentheses keep a pasted line from changing your shell's traps or closing it. The
  three tests of the output are CI's, including their gap: `niwa()` also matches the generated
  completion functions, so a renamed wrapper still passes this check; fix CI and this line together
  when tsukumogami/niwa#309 is fixed)

### Settling a timeout on hosted CI

`go-test-race`, `docs-cli-scan` and `functional` name the `Test (ubuntu-latest)` job of
`.github/workflows/test.yml` as `hosted`, and a run leaves them to that job from the start: it runs
here only the selected checks no hosted job covers. That's safe because every change that selects
one of the three starts the workflow. Its pull request filter starts on every file except the ones
it names with `!`; the lines after those put some back, every `.go` file among them.
`internal/verificationmap` fails when a file it leaves out could select a check left to the job.

That job runs no suite itself. It needs the Linux jobs that do, `Test (Linux unit, ...)` and
`Test (Linux functional)`, and `Test (Linux checks)`, and passes only when they all passed. "The
hosted job" below means it together with those, and their logs are the ones to read. When one of them
fails or is cancelled, GitHub skips `Test (ubuntu-latest)`. Skipped is not passed: look at the
jobs it needs.

They run here too when:

- the change touches a path that shirabe's `review-level-rules.tsv` puts in its ci or security
  class: `.claude/**`, `Makefile`, or a name such as `*secret*`, `*token*`, `*credential*` or
  `release*`;
- the run has `--verification=local`, or is a plan step on a shared branch
  (tsukumogami/shirabe#2097);
- the pull request still shows no checks ten minutes after the run first looked, so nothing ran
  there.

A change that touches `.github/**`, `scripts/**`, `.goreleaser.yaml` or `test/live/**`
stops for a person, and the run starts nothing here. That person runs the selected checks no hosted
job covers, `koto-tests` among them. The three can rest on the hosted job, unless the change touches
`.github/**` or the pull request's base isn't main; then they run here too.

A run reads the map at its merge base, so a branch gets a new placement only after it merges main.
The workflow starts only for a pull request into main: for any other base, run with
`--verification=local`, or the three may run nowhere. Changing the base to main later doesn't start
it either, until the next push.

When one of the three runs here and times out, the run may settle it on the hosted job at the same
commit instead of ending: submit `verification_status: hosted_of_record`, with a public reason in
`detail`. `rerun`, also with a reason, starts the suite again here (at most two per commit and merge
base). When the workflow won't start for the pull request, as when its base isn't main, submit
`rerun`: the hosted route would wait two hours for a job that isn't there, then fail.

The route stays closed when a check is recorded as failed, when one with no `hosted` entry timed
out, when the change touches `.github/` or the JSON file, or when the run's total time ran out
before every command started. In that last case the run ends blocked whatever these entries say;
start it again when the machine is less busy.

People follow these rules; nothing enforces them. The first is for whoever settles a timeout there,
the others for every pull request that leaves one of the three to the hosted job:

1. **Search the timed-out check's log for a failure first**, since a check stopped at its limit is
   recorded as timed out even when a test in it had failed:
   `grep -nE '^(FAIL| *--- FAIL| +suite\.go:[0-9]+: |::error::)' <log>`
   The log is `${XDG_STATE_HOME:-$HOME/.local/state}/shirabe/verification/<run>/<commit>/attempts/<n>/<i>-<check>.log`:
   `<run>` is the run's koto session, `<n>` the attempt (the highest is the newest), `<i>` the
   check's place in the list, counted from 0, as in `4-functional.log`. Only a run's ten newest commits are kept.
   A match is a failure, so don't settle it. `::error::` is how `scripts/ci/unit-suite.sh` reports
   its own. The `suite.go` pattern is the error godog prints under a failed scenario; `--- FAIL` for one comes only when the whole suite ends. A bare `FAIL` won't do:
   passing `functional` logs contain it in step text. No match clears only what the log shows: the
   scenarios `functional` finished, and for `go-test-race` the packages listed and the parts of
   `internal/cli` whose tests are listed as finished: `go test` without `-v` holds a package's
   output until it finishes, and the script prints a part only once that part has ended, or all
   three thirds when they run side by side. `docs-cli-scan` is one package, so its log
   clears nothing. A failure in the rest that only macOS shows is caught only by rule 2.
2. **Wait for the macOS jobs to pass at the same commit before the merge, reading them by name**:
   `Test (macOS unit, ...)` and `Test (macOS functional, ... of 4)`. They start when the pull
   request leaves draft. They aren't required checks, and neither is `Test (ubuntu-latest)`, so read
   that one by name too. The Linux jobs don't run the macOS-only unit tests, and skip the unit
   tests that need `lsof`, a case-insensitive disk or a second spelling of a path. They also skip
   four scenarios that need `hdiutil`: "a reap moves a named file into a kept set on another
   volume", "a kept set on a volume attached read-only keeps the unit with nothing moved", "a move
   that would leave the kept set's volume under the free-disk floor keeps the unit with nothing
   moved" and "niwa reap keeps a clean unit whose listed session's job directory is on another
   device".
3. **Don't merge on the hosted job alone when `koto-tests` didn't pass here.** The runners have no
   koto, so four tests skip there: `TestReviewNeedAgainstKoto` and
   `TestReviewFollowup_ClearAgainstKoto` in `internal/cli`, and `TestNeedClientAgainstKoto` and
   `TestSharedWaitItemAgainstKoto` in `internal/watch`. `koto-tests` runs just those four. It's
   `local_only` and is selected wherever `go-test-race` or `docs-cli-scan` is. It needs koto 0.56.0
   or later: it fails unless all four ran and passed with no subtest skipped, and says so when koto
   is missing or too old.
4. **Say in the pull request where the two Codex tests ran, or that they ran nowhere**, when the
   change touches what niwa does with Codex, or the init, create, dispatch or resume code the second
   one goes through. The runners have no Codex, so the unit test
   `TestListAgentMCPServers_RealCodexWritesNoConfig` and the `@codex-posture` scenario "a dispatched
   Codex worker keeps its granted posture across a resume" skip there. On a machine with Codex,
   `go-test-race` runs the first and `functional` the second. So a change left to
   the hosted job runs them nowhere unless someone runs them by hand. Either can skip here too, so
   only a log that shows it passed, with no `skipped:` line for it, counts:
   - The scenario needs two lines, `--- PASS: TestFeatures/a_dispatched_Codex_worker_...` and, from
     the list the suite prints at its end, `exempt: features/codex-agent.feature: "a dispatched Codex
     worker keeps its granted posture across a resume": ran: ...`. The first alone shows nothing:
     godog prints `--- PASS` for a skipped scenario too. The second then has `skipped:` where `ran:`
     would be, and it starts with `exempt:`, so a search for lines that start with `skipped:` misses it.
   - The unit test's result isn't in the log of `go-test-race` or the hosted job, which name neither
     a passing test nor a skipped one as such. Run it by name,
     `go test -count=1 -v -run '^TestListAgentMCPServers_RealCodexWritesNoConfig$' ./internal/cli/`,
     and look for `--- PASS:`; a skipped one has `--- SKIP:`.

The other differences: `scripts/ci/unit-suite.sh`, which the hosted job and `go-test-race` both
run, makes five `go test` runs, all of them here and one or two in each hosted job: every package but `internal/cli`, then `internal/cli`'s tests that
read `docs/`, then the rest of its tests in three parts. Here those three run side by side when the
script may use eight processors or more, and in turn below that; on hosted CI each has a job of its
own, and the first also runs the tests that read `docs/`. The script fails before any
test runs unless each package and each `internal/cli` test is in exactly one run. A part gets
its test names in a file, through that package's test flag `-test.tests-from`, and fails when the tests
that finished aren't the ones in it. Each run has `-timeout 20m` and leaves out
`-count=1`, so in the first one Go may reuse a cached result. `docs-cli-scan` has 30 minutes and
`-count=1`, and runs its tests without the race detector, which they run under in the hosted job. The step gives the script a umask
and an environment of its own: it fails, rather than skips, without zsh, and uses
sentinel `HOME` and `XDG_*` directories. The script skips `TestFeatures` and `TestDispatchAuthorityRefusalExitsNonZeroDirect` by name, because the functional
suite runs them. That suite has no tag filter there; the scenarios filtered out here skip.
`TestReviewClearByCallerKind` uses a fake koto there, and `koto-tests` doesn't run it, so it meets a
real koto only when `go-test-race` runs here.
`TestKotoStore_SessionViewLetsInstalledKotoStatusRun` (koto 0.49.0 up to 0.51.0) and a few tests for
an older git skip there.

`internal/verificationmap` fails when the job, the jobs it needs, their trigger, the steps that run these suites or the
scripts that decide what the unit step runs change, when a part of the unit suite has no job or two,
when the job doesn't need one of the Linux jobs, when another job of the workflow could show up
as `Test (ubuntu-latest)` too, when the workflow gets a top-level key it doesn't have today
(`defaults`, in any spelling), when the macOS functional job no longer runs
`make test-functional`, when the workflow's path filter could leave out
a path that selects one of the three, when `koto-tests` isn't selected beside them, and when a test named above as skipping there no longer
exists. It also runs three of the Makefile's targets with a stand-in `go`: `test-functional`
has to run the tagged unit tests, on Linux check the deciding time, and run the suite, and fail when
any of them does; `test-tagged` and `test-deciding-time` have to fail when a test of theirs skips or
doesn't run. It runs the map's shell-init command with a stand-in `go` and niwa: the caller's `HOME`
and the three variables must not reach niwa, each bad output must fail it, nothing may be left
behind, and this file must show the same command. It checks nothing else in the
Makefile, nor what the jobs' setup steps do, and can't notice a unit test
that newly skips (the functional suite itself fails in CI on a skip it doesn't declare). A change to
either of these two files, to the workflow or to `scripts/ci/**` starts the workflow, which runs it.
