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

niwa gains one importable package, the module root, with a compatibility
promise for exactly that import path. A Go program outside niwa's repository
can list the sessions of the registered workspaces, read a workspace's launch
records, ask the removal verdict for an instance, read the authority a
session holds, take the instance lock niwa's own commands take, and learn its
own standing, with the same answers the commands give. Two checks come with
it: one builds the outside program as it stood at the last release against
the code under check and compares the exported names, refusing a break unless
it is declared; the other holds what niwa writes for each published format to
the published definition of its version. The definitions are files under
`formats/`, and no Go reader for them is exported.

The requirements and their acceptance criteria are in
`docs/prds/PRD-niwa-session-export.md`; the approach is in
`docs/designs/DESIGN-niwa-session-export.md`. Everything under `test/` is
outside the promise and outside this plan.

This plan's pull request delivers the library, both checks and the
release-notes check as commands and tests that pass in a clone. Running them
from the repository's workflows is a second pull request, described under
[Follow-up Pull Request](#follow-up-pull-request). No step here depends on
it.

## Decomposition Strategy

Walking skeleton. Step 1 gets one answer, the sessions listing, from a
program in a module of its own through the niwa module, on a fixture
workspace holding a running and a stopped session, and runs both new checks
on it in their thinnest form: the compatibility command builds the outside
program against the checkout and reports that no earlier release holds one,
and the format check validates the session-state file niwa writes against
its published definition. Each later step adds one behaviour to that path:
the lock and the verdict, authority and launch records, the caller's
standing, the refusal of an undeclared break, the release-notes check, the
remaining formats and their failure cases, the did-not-run rule, and the
guide. The engines move out of the command package in the step whose
behaviour first needs them, each move checked against the commands' recorded
output, and tests and guide text land with the behaviour they cover.

Steps 1 and 2 are detailed. The plan's owner details each later step after
the one before it reaches its terminal. [Criteria and Steps](#criteria-and-steps)
assigns every acceptance criterion of the requirements to a step or to the
follow-up pull request; a step's own criteria include the ones assigned to it
there, and detailing a later step carries them in.

## Steps

### Step 1: an outside program lists the registered workspaces' sessions through the niwa module and gets what niwa sessions --json prints

**Goal**: A Go program in a module of its own, outside niwa's packages, calls the exported sessions listing on a fixture workspace holding a running and a stopped session and writes the document `niwa sessions --json` prints. The library reads niwa's registry itself, so the document carries each workspace's registered names. The compatibility command builds that program against the checkout, and the format check validates the session-state file niwa writes. This is the largest move of the plan: the listing and what it reaches is about 84 declarations and 1,080 lines of the command package, including seams other commands share and tests replace.

**Acceptance Criteria**:

- [ ] The tests' registry holds the fixture workspace, with a running and a stopped dispatched session in separate instances, under two names, and a second workspace beside it. The outside program, asking for every workspace, prints output byte for byte equal to what `niwa sessions --json` prints on the unchanged fixture, with both workspaces, both names and both sessions listed, and exits 0.
- [ ] Asked for the fixture workspace by its root, the program prints the command's document with the second workspace's entry and sessions removed, which differs from the command's whole output. With the second workspace taken out of the registry, the two are byte for byte equal. Asked for a root that isn't registered, or for a relative path to one that is, it gets an error whose reason is `workspace-unknown`. The doc comment of the call that writes the document states when it equals the command's.
- [ ] With the registry file unreadable, and separately with one that doesn't parse, the program gets an error whose reason equals the reason in `niwa sessions --json`'s output.
- [ ] The library's document equals the command's, with nothing panicking, when a registered root no longer holds a workspace, when a workspace has no sessions (an empty listing and a nil error), when a session mapping, a session-state file or a lineage entry holds text that isn't JSON, `null` or a truncated document, when a session-state file states a version one higher than niwa knows, and when another program has resumed a dispatched session whose own agent process exited, which reads with the stopped session's state.
- [ ] A test puts a marker value in place of the listing's one entry point, through a seam in niwa's internal packages, runs `niwa sessions --json` and finds the marker in its output.
- [ ] `internal/enginebase` holds the home-directory seam, the registry read, the launch-description lookup, the session-id and instance-name checks and the reason-carrying error, and a test fails when it imports a niwa package other than `internal/config`, `internal/filelock`, `internal/clidoc`, `internal/agent`, `internal/agentplan`, `internal/jobstate`, `internal/scrub` and `internal/buildinfo`, or reaches `internal/workspace` through one. `removal.RecordStoreRoot` stays in `internal/removal`, and the listing calls it there.
- [ ] On the same fixture, `niwa sessions --json`, `niwa authority check --json` and `niwa reap --verdict-only --json` print and exit as recorded before the sessions listing left the command package (times, process ids and temporary paths replaced by placeholders), and `go test ./...` passes with no expected command output changed.
- [ ] Each seam the listing shares with other commands (the home directory, the session-state read, the dispatch launch lookup) is defined once, in the package that owns it after the move, and the command package and its tests reach it there. The session-state read goes to `internal/sessionlist`, since its types are `internal/removal`'s. None of this step's library packages (the root, `internal/enginebase` and `internal/sessionlist`) names `os.Stdout`, `os.Stderr` or `os.Exit`, reads the running executable's path or reads the variable niwa uses for its own binary's path, held by a source test; the packages later steps bring in are held to step 2's list of exceptions; the idle-grace warning, which today goes to a package variable defaulting to standard error, goes to a writer its caller passes.
- [ ] When the fixture's session records can't be read, the outside program's standard error stays empty, its standard output holds only the document it wrote itself, and the warning `niwa sessions --json` prints to standard error comes back in the result's `Warnings`.
- [ ] `go run ./compat/check compatibility`, with `CI=true` and no earlier release holding an outside program, serves the checkout to the outside program as a module version, with no `replace` directive and no Go workspace file, builds and vets it for `linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`, prints `compat-last-release: did not run: no-earlier-release` and exits 0 because that pair is on the committed list of declared cases. A compile error in the outside program makes it exit non-zero.
- [ ] With that pair taken off the declared list, the same command prints the same line and exits non-zero when `CI` is set, and exits 0 when `CI` is unset.
- [ ] The outside program builds with `CGO_ENABLED=0`, and a test passes only when the modules its build compiles packages from are exactly those on the committed list, which holds module paths and no versions, and niwa's command package is not compiled. Importing a module outside the list into the listing's code makes that test fail and name the module.
- [ ] The format check has niwa's own writer produce a session-state file for a dispatched session, and the file passes against the published definition of the version it states, which the definitions index lists as written. Given a copy with one required member removed, validation fails and names the format, the version and the member.
- [ ] niwa's guides include a library page that names the calls that exist so far, the sessions listing among them, how to run the compatibility and format checks by hand, and what they do not yet cover.

**Check**: Run `go test -count=1 -v -run OutsideProgramSessions ./...` and see the test run, not skip: it builds the fixture workspace and registry, builds the outside program against the checkout, runs that program and `niwa sessions --json` on the unchanged fixture, reports the two outputs equal byte for byte, and reports the listing narrowed to one workspace as the command's document without the other. Then run `CI=true go run ./compat/check compatibility` and see the outside program build against the checkout, the line `compat-last-release: did not run: no-earlier-release`, and exit status 0. Then run `go test -count=1 -v ./internal/formatcheck/` and see the session-state file niwa wrote pass against its definition and the copy with a required member removed rejected.

**Dependencies**: None

**Files**: `compat/check/`, `compat/consumer/`, `compat/did-not-run.txt`, `internal/checkrun/`, `internal/enginebase/`, `internal/sessionlist/`, `internal/cli/`, `internal/formatdef/`, `internal/formatcheck/`, `formats/`, `sessions.go`, `errors.go`, `doc.go`, `docs/guides/library.md`

### Step 2: the outside program takes an instance's lock and prints its removal verdict, and is refused by name while niwa resume holds the instance

**Goal**: The outside program names an instance by the absolute path of its root, takes the lock niwa's own commands take on it, asks the removal verdict under that lock and prints what `niwa reap --verdict-only --json` prints. While `niwa resume` holds the instance, the attempt is refused with an error naming the holder. This is the first exported code that reaches the removal pass, so the test hooks that pass consults stop answering to a build tag alone in the same step.

The library exports the answer of `niwa reap --verdict-only`, not destroy's or reset's judgment of an instance. The parts beneath both move once to `internal/removalpass`: the preflight (`preflightKept`), the instance scan (`runDestroyScan`), the linked-worktree scan (`newDestroyWorktrees`), the question to the rule (`askQuestion`) and the rule's verdict, with what they reach. Reap, cleanup, destroy, reset and workspace destroy all call them there. `refuseStillNeeded` and `judgeInstanceWork` in `internal/cli/instance_check.go`, the two forced-reset checks in `internal/cli/reset_check.go` and all refusal wording stay in the command package. `askQuestion` moves with its comments, since they hold the concurrency rule: the scan runs beside the rule and they share one removal environment. The functions that judge a damaged session record (`unplacedMapping`, `unreadMayName`, `repairRecordStep` and `unownedWhy` in `internal/cli/reap.go`) move together and otherwise unchanged. A moved function keeps its body as close to today's as the move allows.

Step 1 left these to build on. `internal/enginebase` owns the home directory, the launch lookup and the refusal that carries a reason; `internal/sessionlist` owns the liveness read, whose warnings go to a writer the caller passes. The process listing seam (`listProcessesFunc`) is still in the command package and moves here. `internal/testutil/fixturews` builds the fixture workspace, `recorded_test.go` holds the read commands' recorded output, and `outside_test.go` builds and runs `compat/consumer`. Only a `_test.go` file may set the variable that stops a functional build's ancestor walk, as `recorded_test.go` does. `source_test.go` checks the library's packages by a list kept by hand.

**Acceptance Criteria**:

- [ ] On the fixture workspace, for the instance niwa keeps and for the instance niwa would remove, the outside program's verdict output, asked by the instance's root path while it holds that instance's lock, is byte for byte what `niwa reap --verdict-only --json <instance>` prints when no one holds the lock. The verdict's fields say `keep`, reached and `held` for the first, and `reap`, reached and `removed` for the second.
- [ ] For an instance removed after the read listed it, and for one whose time runs out before its judgment finishes, each brought about by a test, the verdict call returns a nil error and a verdict whose fields say `keep`, not reached and `could-not-check`, with no reasons; the first also says the instance is gone and the second names what ran out of time, and the document written equals the command's. An instance the command has no unit to judge for returns an error and no verdict. The projection test fails if the verdict, reached, removal answer, gone or out-of-time member is put on the "document only" list.
- [ ] With the programs on `PATH` replaced by recording wrappers, the programs started, with their arguments, and the files created, changed or removed under the workspace and the home directory are the same for the library's verdict and for `niwa reap --verdict-only --json` on the same instance. The record shows the configured verdict command ran in both, and its own try at the instance lock had the same outcome in both.
- [ ] A test puts a marker value in place of the verdict's one entry point, through a seam in niwa's internal packages, runs `niwa reap --verdict-only --json` and finds the marker in its output.
- [ ] The verdict call and the lock call each refuse a relative path, a directory inside an instance, a workspace root and a path where no instance is, with an error whose reason is `not-instance-root`, before any file of the workspace is read beyond finding the instance, any program is started or any lock file is created. The same instance named through a symlinked root takes the same lock the commands take.
- [ ] The outside program built with the `niwa_functional` tag, and run with the variables that make the functional build's removal read run a named command, prints the same verdict and that command does not run. niwa's own functional build still runs it.
- [ ] For each fixture instance, `niwa reap --verdict-only --json` prints the same document with the same exit status as the output recorded before this step, the existing tests of the removal commands and the lock pass with no expected output changed, and the outside program's verdict call, asked without a lock while another holder has it, gives the document the command gives then.
- [ ] While `niwa resume` holds an instance, the outside program's lock attempt exits non-zero and prints the holder line `niwa resume (pid N)` with that command's process id; the program tells this refusal from other failures by matching `ErrLockHeld`, and reads the holder from `LockHeldError`.
- [ ] While the outside program holds a fixture instance's lock, `niwa resume` and `niwa destroy` on that instance are each refused, the instance is still there afterwards, each message names the outside program's holder name and process id, and a second copy of the program is refused with the same holder. `niwa reap --verdict-only --json` on that instance exits as it does when another niwa command holds the lock, and names the same holder: in the document's lock reason, or on standard error where the workspace configures an over command and the read tries the lock itself. After `Release`, and separately after the holding process is killed, the same niwa command proceeds.
- [ ] `LockInstance` takes the instance and the holder's name and nothing else. It returns an error whose reason is `holder-name-invalid`, and no lock, for each of these holder names: empty; 65 bytes; one holding a newline, an escape byte or a non-ASCII letter; `niwa`, `niwa resume` and `NiWa-tool`. A 64-byte printable ASCII name is accepted. A holder line planted in the lock file with control characters and over 256 bytes comes back cut to 256 bytes with those characters replaced.
- [ ] Asking the verdict with a lock taken on the other instance returns an error whose reason is `lock-other-instance`, and with a lock already released one whose reason is `lock-released`. Neither returns a verdict, and the fixture's configured verdict command does not run.
- [ ] With a token and a terminal escape sequence planted in the error output of a child the verdict read starts, neither appears in any returned document, field, warning or error message. The warnings the command prints to standard error are in the result's `Warnings`, and the outside program's standard output and standard error hold only what it wrote itself.
- [ ] Cancelling the context while the fixture's configured verdict command is sleeping makes the call return an error and no verdict, and neither that command nor a process it started is still running afterwards.
- [ ] In a test that calls the lock with the implementation niwa has for a platform without one, `LockInstance` returns an error matching `ErrLockUnsupported` and no lock; with the lock directory unwritable it returns another error and no lock.
- [ ] A niwa version stated anywhere in a verdict, the mark of a `[session.over]` answer included, is the same from the outside program built against a given niwa module version as from the niwa binary of that version, shown with a version that is neither empty nor the development default on both sides.
- [ ] The outside program still builds with `CGO_ENABLED=0`, and the modules its build compiles packages from, now with the lock and the verdict in it, are exactly those on the committed list. niwa's command package is not compiled.
- [ ] A reason in the verdict is a struct niwa constructs, and the outside program reads its fields by name, so a field added to it later changes nothing the program compiles.
- [ ] Under `go test -race`, a test overlaps `ListSessions`, `LockInstance` with `Release`, and `RemovalVerdict` with and without a lock, each with itself and with each of the others, on one fixture instance and on two. No race is reported, and every answer is one the call gives alone or beside another niwa process. The test makes sure the calls overlap rather than counting on timing.
- [ ] `LockInstance` on an instance this process already holds returns `*LockHeldError` naming the holder at once, neither waiting nor succeeding. `Release` returns nothing; a second call, and two calls at once, do nothing more, and a second call made after another holder has taken the lock leaves that holder's lock in place.
- [ ] Under `go test -race`, one `*Verdict` and one `*SessionList` are read and written out by several goroutines at once, and each writes the same bytes. One `*InstanceLock` passed to two overlapping verdicts and released meanwhile gives each caller either a whole verdict or an error whose reason is `lock-released`. The doc comments of the exported calls and types say what may overlap and what may be shared.
- [ ] With a damaged session record in the workspace, the verdict's document equals the command's both for an instance no readable record names, where the answer is could-not-check and names the file, and for one a readable record names, which is judged as it is without the damaged record.
- [ ] Each part that reap, cleanup, destroy, reset and workspace destroy share has one definition, in the package that owns it after the move, held by a source test. Every test of the command package that reads source files and covered code this step moves reads the package it moved to.
- [ ] A source test fails when a package this step brings into the library names the standard streams, ends the process, reads the running executable's path or niwa's own binary variable, or uses the `log` package. A package that already does so in code the library doesn't run, as `internal/workspace` does, is held to a list of those places, each with its reason, and a new place fails the test.

**Check**: On the fixture workspace only, with the outside program and `niwa` built from the checkout: for one instance, run the outside program's verdict and `niwa reap --verdict-only --json <instance>`, each into its own file, and `cmp` the two files, which reports no difference. Then, with the fixture's stand-in agent set to stay running at launch, start `niwa resume` on the stopped session and, while it is still running, run the outside program's lock attempt on that session's instance: it exits non-zero and prints the holder line naming `niwa resume` and the process id of the command just started.

**Dependencies**: Step 1

**Files**: `internal/instancelock/`, `internal/removalpass/`, `internal/enginebase/`, `internal/filelock/`, `internal/testhook/`, `internal/workspace/`, `internal/cli/`, `lock.go`, `verdict.go`, `errors.go`, `outside_test.go`, `recorded_test.go`, `source_test.go`, `compat/consumer/`, `docs/guides/library.md`

### Step 3: a session's authority and the workspace's launch records come back through the library as the commands answer them

**Goal**: The outside program names an instance by its root path and a session by its id, and prints the authority that session holds, equal to what `niwa authority check --json` prints when its `-C` is that root. It also reads a workspace's launch records, with no field that could carry a caller key and with the files it couldn't read listed beside them.

The authority check's assembly moves once from `internal/cli` to a new `internal/authcheck`: `checkSessionIn`, `addRoleFacts`, `addPassOn`, `addGateOperations`, `rootSessionFact`, `checkDispatchMarker`, `cliBindReader` and `grantResolver`, with what they reach. `niwa authority check`, the gate, the observer, the instance context, the retask notice, the watch review, dispatch's caps and the worktree commands all use some of these today and call them there. The binding rule stays in `internal/authority`. The command keeps its flags, its usage errors, its refusal wording, `-C`'s "any directory in the instance" reading, the text output and its own two-second limit (`runUnderWatchdog`). A moved function keeps its body as close to today's as the move allows. `recordLaunchPermission` moves too, with `takesPermissionMode` and `takesClaudeModes` from `internal/cli/dispatch_mode_cap.go`, which it calls and which dispatch's mode cap then calls where they went; the cap itself stays with dispatch.

Step 2 left these to build on. `workspace.InstanceRoot` is the one function that turns a path into an instance for the library's calls, and refuses with `not-instance-root`. `internal/enginebase` owns the reason values and the cleaning of text that reaches a caller (`Refuse`, `Reason`, `Message`, `Text`). `internal/removalpass` exports the record reads the check shares with the removal pass: `CallerRecordsRoot`, `ReadSessionRecordDoc`, `ResumedRunningID`, `ResumedTie`, `AuthorityReadSessionMapping` and `MappingNamesInstance`. What a call needs goes in through its own scope, never a package variable. `source_test.go` checks every package the library compiles, and `verdict_test.go` holds the projection test and the overlap test. `lock_test.go` and `verdict_test.go` run the calls inside the test process on the fixture workspace. Launch records are read today by `workspace.ListLaunchRecords`, whose errors are sentences that can quote the file, so the library maps them to fixed words.

Step 4 needs nothing of this step but changes some of the same files, so this step keeps its additions apart: the overlap test's new calls go in `TestCallsAtTheSameTime`, the outside program's part goes in a file of its own under `compat/consumer/` with its flags and cases in `main.go`, and the guide's sections go directly after "The verdict".

**Acceptance Criteria**:

- [ ] For the fixture's running session and for its stopped one, with no point asked and with several, the document the outside program writes is byte for byte what `niwa authority check --json --session <id> -C <root>` prints with the same `--point` values and the same environment. The same holds for a session id the workspace doesn't hold, for a session niwa didn't dispatch, and for a session resumed under a new id.
- [ ] The authority call refuses a relative path, a directory inside an instance, a workspace root and a path where no instance is with the reason `not-instance-root`, before any file of the workspace is read beyond finding the instance. It refuses a session id that isn't a lowercase UUID with `session-id-invalid`, before the id is used in a path. A point name the command refuses gives an error and no answer.
- [ ] With a session mapping, a session-state file, a lineage entry and an authority record each holding, in turn, text that isn't JSON, `null` and a truncated document, the library's outcome equals the command's: an equal document where the command answers, and an error with no answer where the command refuses. Nothing panics, and no error message holds text from the file that the command's message doesn't.
- [ ] `Authority` has the fields the design names. A projection test fails when a member of the command's document is neither projected to a field nor on a "document only" list with its reason.
- [ ] `Authority` has `PermissionMode` and `PermissionModeSource`, holding what the command's document gives as `permission_mode` and `permission_mode_source`, and each is empty where the document leaves its member out. One test compares both with the command's JSON, for a session launched in the `auto` or `dontAsk` mode and for a session id the workspace doesn't hold. The doc comment and the guide say that the two describe the session's launch and grant nothing, and that empty means "not known", never "no limit".
- [ ] A test puts a marker value in place of the check's one entry point, through a seam in niwa's internal packages, runs `niwa authority check --json` and finds the marker in its output.
- [ ] Reading launch records returns exactly one record per dispatch in the fixture workspace, with the dispatch id, instance, agent and session the fixture was dispatched with. A workspace that has launched nothing gives an empty list and no error.
- [ ] A relative workspace root, and an absolute path that holds no workspace, are refused with the reason `workspace-unknown` and no list. A launch store that fails niwa's own check of it (a symlink, another mode) gives an error and no list, never an empty one.
- [ ] With added launch record files holding text that isn't JSON, `null`, a schema one higher than this release writes, and more than one mebibyte, and with one that is a symlink, the fixture's own records still come back with no error. The unread list names each added file with a reason from a fixed set of words, and only the one with the later schema is marked as from a later niwa. No reason holds text from a file.
- [ ] A walk over every string and byte value reachable from the returned launch records, and over their encoded JSON, finds neither session's caller key. The fixture's launch records hold no key today, so the step gives them one in their launch environment, and the test checks first that the file on disk holds it.
- [ ] A listing of every path under the fixture workspace and the home directory, with size, modification time and content hash, is the same before and after the program lists sessions, reads launch records and reads both sessions' authority.
- [ ] A context that has ended, and one that ends during the read, make each call return the context's error and no answer. The library sets no time limit of its own.
- [ ] For each fixture instance and session, `niwa sessions --json`, `niwa reap --verdict-only --json` and `niwa authority check --json` print the output recorded before this step with the same exit status. The existing tests of the authority commands, the gate and dispatch's caps pass with no expected output changed.
- [ ] The outside program still builds with `CGO_ENABLED=0`, and the modules its build compiles packages from are exactly those on the committed list. niwa's command package is not compiled. The source tests cover `internal/authcheck` and each other package this step brings in.
- [ ] Each function the check shares with the gate, dispatch and the observer has one definition after the move. The source test holds the ones it lists; step 8 completes the list. Every test of the command package that reads source files and covered code this step moves reads the package it moved to.
- [ ] Under `go test -race`, the overlap test gains `SessionAuthority` and `ReadLaunchRecords`, each overlapped with itself and with `ListSessions`, `LockInstance` with `Release`, and `RemovalVerdict`, on one instance and on two. No race is reported and every answer is one the call gives alone. One `*Authority` and one `*LaunchRecords` are read, and the first written out, by several goroutines at once.
- [ ] The authority call's documentation says that a session named from an agent's own session record is weaker evidence than one named by caller key, and that the standing's evidence shows which. It also names the environment the answer reads, `CLAUDE_PROJECT_DIR` and niwa's dispatch-mode variable among them.

**Check**: On the fixture workspace only, with the outside program and `niwa` built from the checkout: for one session, run the outside program's authority output and `niwa authority check --json --session <id> -C <root>`, each into its own file, and `cmp` the two files, which reports no difference. Then add a launch record file holding text that isn't JSON and run the outside program's launch records output: it exits zero, prints one record per dispatch and names the added file as unread.

**Dependencies**: Step 2

**Files**: `internal/authcheck/`, `internal/cli/`, `internal/workspace/`, `internal/enginebase/`, `internal/removalpass/`, `authority.go`, `launch.go`, `errors.go`, `doc.go`, `outside_test.go`, `recorded_test.go`, `source_test.go`, `verdict_test.go`, `compat/consumer/`, `internal/testutil/fixturews/`, `docs/guides/library.md`, `docs/designs/DESIGN-niwa-session-export.md`

### Step 4: a caller's claim to be a person can only narrow the standing the library works out

**Goal**: The outside program asks the library who is running it, and may claim to be a person, an agent or unknown. It gets what niwa's stop and removal commands would work out for the same process, or something narrower. No claim, build tag or environment variable of a host program makes the answer wider.

The placement is `callerplace.PlaceWithSessionRecord`, the one `niwa stop`, `retire`, `destroy`, `reset`, `cleanup` and `dispatch` use, unchanged. A new `callerplace.Narrow` takes what it worked out and the claim, in the order person, agent, unknown. When the claim changes the kind, the session is cleared and the evidence is the new constant `callerplace.EvidenceNarrowedByClaim`, which no placement records. When it doesn't, the worked-out value comes back untouched. A claim the library doesn't recognize counts as unknown. `CallerStanding` returns no error: a workspace root that isn't absolute counts as no root, so the answer gives a kind and names no session. A configuration refresh that has moved the workspace's `.niwa` aside does the same to the session's name: the call reads the mappings as they are, never puts the directory back, and can only answer with less. `unattendedPerson` in `internal/cli` stays as it is and matches `EvidenceNoTerminal` exactly; the library doesn't call it.

`internal/callerplace` stops importing `internal/testhook`. `walkReader` reads `testhook.AncestryStopPID` today; the stop becomes an unexported value set by one install function, whose only caller is the file in `internal/cli` built under `niwa_functional` that calls `testhook.Enable`. `recorded_test.go` and the functional suite set the variable that hook reads for niwa's own functional binary, which must still honor it.

Step 3's `SessionAuthority` and `ReadLaunchRecords` are in, and this step changes neither. Its own parts stay apart from theirs: the outside program's part goes in `compat/consumer/standing.go` with one flag and one case in `main.go`, the overlap test is a function of its own in `standing_test.go`, and the guide's section goes directly before "Published formats".

**Acceptance Criteria**:

- [ ] Run with a pseudo-terminal as its controlling terminal, no agent above it and no claim, the outside program gets a person.
- [ ] Run from inside a session niwa dispatched, with no claim, with a claim of person and with a claim of agent, it gets that session's standing, naming that session. With a claim of unknown it gets unknown, names no session and says the claim narrowed the answer.
- [ ] Run with an agent's environment variable set, no caller key and no agent session record that names a session niwa dispatched, it gets an agent niwa can't identify, with no claim and with a claim of person.
- [ ] Run at a pseudo-terminal with no agent above it, a claim of agent gives an agent niwa can't identify and a claim of unknown gives unknown.
- [ ] Run with no terminal and no agent above it, it gets unknown with no claim, with a claim of person and with a claim of agent, and gets the same with the account's configuration listing a command to run with no terminal.
- [ ] In each of these places a claim the library doesn't recognize gives what a claim of unknown gives.
- [ ] Run as a child of an agent's process at a pseudo-terminal, with every agent environment variable and the caller key removed from its own environment, its standing isn't a person. The agent in this test is a stand-in program, never a real one.
- [ ] A test takes every standing `PlaceWithSessionRecord` can return, one identified by the agent's own session record among them, with every claim, an unrecognized one included, and passes each narrowed answer to `unattendedPerson` with a configuration that lists the command. A standing a claim changed never comes back as a person, has `EvidenceNarrowedByClaim` as its evidence and names no session; one it didn't change comes back untouched.
- [ ] Built with the `niwa_functional` tag and run with `NIWA_TEST_CALLER_TERMINAL=1` and `NIWA_TEST_ANCESTRY_STOP_PID` set to its parent's process id, the outside program gets the same answers inside a dispatched session, and with no terminal and no agent above it, as it gets without the tag and the variables. niwa's own functional build still honors both variables.
- [ ] A source test fails when a file of `internal/callerplace` has a `//go:build` line that names anything other than an operating system or architecture, or imports `internal/testhook`, and when a file outside the command package's functional-build one or the one that defines it calls the install function.
- [ ] A test over the exported names fails when `CallerStanding` has a parameter other than the workspace root and the claim, and when a covered package exports a package variable whose type isn't `error`.
- [ ] A relative workspace root gives the kind the same call gives for no root, and names no session.
- [ ] With the workspace's `.niwa` moved aside, as a refresh leaves it, a call from inside a dispatched session never gets a person and names no session its records don't show, and the call leaves the workspace's files as they were.
- [ ] The outside program's standard output and standard error hold only what it wrote itself, and its exit status is the one its `main` returns.
- [ ] The outside program still builds with `CGO_ENABLED=0`, the modules its build compiles packages from are on the committed list, and niwa's command package isn't compiled. The source tests cover each package this step brings in.
- [ ] Under `go test -race`, `CallerStanding` overlaps itself, `ListSessions`, `LockInstance` with `Release`, `RemovalVerdict`, `SessionAuthority` and `ReadLaunchRecords`, on one instance and on two. No race is reported and every answer is one the call gives alone.
- [ ] The existing tests of the caller's placement and of the stop, retire, destroy, reset, cleanup and dispatch commands pass with no expected output changed.
- [ ] The doc comment of `ClaimPerson` says it is the widest claim and never changes an answer. The guide's section says what each kind means, how a claim narrows, what `Narrowed` tells, and that a session named from an agent's own session record is weaker evidence than one named by caller key. Where `authority.go` and the guide say "the evidence in that standing", they name `CallerStanding`.

**Check**: With the outside program built from the checkout and the fixture workspace's root: run it at a pseudo-terminal with no claim, which prints a person, then with a claim of unknown, which prints unknown and that the claim narrowed the answer. Then run it with an agent's environment variable set and a claim of person: it prints an agent it can't identify, not a person.

**Dependencies**: Step 1

**Files**: `standing.go`, `standing_test.go`, `authority.go`, `internal/callerplace/`, `internal/cli/testhook_functional.go`, `internal/cli/`, `source_test.go`, `compat/consumer/standing.go`, `compat/consumer/main.go`, `docs/guides/library.md`

### Step 5: renaming an exported function fails the compatibility check by name unless the change is declared breaking

**Goal**: With an earlier release that holds the outside program, `go run ./compat/check compatibility` compares niwa's library with that release and fails on a broken name, printing the package, the name, the words "compatibility promise" and the page that states it. It fails even when the outside program was edited to match. It passes once `compat/breaking.txt` declares the break, and lists the declared name.

What earlier steps left to build on. `compat/check/main.go` already builds and vets the working tree's outside program for the four release platforms, and `earlierRelease` finds the newest release tag among the commit's ancestors that holds the program. Where there is one, `compatibility` stops today with "this check can't compare with it yet": that line is where this step begins. `internal/modserve` serves a tree's tracked files as a module version and prepares a copy of the program against it, and `internal/checkrun` reports a check that didn't run; the conditions themselves are step 8's. `compat/check/main_test.go` builds throwaway repositories with tags of their own.

New: `internal/apisurface` loads the covered package with `go/types` for one platform and writes one line per exported feature: a function with its signature, a type with its kind, each exported field with its type, each method, each constant with its type and value, each variable, and each interface as one line with its whole method set. A break is a line of the last release's listing that the new one doesn't have. The check compares the listings for each of the four release platforms, and produces the last release's from that release's own tree. The covered package is the module root, so the check takes its import path from `go.mod`, and a changed module path is a break. The last release's outside program comes out of the tag with `git archive` and is built against the checkout with only its `go.mod` and `go.sum` changed. `earlierRelease` passes over a newer release that has no outside program and gives an older one that has it, which was harmless while any release it found failed the check. The last release is the newest one among the commit's ancestors, so that case becomes an error. The ledger's rules are the design's: a line is live while the last release's copy doesn't hold that exact line; two lines for one name are refused; a line naming a type covers its fields and methods; a live line that covers no break fails.

Two checks that need every call in one tree are part of this step too. They were step 4's, and moved here whole because steps 3 and 4 each need nothing of the other, so neither can count on the other's calls; this step can't end without them. With every call now in the outside program, the modules it compiles equal the committed list. The standing call joins the race-detector test, which then overlaps every exported call with itself and with every other.

All six calls are in the outside program and in one tree since step 4, so both checks are close to done. `TestOutsideProgramModules` already compares the compiled modules with `compat/consumer/modules.txt` in both directions. `TestCallsAtTheSameTime` in `verdict_test.go` overlaps the first five calls with each other, and `TestCallerStandingBesideEveryCall` in `standing_test.go` overlaps `CallerStanding` with itself and with each of the five. What is left is a guard: a test that fails when an exported call is missing from the outside program or from the overlap tests. `TestCallsAtTheSameTime` accepts `ErrLockHeld` for its plain `LockInstance` call on any pair of instances; on two different instances with neither lock held by the test that refusal would be wrong, and `standing_test.go` accepts it only when both calls take the same lock.

**Acceptance Criteria**:

- [ ] In a throwaway repository whose last release holds the outside program, renaming an exported function the program uses, with the program edited to match, fails the check. The output holds the function's old import path and name and the words "compatibility promise".
- [ ] For names the program doesn't use, each of these fails, naming the package and the name: an exported function removed; a parameter added; a result type changed; an exported type removed; a struct field removed; a field's type changed; a method removed; a method added to an exported interface; an exported constant removed; a constant's value changed; a function made to exist on Linux only.
- [ ] Each of these passes with nothing declared: a new exported function; a new field in an exported struct, the verdict's reason among those tried; a change inside a function body; any change under `test/`, an added `package main` included; a raised Go version in niwa's `go.mod`; a raised version of a module niwa requires.
- [ ] In the last two of those cases the program's source files in the copy the check built are byte for byte the release's.
- [ ] When the newest release among the commit's ancestors has no outside program and an older one has it, the check fails and names the newer release. It doesn't compare with the older one.
- [ ] A copy whose modules can't be resolved fails with a message that says so and doesn't call it a break of the promise.
- [ ] The declared rename passes, and the output lists the declared name. One line covers the name on all four platforms, and the message for an undeclared break says on which platforms the name broke.
- [ ] After the declared break merges and before the next release, a change that touches nothing in the library passes, and a second, undeclared rename fails naming the second function. A change that breaks two names and declares one fails naming the other.
- [ ] A live declaration that covers no break fails. One naming a type passes the removal of the type with its fields and methods; one naming a field passes that field's removal and not another's. Two lines for one name are refused.
- [ ] When the last release's program no longer compiles, that is passed over only if the program, type-checked against that release, uses a name a live line covers, and the output says so. An undeclared break in the same change still fails by name.
- [ ] Once a release holds a declaration, breaking the same name again fails and the message says that the line shipped; a new sentence for that name passes. Deleting the lines a release holds changes no result.
- [ ] If the covered package is missing from the code under check, every name it had at the last release is a break.
- [ ] On this repository, where no release holds the program yet, `go run ./compat/check compatibility` prints what it prints today.
- [ ] A test fails when any of the six calls (`ListSessions`, `LockInstance`, `RemovalVerdict`, `SessionAuthority`, `ReadLaunchRecords`, `CallerStanding`) isn't called by the outside program, when `go vet`'s `composites` check, run by `TestTheOutsideProgramNamesItsFields`, finds a struct built without field names in the program or a folder below it, and when one of its imports contains `/internal/`.
- [ ] With no C compiler the outside program builds, and the modules its build compiles packages from are exactly those on the committed list.
- [ ] Under `go test -race`, every exported call overlaps itself and every other, on one instance and on two, with no race and no answer the call doesn't give alone. A test fails when an exported function that isn't in the overlap tests is added. A held lock is accepted only where another call or the test holds that same lock.
- [ ] The tests make their repositories in temporary folders with release tags of their own, reach no network for niwa's module, and none names a real niwa release.

**Check**: In a throwaway repository made from the checkout's tracked files, with a release tag on its first commit: rename one exported function and edit the outside program to match, then run `go run ./compat/check compatibility`. It exits non-zero and prints the old name and "compatibility promise". Add the line to `compat/breaking.txt` and run it again: it exits zero and lists the name.

**Dependencies**: Step 3, Step 4

**Files**: `internal/apisurface/`, `compat/check/`, `compat/breaking.txt`, `internal/modserve/`, `outside_test.go`, `source_test.go`, `standing_test.go`, `verdict_test.go`, `docs/guides/library.md`

### Step 6: the release-notes check refuses draft notes that leave out a declared break

**Goal**: `go run ./compat/check release-notes --notes <file>` reads the draft notes of the release being made and fails when a break declared since the last release isn't in them. It names each declared name missing under a `## Breaking changes` heading, and passes once the notes carry them all. The command and its tests are this step; running it ahead of a tag is the follow-up pull request's.

What step 5 left to build on. `compat/check/ledger.go` reads the ledger: `readLedger(root, pkg)` gives a tree's declarations and refuses a malformed line or two lines for one name, and `live(now, shipped)` gives the ones the last release doesn't hold. A declaration's `Name` is without the import path. `earlierRelease` in `compat/check/main.go` finds the last release among the commit's ancestors, leaves out a tag on the commit itself, and answers `no-earlier-release` when none holds the outside program. `extract` in `compat/check/compare.go` writes a release's files to a folder. `newComparison` joins these, but it also serves both trees as modules, which this command has no use for.

Four things this step settles:

- `readLedger` needs the module path. The comparison gets it from `modserve`, which serves a whole tree to find it. The command needs a lighter way to read it from a `go.mod`, on both sides, with `GOTOOLCHAIN=local` as `modserve` reads it. When the two paths differ, the compatibility check fails before it reads a ledger, and this command says the same rather than read one tree's lines under the other's path.
- With no earlier release that holds the program, `compatibility` stops before it reads the ledger. A malformed line exits 0 there, and only `TestReadLedger` catches it in the committed file. Here every line of the ledger is live then, because no release has shipped one, and the ledger is read.
- A tag on the commit itself is left out of the search for the last release. That is right for the release commit, where this command runs. It also means that uncommitted edits on a tagged commit are compared with the release before it, so a break that release already shipped is asked for again until the edits are committed. The guide says to commit first; it doesn't today.
- `main` takes one argument today and prints one usage line. The new command adds a flag and a second usage line, and keeps exit status 2 for wrong usage.

**Acceptance Criteria**:

- [ ] With a declared break and notes that don't name it, the command exits 1 and prints the declared name, written as the ledger writes it (`<import path>.<Name>` or `<import path>.<Type>.<Member>`), the words "Breaking changes" and the notes file.
- [ ] With two declared breaks and notes that carry one, it names the other and not the first. With both missing, it names both.
- [ ] A name counts only under a `## Breaking changes` heading. In another section, before the heading, or after the next heading of the same or a higher level, it is missing. Under a deeper heading inside that section it counts.
- [ ] A name counts only whole: `example.com/lib.AnswerAll` or `example.com/lib.Answer.Field` in the notes doesn't carry a declared `example.com/lib.Answer`. The name is matched as fixed text, so a `.` in it matches only a `.`.
- [ ] Notes with Windows line endings, and a name written in backquotes or in a list item, are read the same way.
- [ ] A missing notes file and an empty one each fail when a break is declared, naming every declared name, and each pass when none is.
- [ ] A line the last release holds asks nothing of the notes. A name declared again with a new sentence does.
- [ ] A tag on the commit itself changes no result, so the command gives the same answer before and after the release is tagged.
- [ ] With no earlier release that holds the outside program, every line of the ledger has to be in the notes, and an empty ledger passes. The command prints no `did not run` line for this, and declares nothing new in `compat/did-not-run.txt`.
- [ ] When the newest release has no outside program and an older one has it, the command fails as `compatibility` does, naming the newer.
- [ ] A malformed ledger and two lines for one name fail as they do in `compatibility`.
- [ ] A missing `--notes`, an unknown subcommand and an extra argument each exit 2 and print both usage lines. `compatibility` takes no flag and prints what it prints today.
- [ ] The command builds nothing, reaches no network, and writes only under a temporary folder it makes and removes. The notes' text is searched and never run, and the error quotes none of it.
- [ ] `docs/guides/library.md` says how to run the command and when: "Declaring a break" says that the notes carry the declared names, and "What the checks don't cover yet" no longer says that nothing holds the notes to the ledger. It says instead that no workflow runs this check yet.
- [ ] The compatibility check serves each tracked file once when the index still holds a merge's sides of it. `git ls-files` lists such a path once for each side, and today the check then fails on a zip with two entries of one name.
- [ ] The tests make their repositories in temporary folders with release tags of their own, and none names a real niwa release.

**Check**: In a throwaway repository made from the checkout's tracked files, with a release tag on its first commit: rename one exported function, edit the outside program to match and declare the break in `compat/breaking.txt`. Run `go run ./compat/check release-notes --notes <file>` with notes that have no "Breaking changes" section: it exits non-zero and prints the declared name. Add the section with the name and run it again: it exits zero.

**Dependencies**: Step 5

**Files**: `compat/check/main.go`, `compat/check/ledger.go`, `compat/check/compare.go`, a new file for the command and its test in `compat/check/`, `internal/modserve/`, `docs/guides/library.md`, `CLAUDE.md` (the index line for the guide)

### Step 7: writing a published format with an unpublished version, or changing it under an old version, fails the format check by name

**Goal**: The session mapping and the lineage entry get published definitions beside the session-state file's, and the format check holds all three formats to theirs: niwa's own writers produce every version, member and closed value, niwa's own readers give each back, and a change to what niwa writes fails by name unless a new version is published for it. `go run ./compat/check formats-frozen` fails when a definition an earlier release holds was edited or deleted. No file niwa writes changes, and no reader changes.

What the earlier steps left to build on. `formats/index.json` lists the two session-state versions, both written. `internal/formatdef` parses the JSON Schema subset, reads the index (it already takes an entry whose `states` is null) and `Index.Check` holds one file to the version it states, naming the format, the version and the member. `internal/formatcheck/formatcheck_test.go` has niwa's writer produce one file per session-state version and checks one removed member per version; nothing yet says which members no file exercises, nor runs a reader. `internal/testutil/fixturews` writes a workspace with a mapping and a lineage entry for each session. The writers and readers are `workspace.WriteSessionMapping` and `ReadSessionMapping`, `workspace.CreateLineageEntry` and `CompleteLineageEntry` with `lineage.Parse`, and `workspace.UpdateSessionState` with `ReadSessionState`. In `compat/check`, `parse` and `usage` take a new subcommand, `extract` writes a release's files to a folder, `earlierRelease` finds the last release, and `releases` and `git` serve both.

This step was built twice already, and each time its review ran out of retries. The first build's descriptions claimed more than niwa's writers do; the second corrected them, and a guide still repeated one. Commit `9270edbb8` took the second build out whole, so that the reviewers judge all of it and not only the last correction. The step starts by reverting that commit, which must bring the tree back to the one at `a7a6f6168`, the plan apart. Its one further change is to the guide sentences the criterion below names. The earlier findings go to the reviewers, who say for each whether it still holds.

Six things this step settles:

- `earlierRelease` looks for `compat/consumer/go.mod` in a release. The definitions' comparison needs `formats/index.json` instead, so the search takes the path it looks for, and `compatibility` and `release-notes` keep their answers. A release tag on the commit itself is left out, as today.
- A definition's bytes are compared with the last release's, and an index entry's members apart from `status`. A definition that isn't listed in the index, and an entry the release holds that is gone now, both count.
- The session mapping has no version member. Its entry states null and is marked written, and a mapping that does carry a `schema` member already fails `Index.Check` as stating an unpublished version. The definition's top-level `description` gives the reader the rule.
- The mapping's reader changes one member on purpose: `ReadSessionMapping` respells `instance_path` under the workspace root it was given when the record used another spelling. The scenario uses the root's own spelling, so the value read equals the value in the file.
- `lineage.Parse` keeps a member it doesn't know in `Parsed.Unknown` and doesn't fail. A definition lists only the members `Entry` has. The definition is the writer's, so it closes each object with `additionalProperties: false`, as the session-state ones do.
- A description says what the member holds, as niwa recorded it. It says nothing about who else uses the member, when it is absent or whether it is current, unless a reader would misuse the file without that. `niwa resume` can leave an earlier handle and session id in a mapping, for instance, so those two say that they can be out of date. A sentence the writers don't support in every case is deleted rather than reworded.

**Acceptance Criteria**:

- [ ] `formats/session-mapping/v1.schema.json` and `formats/lineage-entry/v1.schema.json` exist and are listed in the index as written, the first with `states` null and the second with `niwa.lineage.entry/v1`. Every member has its type, nested shape, whether it is required and a description, and the closed ones list their values.
- [ ] Every sentence of the two new definitions follows the rule above and is true of every file niwa's writers can leave, a failed resume, an older niwa's dispatch and a caller niwa couldn't verify included. The mapping's `handle` reads "The handle niwa recorded for the session. It can be out of date.", and its `session_id` and `parent_session_id` say whose id niwa recorded in the same style.
- [ ] The two session-state definitions no longer say that `mode` is absent until someone changes it, which is untrue after niwa sets an unreadable state file aside. No release holds a definition yet, so this edits no published one.
- [ ] The descriptions of the session-state definitions, which no release holds yet, follow the same rule in both versions. A sentence in niwa's guides that repeats a replaced one follows it, unless it is true as it stands. An older untrue sentence that no definition stated is outside this step. Apart from those sentences and the plan, the tree equals the one at `a7a6f6168`, and the step's record keeps the diff between the two.
- [ ] A published version can become one niwa only reads: with the newer version added first, the old one marked `read` with a sample, and the scenarios that write it changed, every test of the format check passes. `docs/guides/library.md` gives the steps in that order. A test that needs a member a version doesn't define names the format, the version and the member.
- [ ] The mapping definition's top-level description says that no `schema` member means version 1, that a `schema` member is checked before anything else, and that every later version carries it.
- [ ] A session mapping niwa writes holds the members it holds today and no version member. No file under `internal/workspace`, `internal/lineage` or `internal/attribution` changes what it writes or reads.
- [ ] For all three formats, one table of scenarios has niwa's own writers produce files that together hold every member and every closed value of every written version. Taking away the scenario that produces session-state version 2 fails, and so does a definition listing an optional member or an enumeration value that no file holds; each failure names the format, the version and the member or value.
- [ ] A file of a version the index marks as read fails the check, naming the format and version. A version marked read with no committed sample fails too.
- [ ] A file stating a version with no definition fails naming the format and that version: session-state, lineage entry, and a mapping made to carry a `schema` member.
- [ ] Under the old version number, for each of the three formats, a renamed member, an added one, a missing required one, a changed type and a value outside a closed set each fail as an incompatible change to a published version, naming the format, the version and the member. A missing required member of a nested object is named by its path, `mode.set_by` among those tried.
- [ ] Every produced file goes through the reader niwa's commands use, and each member the definition lists has in the answer the value it has in the file. A reader stand-in that refuses the oldest session-state version, or drops one member's value, fails naming the format and version.
- [ ] With a further version published in a copy of the definitions, marked as written, and a writer and a reader stand-in that handle it, the check passes. With the definition there and the reader refusing it or dropping a member, it fails.
- [ ] A session-state file one version higher than the newest published is reported by the reader as a later version, by name, and each library call that reads the workspace leaves its bytes and path as they were.
- [ ] `go run ./compat/check formats-frozen` fails when a definition the last release holds is edited or deleted, or its index entry changed in anything but `status`, naming the format and the version. It passes when only a status changed or a new version was added. One test does what a careless change would: niwa's writer and the old version's definition changed together, so the file matches its definition, and `formats-frozen` still fails.
- [ ] With no earlier release that holds the index, it prints `formats-frozen: did not run: no-earlier-release`, which `compat/did-not-run.txt` declares already. A shallow clone, or one with no release tag, reports `release-unfetchable`. When the newest release has no index and an older one has it, the command fails.
- [ ] `formats-frozen` takes no flag or argument, wrong usage prints all three usage lines and exits 2, and `compatibility` and `release-notes` print and exit as they do today. It builds nothing and writes only under a temporary folder it removes.
- [ ] `docs/guides/library.md` names the three formats' definitions and how to run both checks by hand, no longer calls `formats-frozen` a check that doesn't exist yet, and no longer lists the mapping and the entry as uncovered. It still says that no workflow runs `formats-frozen`. The `CLAUDE.md` index line follows it.
- [ ] The tests make their repositories in temporary folders with release tags of their own, and sample and fixture ids come from the fixtures' fixed list.

**Check**: Run `go test -count=1 -v ./internal/formatcheck/`: it passes and logs each version it produced for the three formats. In a throwaway copy of the checkout's tracked files with a release tag on its first commit, change one member's JSON name in `SessionMapping` and run the test again: it fails naming `session-mapping version 1` and the member. Edit `formats/session-mapping/v1.schema.json` to match and commit it: the test passes and `go run ./compat/check formats-frozen` exits non-zero, naming `session-mapping version 1`. Put both back: it exits zero.

**Dependencies**: Step 2, Step 3, Step 4, Step 6

**Files**: `formats/index.json`, `formats/session-mapping/v1.schema.json`, `formats/lineage-entry/v1.schema.json`, `formats/session-state/`, `internal/formatdef/`, `internal/formatcheck/`, `compat/check/main.go`, a new file for the command and its test in `compat/check/`, `internal/testutil/fixturews/` where a scenario needs it, a root-package test for the later-version file, `docs/guides/library.md`, `docs/guides/dispatch-lineage.md` or `docs/guides/ephemeral-session-instances.md` for the pointers to the definitions, `docs/guides/program-results.md`, `docs/guides/session-watcher.md`, `docs/guides/authority-grants.md` and `docs/guides/dispatch-interactive-mode.md` where they repeat a replaced sentence, `CLAUDE.md` (the index line for the guide)

### Step 8: a check that could not run says so and fails in CI unless that case is declared

**Goal**: The two conditions no check gives yet, a missing program and no pseudo-terminal, get their callers. `compat/check` prints `<check>: did not run: tool-missing` when git or the go command isn't there, and a standing test that can get no pseudo-terminal prints `<check>: did not run: no-pty`. With `CI` set each fails unless its pair is declared, and neither ever reads as a pass. The step also completes tests of steps 2 to 5 that held less than their criteria say, and gives the verdict's `LookupsStopped` field a test with a real refusal. No library call, no niwa command and no file niwa writes changes.

What the earlier steps left to build on. `internal/checkrun` is the whole helper: four conditions, `Checks()` with the names a check reports itself under, `ReadList` for `compat/did-not-run.txt`, `Report` for a command and `DidNotRun` for a test. Its own tests already show each of the four conditions failing with `CI` set and undeclared, passing when declared, and skipping outside CI (`TestEachConditionFailsInCIUnlessDeclared`), and a list that doesn't read failing in CI. `earlierRelease` in `compat/check/main.go` gives `no-earlier-release` and `release-unfetchable` for `compatibility` and `formats-frozen`, and `TestTheFirstReleaseIsReportedAndDeclared`, `TestEarlierRelease` and `TestWithNothingToCompareTheDefinitionsWith` run them. The list declares both checks with `no-earlier-release`. Nothing gives `tool-missing` or `no-pty`, and `DidNotRun` has no caller. `TestNoTestSkipsItself` (`source_test.go`) refuses `Skip`, `Skipf` and `SkipNow` in every package of its `neverSkip` list.

Six things this step settles:

- git runs from two places: `git` in `compat/check/main.go`, and `output` in `internal/modserve`, which also runs the go command. Both wrap the error with `%w`, so `errors.Is(err, exec.ErrNotFound)` still sees a program that isn't on `PATH`. The mapping to `tool-missing` belongs in one place, `command`, and not at each call. A program that is there and fails stays an ordinary failure.
- `command` asks git for the checkout's root before it runs a check, so with git missing there is no root to read the list from. `checkrun` already finds one by walking up to `go.mod` (`moduleRoot`, unexported). Reuse that, not a second search.
- A command reports itself under the name it has today: `compat-last-release` for `compatibility`, `formats-frozen` for `formats-frozen`. A line may name only the part that didn't run. With git or the go command missing `compatibility` does nothing at all, and `compat-last-release` would name only a part of it, so `Checks()` gets `compatibility` for that case. `go run` needs the go command to start, so that case arises only for a built binary or a `PATH` changed under it.
- `release-notes` keeps failing outright, for a missing program as for a clone that can't say what the last release held: it runs just before a tag, where a line that passes outside CI would be wrong. It reports no did-not-run line.
- The standing tests get their pseudo-terminal from `/usr/bin/script`, in `from` (`outside_standing_test.go`), which today fails with "which needs /usr/bin/script". Only a place with `terminal: true` needs one, so only those cases may report `no-pty`, and the cases with no terminal beside them still run. The test asks for a pseudo-terminal before it runs the outside program, so that a program that fails under one is still a failure and never `no-pty`. `Checks()` gets `standing-terminal` for these tests.
- A guard test catches what somebody could plausibly write by mistake, not every form Go allows. A form nobody would write by accident gets a line in the pull request and no code.

**Acceptance Criteria**:

- [ ] With git missing from `PATH`, `compatibility` and `formats-frozen` each print one line with the check's own name, `did not run` and `tool-missing`. With `CI` set and the pair undeclared they exit 1, with it declared they exit 0, and without `CI` they exit 0.
- [ ] With the go command missing, `compatibility` does the same. `formats-frozen` needs only git, and gives its usual answer.
- [ ] A git or go command that is there and exits with an error is still a failure with its own message, in CI and outside it.
- [ ] `release-notes` with a program missing exits 1 and prints no did-not-run line.
- [ ] With no pseudo-terminal, each standing test case that needs one ends through `checkrun.DidNotRun` as `standing-terminal` with `no-pty`: failed with `CI` set and undeclared, skipped outside CI with the line as its message. The cases that need no terminal run and are judged as before. An outside program that exits with an error under a pseudo-terminal fails the test.
- [ ] For each of the four conditions, one test brings it about for a check it can stop, and finds the line and the outcome with `CI` set and without it.
- [ ] With the last release unreachable (a shallow clone, or one with no release tag), `compatibility` and `formats-frozen` report `release-unfetchable` and fail with `CI` set.
- [ ] On a commit that descends from a release holding the outside program or the index, a run that can't find the earlier copy fails with `compat/did-not-run.txt` unchanged, for each of the two checks.
- [ ] `compat/did-not-run.txt` still holds its two lines and no more: no `tool-missing` or `no-pty` pair is declared.
- [ ] No test of the packages this feature added skips except through `DidNotRun`: `TestNoTestSkipsItself` covers each of them, and a new test package is added to its list.
- [ ] `internal/checkrun` keeps its shape: one function pair, four conditions, one list file. No option, no new command and no flag is added.
- [ ] `docs/guides/library.md` no longer says that no check gives the last two reasons, and says which check gives each. The `CLAUDE.md` index line follows where it says something this step changes.
- [ ] `TestSharedPartsHaveOneOwner` covers every exported function and method this change moved to `internal/authcheck` and `internal/removalpass`. When one of them is missing from its list, the test fails and names it. The test compares its list with what the packages export, and a name left out on purpose has a short reason beside it. `internal/enginebase`, `internal/instancelock` and `internal/sessionlist`, which the test already lists parts of, are treated the same way.
- [ ] That is shown both ways: a planted second definition in `internal/cli` fails the test, and so does a name taken off the list.
- [ ] `TestTheLibraryLeavesTheProcessAlone` also finds `fmt.Print`, `fmt.Printf` and `fmt.Println`, the built-in `print` and `println`, `log/slog`, `syscall.Exit`, and a use of niwa's binary variable through the constant `workspace.NiwaBinEnv`. Each place in the library that has one today is listed with its reason (`internal/watch/containment.go` uses the constant: only `niwa watch` runs that code, no library call reaches it), and the planted file holds every one of them. (Step 2's criterion names the behaviour; the test missed these ways to do it.)
- [ ] `TestNoSwitchReachesACallersPlacement` finds an import of `internal/testhook` in either kind of quotes, and one in backquotes is planted. (Step 4's criterion.)
- [ ] A test fails when the library's standing takes account of the setting that lets some commands run with no terminal. Today's case sets it in the fixture's home, where niwa's own reader ignores it, so it would pass either way. (Step 4's criterion.)
- [ ] `TestTheOutsideProgramNamesItsFields`, which hosted CI runs with the root package's tests, runs `go vet -composites ./...` on the outside program as the tests serve it, folders below it included, and fails when it finds a struct built without field names. It is shown on a planted folder below the program. The hand-written finder of such structs in `usesOf`, and what is planted for it, are gone. (Step 5's criterion.)
- [ ] A test asks `RemovalVerdict` about an instance with a pushed branch that hasn't landed, while a fake GitHub on the loopback address answers with a rate limit. `LookupsStopped` says `rate-limit`, the branch isn't taken as merged, and `WriteJSON` holds the same reason as the field. A second call sends the fake a request again, so nothing is kept between calls. (The field came in with a merge of main.)
- [ ] `docs/guides/library.md` says that `LookupsStopped` is not an answer: `RemovalAnswer` still is, and it can be `AnswerRemoved` with the field set, when a recorded release or another branch covers the commits. It also says that `credentials` doesn't clear by waiting: the login has to be fixed first.
- [ ] No workflow, script or verification-map file changes: wiring the checks into CI is the follow-up's.

**Check**: Build `./compat/check` to a temporary folder. In the checkout, run the binary with `formats-frozen` and a `PATH` that holds no git: it prints `formats-frozen: did not run: tool-missing` and exits 0; with `CI=true` it exits 1 and names `compat/did-not-run.txt`. Then run the new tests of `./internal/checkrun/` and `./compat/check/` and the standing tests of the root package by name: all pass, and none is skipped on a host with `/usr/bin/script`.

**Dependencies**: Step 4, Step 5, Step 7

**Files**: `internal/checkrun/checkrun.go` and its test, `compat/check/main.go`, `compat/check/main_test.go` or `compat/check/formats_test.go`, `outside_standing_test.go`, `outside_test.go`, `source_test.go`, `verdict_test.go`, `docs/guides/library.md`, `CLAUDE.md` (the index line for the guide, if it changes)

### Step 9: niwa's guides say what the promise covers, what it leaves out, and which files stay published formats

**Goal**: `docs/guides/library.md` states all ten things R28 asks for, to a Go program's author and to a niwa contributor. Tests hold the page to the checks: the package it calls covered is the one the compatibility check covers, and the formats, versions and definition paths it lists are those of `formats/index.json`. Another test finds nothing private in the outside program, the definitions or the page. The step also corrects a few sentences earlier steps left short or untrue, and what step 8's review seats listed. So it is documents and tests, with small changes in code beside them. No library call, no niwa command and no file niwa writes changes.

What the page already has, so it isn't written twice: the promise, what a caller must avoid and how a break is declared; the three published formats, the rule for a mapping without a `schema` member and the warning about an older niwa rewriting a later mapping; what the verdict runs and takes, and `LookupsStopped`; how the caller is placed, that a claim only narrows it and that no terminal reads as unknown; the reasons the library returns; how to run each check by hand and which check gives which did-not-run reason; and, in "Changing the library", new functions, modules, documents' members and format versions.

What it lacks, by R28's numbers:

- 1: nothing under `test/` is covered. It says so of `internal/` and "the rest of the module" only.
- 3: the path of each format's definitions.
- 4: every other file niwa writes is not a published format, whatever schema string it carries, and may change at any release.
- 7: a session another program holds reads as gone (R11).
- 8: build against a niwa release no older than the niwa that writes the workspace, and what the library answers otherwise (R12). `later_version_test.go` and the launch records' `later-version` tests show the answers.
- 9: a program in another language uses the commands and their `--json` output, which stay as documented in `docs/guides/program-results.md`.
- 10: how to add a field to an exported struct, and, for a contributor, that a changed constant value is a break. The page says the second only in passing, as "another signature, type or value".
- Beside R28: a second `Release` does nothing; which returned values several goroutines may share (R43: any answer may be read and written out by several goroutines while none changes it; the page says it of `*InstanceLock` alone); which reasons only the library returns; and that the calls read the process's own environment, so a desktop app that wasn't started from a login shell may see another `XDG_CONFIG_HOME`, and other git and forge tokens, than niwa does in a terminal.

Things this step settles:

- The compatibility check has no constant that names the covered package. It reads the module path from `go.mod` (`ModulePath` in `internal/modserve`) and compares the module's root package. The design says the check "names it in a constant": correct that sentence, and have the test ask what the check asks. No constant is added for the test's sake.
- The design's sketch of `Verdict` lacks `LookupsStopped string`. Add it, with the limit of 300 requests in one call, and say beside it that a program asking about many instances has to stop by itself, which is a real difference from one `niwa reap --verdict-only` over the workspace.
- An account name can be an ordinary word: hosted runners use `runner`. The search looks for the name as a whole word, and leaves out a short list, written in the test, of accounts that name no person (`root`, `runner`).
- The outside program, the definitions and the page hold no string shaped like a session id today, so the test's list of allowed ids starts empty. A sample of a retired version may hold only ids that are on that list, and no real path; "Changing the library" says so.
- `hook_evicted_through` in the second version of the session-state definition tells a reader to stop at that time, while niwa's reader goes 120 seconds past it. The 120 seconds are part of the format: the claiming rule in `docs/guides/program-results.md` gives them, and every reader has to use the same number. The sentence is corrected and the code stays as it is. No release holds this definition yet, so the change needs no new version.
- The page says that the library "never ends the process". A configuration file nested too deeply does end it, so the page says that, with a pointer to niwa#1790. The fix isn't this step's.
- Wiring the checks into workflows is the follow-up pull request's. The page keeps its sentence that no workflow runs them, and says the wiring comes later.
- `Use` in `internal/testutil/fixturews` empties the environment, `CI` with it, so a test that called `checkrun.DidNotRun` after it would skip in CI where it has to fail. `Use` keeps `CI` as it found it.

**Acceptance Criteria**:

- [ ] `docs/guides/library.md` holds a statement for each of R28's ten items, and names the session-state file, the session mapping and the lineage entry as the published formats, with the path of each one's definitions. (AC49)
- [ ] The page says what a second lock and a second release do, which returned values goroutines may share, which reasons only the library returns, and that the calls read the process's own environment, with `XDG_CONFIG_HOME` and the git and forge tokens as the examples.
- [ ] Each new statement is true of the code. The summary names the test that shows it, or says how it was checked where no test does.
- [ ] A test compares the package the page names as covered with the one the compatibility check covers. It fails, naming both, when the page names another package, one more, or none. Each is shown on a planted page. (AC50)
- [ ] A test compares the formats, versions and definition paths the page lists with `formats/index.json`. It fails, naming the format, when one is missing on either side or a path differs. Each is shown on a planted page. (AC50)
- [ ] A test searches every file git tracks under `compat/consumer/` and `formats/`, and the page. It fails, naming file and line, for a path under `/Users/` or `/home/`, the name of the account it runs as, and a UUID that isn't on its list. Each of the three is shown on a planted file. (AC58)
- [ ] None of these tests skips, and `TestNoTestSkipsItself` covers each package they are in.
- [ ] The design's sentence on the covered package and its sketch of `Verdict` agree with the code.
- [ ] The description of `hook_evicted_through` says that a dropped entry could have claimed a turn up to 120 seconds after its own time, and that a turn no later than 120 seconds after this time which no entry claims isn't known to be a person's. The member's row in `docs/guides/program-results.md` points to the claiming rule.
- [ ] `docs/guides/program-results.md` tells a program that reads the session-state file itself what a missing file means, in words that don't rest on the `exists` member of a command's output.
- [ ] The page's format-check part links to "Changing the library", and that part links back to the steps for retiring a version. Together they say that adding a version and retiring the old one belong in one change, that the version after the newest is named in `later_version_test.go`, and that a member of a version niwa only reads may need a line in the check's own table of members nothing writes.
- [ ] A test in `internal/testutil/fixturews` shows that `CI` is as it was after `Use`, and that the rest of the caller's environment is gone.
- [ ] `TestSharedPartsHaveOneOwner` knows two more former names, `runPassFunc` and `listSessions`, and reports an entry of `left` that its package no longer exports and a key of `was` that matches no listed name. Both reports are shown on planted lists.
- [ ] The standing case "with no terminal, where some commands may run so" is gone, since it can't fail; `TestTheLibraryLeavesTheUnattendedSettingAlone` holds that promise. `atTerminal` gets its pseudo-terminal the way the standing tests do. The subtests of `TestOutsideProgramStandingWithNoAbsoluteRoot` have names that don't change between runs.
- [ ] What else step 8's seats found is corrected as a comment, a message or a name, with no change in what a test accepts: the reason beside `reviewSettingsEnvKept`; the two failure messages and the comments on `names` and on the unattended setting in `source_test.go`; what `ModuleRoot` finds inside `compat/consumer`; when a caller may set `AskBudget`'s `Limit` and `Stop`; the unread `auth` field in `internal/cli/forge_limit_repro_test.go`; and the two old names in `internal/cli/watch_continuation_live_test.go`.
- [ ] The `CLAUDE.md` index line for the guide names what the page gained.
- [ ] No workflow, script or verification-map file changes, no exported name changes, and `compat/did-not-run.txt` and `compat/breaking.txt` stay as they are.

**Check**: Run the new tests by name: they pass and none is skipped. In a scratch copy of the tracked files, change one definition's path in the page's table: the formats test fails and names the format. Put a `/home/` path in a comment of `compat/consumer/main.go`: the search fails and names the file and line.

**Dependencies**: Step 7, Step 8

**Files**: `docs/guides/library.md`, `docs/guides/program-results.md`, `formats/session-state/v2.schema.json`, `docs/designs/DESIGN-niwa-session-export.md`, a new root-package test file for the page, `source_test.go`, `outside_standing_test.go`, `outside_verdict_test.go`, `internal/checkrun/checkrun.go`, `internal/removalpass/pull_lookups.go`, `internal/testutil/fixturews/` and a test there, `internal/cli/watch_continuation_live_test.go`, `internal/cli/forge_limit_repro_test.go`, `CLAUDE.md` (the index line for the guide)

## Implementation Sequence

The steps run in order in one pull request. Steps 2 and 4 each need only
step 1 and touch different packages; step 3 follows 2, whose instance-path
rule it uses, step 7 follows 2, 3 and 4, since it shows that every library
call that reads the workspace leaves a later-version file alone, and 6, whose
search for the last release it shares, step 5 follows 3 and 4, so the promise it enforces covers all
six answers, step 6 follows 5, step 8 waits for 4, 5 and 7, and step 9 comes
last.

No step touches a path the repository's verification map reserves for an
attended check: `.github/`, `scripts/`, `install.sh`, `.goreleaser.yaml` and
`test/live/`. No step's criterion depends on a workflow run. This pull
request is complete, and green, without the follow-up.

This pull request's body states that no workflow runs the new checks yet: the
comparison with the last release, the comparison of the definitions with the
last release's and the release-notes check run only by hand until the
follow-up merges.

## Criteria and Steps

Every acceptance criterion in `docs/prds/PRD-niwa-session-export.md`, once.
Where a row lists several steps, each meets the part that concerns the calls
or engines it adds, and the last one completes the criterion. "Follow-up" is
the follow-up pull request below.

| Criterion | Met by step | What lands there |
|-----------|-------------|------------------|
| AC1 | 1 | The outside program builds on every release platform, served as a module version |
| AC2 | 1, 2, 3, 4, 5 | Every call made with no niwa binary on `PATH`, complete once every call is in one tree |
| AC3 | 1 | The sessions document for the registry and for one workspace |
| AC4 | 3 | One launch record per dispatch, unreadable ones listed |
| AC5 | 3 | No caller key in a launch record |
| AC6 | 2 | Equal verdict documents |
| AC6a | 2 | An instance the read didn't finish judging |
| AC7 | 2 | The verdict's programs, files and cancellation |
| AC8 | 3 | Equal authority documents |
| AC8a | 2, 3 | One instance path rule: the verdict and the lock, then authority |
| AC9 | 1, 3 | Absent and unreadable things: sessions, then authority |
| AC10 | 3 | The reads write nothing |
| AC11 | 1 | A held session reads as the stopped one |
| AC12 | 1, 3 | Later versions: session state, then launch records |
| AC13 | 2 | Refused while `niwa resume` holds the instance |
| AC14 | 2 | Commands and a second program refused in turn |
| AC15 | 2 | Release, and release by process end |
| AC16 | 2 | No parameter that names a lock file |
| AC17 | 2 | Not supported and failed outcomes |
| AC18 | 2 | The verdict under a held lock |
| AC18a | 2, 3 | The library's own reasons: holder name and lock, then session id |
| AC19 | 4 | A person at a terminal |
| AC20 | 4 | A dispatched session claiming to be a person |
| AC21 | 4 | An agent niwa can't identify |
| AC22 | 4 | Narrowing claims, an unrecognized one included |
| AC22a | 4 | An agent's child with its variables removed |
| AC22b | 4 | No narrowed standing is raised to a person |
| AC23 | 4 | No terminal reads as unknown |
| AC24 | 2, 4 | The functional build tag changes nothing: the verdict, then the standing |
| AC25 | 4 | The standing call's parameters, and no exported variable but errors |
| AC26 | 1, 2, 3, 4 | The program's own streams and exit status, for each call as it lands |
| AC27 | 1, 2, 3, 4 | The source test, over each package as it joins the library |
| AC28 | 5 | The outside program calls all six answers |
| AC29 | 5 | A rename fails even with the program edited to match |
| AC30 | 5 | Each kind of break fails by name |
| AC30a | 5 | Compatible changes pass |
| AC31 | 5 | A declared rename passes |
| AC32 | 5 | Declarations between releases |
| AC33 | 5 | Declarations after a release |
| AC34 | 6, follow-up | The notes check, then its place ahead of the tag |
| AC35 | 5 | Raised Go and dependency versions pass |
| AC36 | 1, 7 | Definitions: session state, then the other two |
| AC37 | 7 | The mapping's first version |
| AC38 | 7 | niwa's readers give back every member |
| AC39 | 7 | An unpublished version fails |
| AC40 | 7 | A change under an old version fails |
| AC41 | 7 | An edited or deleted definition fails |
| AC42 | 7 | A new version passes with its definition and reader |
| AC43 | 7 | Every written version and member is produced |
| AC44 | 7 | The reader keeps the oldest version |
| AC45 | 7 | A later version is left alone |
| AC46 | 1, 2, 3 | The three commands print what they printed, after each engine moves |
| AC47 | 1, 2, 3, 4 | The existing suites pass unchanged, after each move |
| AC48 | 1, 2, 3 | One implementation, shown by a marker: sessions, verdict, authority |
| AC49 | 9 | The guide's ten statements |
| AC50 | 9 | The guide's lists compared with the checks' |
| AC51 | follow-up | Both checks run on a change to the program, a definition or a check's files |
| AC52 | follow-up | Both checks required on a release commit |
| AC53 | 8 | Each did-not-run condition |
| AC54 | 8 | An unreachable last release |
| AC55 | 8 | The first-release case and its expiry |
| AC56 | 8, follow-up | No other way to skip a test, then no conditional workflow step |
| AC57 | 1, 2, 3, 4, 5 | No C compiler, and the committed module list, complete once every call is in one tree |
| AC58 | 9 | Nothing private in the program, the definitions or the guide |
| AC59 | 2, 3, 4, 5 | Overlapping calls under the race detector: the listing, the lock and the verdict, then authority and launch records, the standing, and every call with every other |

## Follow-up Pull Request

A second, small pull request wires the checks this plan builds into the
repository's workflows. Every path it touches outside the guide is one the
verification map reserves for an attended check, so it stays a **draft**
until a person has done that verification. It isn't a step of this plan, and
nothing in the steps waits for it.

Until it merges, no workflow runs the compatibility check, the comparison of
the published definitions with the last release, or the release-notes check;
a person runs them by hand. niwa's existing test jobs already run the
checks' own tests and the format tests that need no history, since those are
ordinary Go tests, but only on a change to a path the test workflow lists.
`formats/**` isn't one, so a pull request that changes only a definition runs
no format test until this one merges. The criterion that the checks run on
such a change (AC51) is therefore this pull request's alone.

It holds:

- a library-checks workflow under `.github/workflows/`, with no path filter,
  that runs `compat/check compatibility`, `compat/check formats-frozen` and
  `go test ./internal/formatcheck/`;
- a job in the release preparation workflow, ahead of the job that tags, that
  writes the draft release's notes to a file and runs
  `compat/check release-notes` on it;
- the library checks added to the checks required on the release commit;
- the library guide's sentence on where the checks run.

It is done when:

- [ ] A pull request that changes only the outside program, one that changes only a published definition and one that changes only a check's own files each show the compatibility check and the format check run, the format tests included, with full history and tags fetched and no step or job under a condition, and a failing check turns the run red.
- [ ] Preparing a release whose draft notes leave out a declared break stops before the tag exists, and goes ahead once the notes list it under "Breaking changes".
- [ ] The library checks are among the checks a release requires on its commit, and niwa's existing test that every required check is a real job that can run passes.
