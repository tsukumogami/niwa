---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-session-export.md
milestone: "niwa-session-export"
step_count: 9
---

# PLAN: niwa-session-export

## Status

Active

## Scope Summary

niwa gains two importable packages, the module root and `formats`, with a
compatibility promise for exactly those import paths. A Go program outside
niwa's repository can list a workspace's sessions and launch records, ask the
removal verdict for an instance, read the authority a session holds, take the
instance lock niwa's own commands take, and learn its own standing, with the
same answers the commands give. Two checks come with it: one builds the
outside program as it stood at the last release against each change and
compares the exported names, refusing a break unless it is declared and
carried in the release notes; the other holds what niwa writes for each
published format to the published definition of its version.

The requirements and their acceptance criteria are in
`docs/prds/PRD-niwa-session-export.md`; the approach is in
`docs/designs/DESIGN-niwa-session-export.md`. Everything under `test/` is
outside the promise and outside this plan.

## Decomposition Strategy

Walking skeleton. Step 1 gets one answer, the sessions listing, from a
program in a module of its own through the niwa module, on a fixture
workspace holding a running and a stopped session, and runs both new checks
on it in their thinnest form: the compatibility command builds the outside
program against the checkout and reports that no earlier release holds one,
and the format check validates the session-state file niwa writes against
its published definition. Each later step adds one behaviour to that path:
the lock and the verdict, authority and launch records, the caller's
standing, the refusal of an undeclared break, the release-notes gate, the
remaining formats and their failure cases, the did-not-run rule, and the
guide. The engines move out of the command package in the step whose
behaviour first needs them, each move checked against the commands' recorded
output, and tests and guide text land with the behaviour they cover.

Steps 1 and 2 are detailed. The plan's owner details each later step after
the one before it reaches its terminal.

## Steps

### Step 1: an outside program lists a workspace's sessions through the niwa module and gets what niwa sessions --json prints

**Goal**: A Go program in a module of its own, outside niwa's packages, calls the exported sessions listing on a fixture workspace holding a running and a stopped session and prints the document `niwa sessions --json` prints for it; the compatibility command builds that program against the checkout and the format check validates the session-state file niwa writes; the new workflow runs the first and niwa's test jobs run the second.

**Acceptance Criteria**:

- [ ] On a fixture workspace that is the only registered one and holds a running and a stopped dispatched session in separate instances, the outside program, given the workspace root, prints output byte for byte equal to what `niwa sessions --json` prints, with both sessions listed, and exits 0.
- [ ] On the same fixture, `niwa sessions --json`, `niwa authority check --json` and `niwa reap --verdict-only --json` print and exit as recorded before the sessions listing left the command package (times, process ids and temporary paths replaced by placeholders), and `go test ./...` passes with no expected command output changed.
- [ ] `go run ./compat/check compatibility`, with `CI=true` and no earlier release holding an outside program, builds and vets the checkout's outside program for `linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64` with no `replace` directive, prints `compat-consumer-build: did not run: no-earlier-release` and exits 0 because that pair is on the committed list of declared cases. A compile error in the outside program makes it exit non-zero.
- [ ] With that pair taken off the declared list, the same command prints the same line and exits non-zero when `CI` is set, and exits 0 when `CI` is unset.
- [ ] The outside program builds with `CGO_ENABLED=0`, and a test passes only when the modules its build compiles packages from are all on the committed allowed list and niwa's command package is not compiled. Importing a module outside the list into the listing's code makes that test fail and name the module.
- [ ] When the fixture's session records can't be read, the outside program's standard error stays empty, its standard output holds only the document it wrote itself, and the warning `niwa sessions --json` prints to standard error comes back to the program in the result's warnings.
- [ ] The format check has niwa's own writer produce a session-state file for a dispatched session, and the file passes against the published definition of the version it states, which the definitions index lists as written.
- [ ] Given a copy of that file with one required member removed, the format check's validation fails and names the format, the version and the member.
- [ ] A pull request shows a library checks run that fetches full history and tags and runs the compatibility command, with no step under a condition, and a failure turns the run red; the same pull request's test jobs run the format check's tests, and a failure there turns them red.
- [ ] niwa's guides include a library page that names the one call that exists so far (the sessions listing), how to run the two checks, and what the compatibility and format checks do not yet cover.

**Check**: Run `go test -count=1 -v -run OutsideProgramSessions ./...` and see the test run, not skip: it builds the fixture workspace, builds the outside program against the checkout, runs that program and `niwa sessions --json` on the unchanged fixture, and reports the two outputs equal byte for byte. Then run `CI=true go run ./compat/check compatibility` and see the outside program build against the checkout, the line `compat-consumer-build: did not run: no-earlier-release` saying the comparison with the last release did not run because no earlier release holds an outside program, and exit status 0. Then run `go test -count=1 -v ./internal/formatcheck/` and see the session-state file niwa wrote pass against its definition and the copy with a required member removed rejected.

**Dependencies**: None

**Files**: `compat/check/`, `compat/consumer/`, `compat/did-not-run.txt`, `internal/checkrun/`, `internal/enginebase/`, `internal/sessionlist/`, `internal/cli/`, `internal/formatdef/`, `internal/formatcheck/`, `formats/`, `sessions.go`, `.github/workflows/library-checks.yml`, `docs/guides/library.md`

### Step 2: the outside program takes an instance's lock and prints its removal verdict, and is refused by name while niwa resume holds the instance

**Goal**: The outside program takes the lock niwa's own commands take on one instance, asks the removal verdict under it and prints what `niwa reap --verdict-only --json` prints. While `niwa resume` holds the instance, the attempt is refused with an error naming the holder.

**Acceptance Criteria**:

- [ ] On the fixture workspace, for the instance niwa keeps and for the instance niwa would remove, the outside program's verdict output, asked while it holds that instance's lock, is byte for byte what `niwa reap --verdict-only --json <instance>` prints when no one holds the lock.
- [ ] For each fixture instance, `niwa reap --verdict-only --json` prints the same document with the same exit status as the output recorded before this step, the existing tests of the removal commands and the lock pass with no expected output changed, and the outside program's verdict call, asked without a lock while another holder has it, gives the document the command gives then.
- [ ] While `niwa resume` holds an instance, the outside program's lock attempt exits non-zero and prints the holder line `niwa resume (pid N)` with that command's process id; the program tells this refusal from other failures by matching `ErrLockHeld`, and reads the holder from `LockHeldError`.
- [ ] While the outside program holds a fixture instance's lock, `niwa resume` and `niwa destroy` on that instance are each refused, the instance is still there afterwards, each message names the outside program's holder name and process id, and a second copy of the program is refused with the same holder. After `Release`, and separately after the holding process is killed, the same niwa command proceeds.
- [ ] `LockInstance` returns an error and no lock for each of these holder names: empty; 65 bytes; one holding a newline, an escape byte or a non-ASCII letter; `niwa`, `niwa resume` and `NiWa-tool`. A 64-byte printable ASCII name is accepted. A holder line planted in the lock file with control characters and over 256 bytes comes back cut to 256 bytes with those characters replaced.
- [ ] Asking the verdict with a lock taken on the other instance, or with a lock already released, returns an error and no verdict, and the fixture's configured verdict command does not run.
- [ ] With a token and a terminal escape sequence planted in the error output of a child the verdict read starts, neither appears in any returned document, field, warning or error message. The warnings the command prints to standard error are in the result's `Warnings`, and the outside program's standard output and standard error hold only what it wrote itself.
- [ ] Cancelling the context while the fixture's configured verdict command is sleeping makes the call return an error and no verdict, and neither that command nor a process it started is still running afterwards.
- [ ] In a test that runs the lock as built for a platform without one, `LockInstance` returns an error matching `ErrLockUnsupported` and no lock, and the verdict is not reported as taken under a lock; with the lock directory unwritable it returns another error and no lock. The outside program still compiles for `windows/amd64`.
- [ ] A niwa version stated anywhere in a verdict, the mark of a `[session.over]` answer included, is the same from the outside program built against a given niwa module version as from the niwa binary of that version, shown with a version that is neither empty nor the development default on both sides.

**Check**: On the fixture workspace only, with the outside program and `niwa` built from the checkout: for one instance, run the outside program's verdict and `niwa reap --verdict-only --json <instance>`, each into its own file, and `cmp` the two files, which reports no difference. Then, with the fixture's stand-in agent set to stay running at launch, start `niwa resume` on the stopped session and, while it is still running, run the outside program's lock attempt on that session's instance: it exits non-zero and prints the holder line naming `niwa resume` and the process id of the command just started.

**Dependencies**: Step 1

**Files**: `internal/instancelock/`, `internal/removalpass/`, `internal/enginebase/`, `internal/filelock/`, `internal/cli/`, `lock.go`, `verdict.go`, `errors.go`, `compat/consumer/`

### Step 3: a session's authority and the workspace's launch records come back through the library as the commands answer them

The outside program prints a session's authority, equal to `niwa authority check --json` for the same directory, session and points, and the launch records, with no field carrying the caller key; all three read commands print what they printed before on the fixture.

### Step 4: a caller's claim to be a person can only narrow the standing the library works out

Run from inside an agent session and told its caller is a person, the library answers with the session's standing, and no environment variable changes that outside niwa's functional test build.

### Step 5: renaming an exported function fails the compatibility check by name unless the change is declared breaking

With an earlier release holding the outside program, a rename fails naming the function and the promise even when the outside program is edited to match, passes once declared in the ledger, and an added struct field or function and anything under `test/` never fails it.

### Step 6: a release stops when its notes leave out a declared break

Preparing a release whose draft notes lack a declared break under "Breaking changes" stops before the tag, and passes once the notes carry it, as it does for a raised Go version the notes don't state; the library checks are required on the release commit.

### Step 7: writing a published format with an unpublished version, or changing it under an old version, fails the release check by name

For the session-state file, the session mapping and the lineage entry, a changed field with a version no definition is published for fails naming the format and version, the same change under the old version fails as incompatible, both pass once the definition is published and its reader takes the file, an edited or deleted released definition fails, and a command refuses to overwrite a file of a later version.

### Step 8: a check that could not run says so and fails in CI unless that case is declared

Every condition under which a library check or test can't run prints its check and condition, never counts as a pass, and fails under CI unless the pair is declared; no test of the new packages skips any other way.

### Step 9: niwa's guides say what the promise covers, what it leaves out, and which files stay published formats

A reader of niwa's guides finds the two covered packages, what a compatible change is (an added struct field among them), what is outside the promise (`internal/`, `test/`, other languages use the commands), and the session-state file, the session mapping and the lineage entry named as published formats with a version.

## Implementation Sequence

The steps run in order in one pull request. Steps 2, 4 and 7 each need only
step 1 and touch different packages; step 3 follows 2, step 5 follows 3,
step 6 follows 5, step 8 waits for 4, 5 and 7, and step 9 comes last.

The pull request records its review round with shirabe's
`skills/coordinate/scripts/review-round.sh record`: at least three seats,
each with Seat, Model, Run and Verdict, every verdict a pass, at the commit
reported ready, and never in the pull request body.
