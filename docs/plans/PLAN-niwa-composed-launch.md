---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-composed-launch.md
milestone: "niwa-composed-launch"
step_count: 11
---

# PLAN: niwa-composed-launch

## Status

Active

## Scope Summary

niwa's Go library gains five calls. A program prepares an instance, registers a
session it chose the id of, gets the session's launch, starts it itself, and confirms
that niwa's hooks ran. It gets the launch again at every later start. `niwa dispatch`
gains an option that prints the launch it would make. Nothing else about niwa's
commands changes.

The requirements are in `docs/prds/PRD-niwa-composed-launch.md` and the approach in
`docs/designs/DESIGN-niwa-composed-launch.md`. The code builds on the library of
[tsukumogami/niwa#1653](https://github.com/tsukumogami/niwa/pull/1653), called "the
library's plan" here.

Steps 1 to 3 are [the trial](#the-trial), a unit of its own. All of it lands in one pull
request: the later steps continue the trial's branch, and steps that run side by side
are branches merged into it.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path once: a program in a module of its own
prepares an instance on a fixture workspace, registers, composes, and starts a
stand-in for Claude Code from the launch alone. Step 2 does it again from a second
process. Step 3 adds the proof that hooks ran. That's the smallest set that gets one
session started, turned, stopped and resumed. Each later step adds one behaviour to
that path.

Dispatch code moves in the step whose behaviour first needs it, and no earlier. The
library's own steps edit the same files, so each move is as small as its step allows
and is a commit of its own.

**How a move is shown to change nothing.** Before the first move, step 1 records what
`niwa dispatch` and `niwa resume` hand the stand-in and write to disk: arguments,
environment, settings and records, with times and ids replaced. It does so for each
flag that changes a launch, one at a time, in a workspace that skips permission
prompts and one that doesn't, with and without machine defaults, a default profile, a
declared environment and a dispatching session. Every later step runs that test and
changes none of the recorded files. A source test fails when a moved function has a
second definition.

Steps 1 and 2 are detailed. The plan's owner details each later step after the one
before it is done.

## Steps

### Step 1: an outside program starts a stand-in session from a launch niwa composed, and niwa keeps and lists the session

**Goal**: A Go program in a module of its own calls `PrepareInstance`, `RegisterSession` and `ComposeLaunch` on a fixture workspace, then starts the stand-in for Claude Code from the launch's folder, program, arguments and environment. The request offers the task, name, model and permission mode. niwa's session listing shows the session, and a removal pass a day later leaves its folder. `niwa dispatch` runs the code this step moves and behaves as before.

**Acceptance Criteria**:

- [ ] Before any code moves, a commit of its own adds the test that records what `niwa dispatch` and `niwa resume` hand the stand-in and write, over the cases the decomposition strategy lists. It also writes down the values allowed to differ between a dispatch and a composed launch. No later commit of this step changes a recorded file.
- [ ] The moves are only these. To `internal/provision`: `provisionInstance` and what it calls, with the instance's name. To `internal/launchplan`: the environment shape, niwa's own telemetry attributes, the settings document's rendering, the choice of model and permission mode, the approved tool servers, the plugin folders niwa itself delivers and the resume hook. To `internal/launchreg`: the making of the dispatch id and caller key, the pending marker, and the writes of the authority record, lineage entry, launch record and mapping. To `internal/admission`: the typed reading. To `internal/githubclient`: the check of `NIWA_GITHUB_API_URL` and the client the token is sent with. To `internal/clidoc`: the constants of the library's own reasons. `internal/childoutput`, which keeps a failed child's output apart from its message, is new. To `internal/removalpass`: the list of names niwa generates, `provisionedNamesFromConfig`; the comment in `removal_begin.go` that says the marker is never an input to a keep rule is corrected with it. A source test finds one definition of each. In `internal/workspace`, the create takes the niwa path and the pending marker as arguments and reports a failed child with its output apart from its message; its other callers pass what they use today. None of the new packages names a standard stream, ends the process or reads the running executable's path. `internal/launchreg` never imports `internal/removalpass`, which reads what it writes, and the reader of the `hook-niwa` folder is in `internal/workspace` or a package below it, since an apply, a clone and a new worktree need it there. The source test checks both.
- [ ] The niwa path that every hook of a prepared instance and its `NIWA_BIN` carry is the link in the design's `hook-niwa` folder, and the link leads to the path the program named. Hooks still look on the PATH first.
- [ ] Prepare returns an existing folder with a dispatch-shaped name, and the stand-in has recorded nothing but the version question niwa asks it.
- [ ] For the same request, every argument, variable, settings key and hook that `niwa dispatch` hands the stand-in is in the run started from the launch alone, except those a fixed list in the test names. The model and the mode are compared from the request, the machine and the workspace in turn, and the name from the request. Each later step only shortens the list, apart from what the hook marks add. The settings file enables the approved tool server and disables none.
- [ ] The first message equals a task with newlines, quotes, a leading `--` and non-ASCII text, byte for byte.
- [ ] After registering, the library's session listing shows the session with its instance and dispatch id, and the holder record holds the program and copy id. The instance survives a removal pass run a day later.
- [ ] With the process killed after each of registering's writes, the hold is there whenever a session record is.
- [ ] Registering again with the same values returns the same dispatch id. Another instance, holder or session id is refused, and so is a session id that a mapping, a launch record or a conversation has; the first registration's records are unchanged. Two registrations of one id at once leave one winner. After a kill part of the way, a new process registers the same session id and holder with a new instance, and the old folder is no longer held.
- [ ] A registration refused for a malformed session id succeeds on the same instance with a good one, and so does one that failed at each of its writes. One stopped between two writes keeps its instance through a pass run after the wait. One made after a pass took the instance gives `instance-gone`.
- [ ] In a workspace whose root holds a grant and a level, the session's authority check answers none and strict, and dispatching from it is refused.
- [ ] Prepare refuses, before anything is created and each with its own reason: no niwa path, a bad one, a workspace root with a quote or a control character in its path, no configuration, a broken one, low disk with both amounts, no Claude Code on the caller's PATH, any authority asked for, a mode it can't use, and a variable that differs from the process's or, for one that moves a folder, is set on one side only.
- [ ] For each of the four modes the machine and workspace can settle on, a request naming that mode or a stricter one is accepted and each looser one is refused. On an `auto` machine a request naming none is refused, `plan` and `default` are accepted and the other two refused. On a `dontAsk` machine every request is refused. The error for a mode niwa can't use has the modes the request may name as a field: `plan` and `default` on the first machine, none on the second.
- [ ] With cloning, the settings write, saving the instance's state and a plugin delivery that fails the create each made to fail, no folder is left and no Claude Code trust entry for it. A setup script that fails leaves the instance, a warning and an entry in `StepFailures`. The error names the step, the program and its exit status. What the child printed is in none of the error's formatted, encoded or logged forms, and only its `Output` method returns it.
- [ ] A value planted in a variable of the calling process that the caller's variables leave out reaches neither the launch, a file niwa writes nor a message. A value planted in the caller's variables is in the launch's environment, and it and the task are in no file or message, after success and after each refusal. The variable the workspace removes is gone, the shell is the one the program named, and every variable niwa owns that was inherited from another session is dropped.
- [ ] Across every call, nothing is printed, and the process's environment and working folder are unchanged. The create takes a writer and passes it to each place it reaches that writes to standard error by itself today: `internal/workspace/workspace_context.go:473`, `internal/workspace/apply.go:1226` and `internal/config/swaprecover.go:18`. The commands pass standard error, so they print what they print now.
- [ ] The settings file's mode admits only its owner, and the arguments hold neither the caller key nor the task. An unregistered instance survives a removal pass just inside the wait and is taken by one just past it, and so is what a prepare left that was killed during cloning or after niwa's files were written. A file in that leftover whose name isn't one niwa generates keeps the folder. What a killed dispatch leaves is judged as before, with one change: the temporary file of its authority record counts as niwa's own once it is ten minutes old, so that file alone no longer keeps the folder. With the hold deleted and the session over, the settings file alone doesn't keep the folder.
- [ ] The library's guide describes the three calls, their reasons, who ends a hold, and the trial's limits.

**Check**: Run `go test -count=1 -v -run 'ComposedLaunchFirstStart|DispatchRecorded' ./...` and see both run, not skip. The first builds the outside program, runs it on the fixture workspace and reports the stand-in's one recorded run and the listed session. The second reports every recorded dispatch and resume case equal.

**Dependencies**: None

**Files**: `prepare.go`, `register.go`, `compose.go`, `errors.go`, `source_test.go`, `compat/consumer/`, `internal/provision/`, `internal/launchplan/`, `internal/launchreg/`, `internal/admission/`, `internal/workspace/`, `internal/config/`, `internal/removal/`, `internal/removalpass/`, `internal/cli/`, `docs/guides/library.md`

### Step 2: the outside program, restarted, gets the session's launch again and resumes it

**Goal**: A second process, given only the folder, the session id, the shell and the caller's variables, calls `ComposeResume` and starts the stand-in, which records a resume of the same session. A session that was registered and never started comes back as a first start.

**Acceptance Criteria**:

- [ ] After the machine's and the workspace's model setting and one of the caller's variables change, the second process's launch equals the first apart from that variable, an empty first message, and naming the session to resume in place of the one to create.
- [ ] With the named niwa's folder renamed, a resume that names the new path leaves the link leading there and every hook file unchanged. One that names a bad path gives `niwa-path-invalid`, and one that names none succeeds with a warning. After each refusal in this step the link and the records are as they were.
- [ ] For each of the sixteen pairs of recorded and current modes, the resumed mode is the stricter. With the machine's setting now `auto` or `dontAsk`, it's the recorded mode, with a warning.
- [ ] A session registered a day ago, never started, with several removal passes since, comes back with its task as a first start when the program says it never started. A launch record of the same age with no transcript and no hold is removed by the same passes.
- [ ] A task without `NotStarted` is refused. `NotStarted` for a session with a conversation gives `session-started`, and the same call without it and without a task then succeeds. No `NotStarted` and no conversation gives `transcript-gone`, and a transcript folder that can't be read gives `state-unknown`.
- [ ] After `transcript-gone`, the same call with `NotStarted` and no task succeeds and sends nothing: the first message is empty, and the stand-in creates the session under the same id.
- [ ] After a kill following each of registering's writes but the last, `ComposeResume` in a new process gives `session-not-registered`. After the last, with `NotStarted`, it returns the first launch.
- [ ] The task and the caller's planted value are in no file or message after a resume and after each refusal. A caller's variable that differs from the process's is refused.
- [ ] A folder that's gone gives `instance-gone`, an unknown session `session-not-registered`, and a holder record whose folder or ids disagree with the call or the other records is refused: `session-not-registered` when it names another folder, and `invalid-record` when its dispatch id isn't the one in niwa's other records.
- [ ] A configuration of the workspace or the machine that can't be read gives `failed`, with the cause in the message. So does a plugin folder niwa gave the session that's gone, and the message names the folder.
- [ ] With room below the floor the call succeeds, and no removal pass has run. No Claude Code on the caller's PATH gives prepare's reason.
- [ ] `ComposeResume` refuses a program inside an agent's session with `inside-agent-session` and one niwa can't place with `caller-unplaced`, both still trial names, by the one function `PrepareInstance` calls. The message reads right for a resume too. After each of the two refusals the session's records and the instance's folder are as they were, and the same call from outside an agent's session then succeeds. `RegisterSession` and `ComposeLaunch` don't make the check.
- [ ] In a workspace that skips permission prompts, a launch request that names `default` is accepted and `default` is in the launch's `Args`.
- [ ] `PreparedInstance` has `PermissionMode`, equal to the later launch's, and it and `Launch` have `PermissionModeFrom`: `request` when the request names a mode, else `machine` or `workspace` for the setting that decided, and empty when nothing sets one. On a resume it is `recorded` when the recorded mode is stricter or equal, `machine` or `workspace` when the current one is stricter, and empty when `default` takes a looser recorded mode's place because nothing sets one now. When `PermissionMode` is empty, `PermissionModeFrom` is empty too, for every pair of recorded and current modes. The guide has both fields, and says that the second is a trial name and that empty means nothing set a mode, which is no error.
- [ ] A prepare that fails after its create asks the removal rule before it removes the instance. A commit that only a setup script's clone holds is still there after the failed call, whose message names the folder kept and why, and a later removal pass judges that folder as it does any prepared one. With nothing to keep, the call leaves no folder and no link, as today. This is a commit of its own.
- [ ] While another niwa command holds the instance's lock, `RegisterSession` and a `ComposeResume` that has something to write under it give `instance-locked`. After that refusal the settings file, the marks, the records and the link are as they were, and the same call succeeds once the lock is free.
- [ ] `Holder.Program` and `Holder.CopyID` each take 1 to 64 letters, digits, `.`, `_` and `-`. An empty one, one of 65 characters, and one with a space, `:`, `/`, `@` or a character outside ASCII are each refused with `holder-name-invalid`, and nothing is written.
- [ ] The sweep of worktrees made by niwa's worktree hook skips a held instance, and a hold marker it can't read counts as held. An unchanged worktree there whose session has been idle for longer than the sweep's wait is still there after a sweep, and the session resumes in it. In the same run the same worktree in an instance without the hold is removed as today. This is a commit of its own.
- [ ] After that commit, the limit on the trial build's own sweep, under "Running the trial beside an installed niwa" and in the library's guide, covers only sessions whose instance has no hold. The limit on an installed release's sweep stays as it is.
- [ ] The library's guide describes `ComposeResume`, its reasons, and what `NotStarted` with no task is for. Its limits say that a program must not hold the instance's lock around these calls, since a second take is refused even in the same process, and that a later `RegisterSession` is expected to take the instance's path, return whether the session is running and keep no holder record, so a program should keep its call to it in one place.
- [ ] `niwa resume` replays recorded values with the function this step shares, and the recorded dispatch and resume cases are unchanged.

**Check**: Run `go test -count=1 -v -run 'ComposedLaunchResume|DispatchRecorded' ./...` and see the stand-in's two recorded runs, the first creating the session and the second resuming it, and every recorded case equal.

**Dependencies**: Step 1

**Files**: `compose.go`, `errors.go`, `compat/consumer/`, `internal/launchplan/`, `internal/launchreg/`, `internal/cli/resume.go`, `internal/cli/instance_resumed_hook.go`, `internal/cli/reap_worktrees.go`, `internal/removalpass/launch_records.go`, `prepare.go`, `register.go`, `source_test.go`, `docs/guides/library.md`, `docs/plans/PLAN-niwa-composed-launch.md`

### Step 3: a start whose hooks didn't run is refused by `ConfirmHooks`, on a first start and on a resume

**Goal**: The outside program starts the stand-in from a launch niwa composed and calls `ConfirmHooks` before it sends anything. The stand-in runs the start hooks of the folder it starts in and of the launch's settings file, as Claude Code does. The call returns nil when both ran in that start. When either didn't, it gives `hooks-not-confirmed` and names the missing one, and the program ends the process without having sent the task. A resume works the same, also in a worktree and after `niwa apply`.

**Acceptance Criteria**:

- [ ] The two start hooks, `niwa instance context` in the settings of the folder the session starts in and `niwa instance resumed-hook` in the launch's settings file, each write a mark in `<root>/.niwa-launch/starts/`, named by the session id, the launch's `StartID` and the place the hook was loaded from. Each does it before anything else, so one that fails afterwards has still left its mark. Neither prints more than it does today, except for the text the first one gives in a clone or a worktree, which the sixth criterion describes.
- [ ] `ConfirmHooks` succeeds with both marks. With none, with either one alone, and with both of an earlier start, it gives `hooks-not-confirmed`, and the message names each missing mark's place. It gives up after 30 seconds, or when its context ends if that comes first, and it sees a mark written while it waits. A launch no compose call returned in this process gives `failed`: compose sets an unexported field on the `Launch`, and the library keeps no list.
- [ ] A `Launch` is for one start and gets one answer. After `ConfirmHooks` confirmed it, refused it, or was cut off by the program's own context, a second call for it or for a copy gives `failed`, though both marks are there by then, and the message says to end every process started from it and then compose again. Of two calls at once one is confirmed. The guide and the design name the limit: two processes started from one `Launch` before the one call are confirmed on the marks of either.
- [ ] A hook writes a mark only when `NIWA_START_ID` has the exact shape niwa generates and the session Claude Code names has a finished holder record. A planted value with a path or a link in it writes nothing outside the folder, and nothing at all. A second session started inside the held one inherits the variable and writes no mark.
- [ ] The `starts` folder gets the checks of niwa's other stores: one that is a link, or that others can write to, takes no mark, and the call then gives `failed`. A compose removes marks more than an hour old and no newer one. A refused compose removes none.
- [ ] In a composed launch the settings file's hook matches `startup|resume|clear|compact`. It records a resume in the session's state only on a resume, as today. The check of a recorded launch accepts that form for a session with a finished holder record only, and only with this instance's own link as its path; the trial's own `niwa resume` accepts such a record too. `ComposeResume` refuses a recorded launch whose hook has the earlier form, matching `resume` alone, with `invalid-record` and a message that says so. A dispatched session's hook entry is unchanged, and the recorded dispatch cases are equal.
- [ ] Every clone and worktree of a prepared instance has the first hook in its own settings, where today only the instance's root has it. What it prints there says that the folder is part of an instance and isn't its root. An instance that wasn't prepared gets no such entry in any clone or worktree, and its files are byte for byte what they are today.
- [ ] After `niwa apply`, after an apply that adds a repository, and in a worktree made later by the command and by the worktree hook, every niwa hook and `NIWA_BIN` in a prepared instance still name the instance's link, and the start hook is there. A `hook-niwa` folder left by an earlier instance of the same name counts for nothing. When the folder is there and niwa can't tell whose it is, the apply stops before it writes a hook, names the folder and says what a person can do next. A worktree `niwa worktree create` makes then is there without niwa's hooks, and the command's error says that, that its gate is one of them, and what to do; the worktree hook takes the one it made away again and says so. That holds for the trial, in which no session a program holds can be resumed there; the version that ships decides again whether making the worktree should stop. An instance without that folder applies exactly as it does today.
- [ ] A session whose conversation moved to a worktree of the instance is resumed there, and the call succeeds with that folder's mark. With the start hook taken out of that folder's settings, `ComposeResume` gives `hooks-missing` and changes nothing. The same holds for the instance's root.
- [ ] With another niwa first on the PATH that knows neither hook, the call gives `hooks-not-confirmed`. That niwa's help text reaches the session's context from neither hook.
- [ ] An inherited `CLAUDE_CODE_SIMPLE` is left out of a first start's variables and of a resume's, each with a warning, and the call then succeeds. Started with that variable put back, the stand-in runs no hook and the call refuses the start.
- [ ] After a refused start the program ends the process, asks again with `NotStarted` and the same task, and the new launch is confirmed. The task reached the stand-in once. When the stand-in wrote the conversation's file before any message, that call gives `session-started`; the program asks again without `NotStarted` and the task, sends the task itself once the resume is confirmed, and it too arrives once.
- [ ] **A program opened from the desktop.** A fixture test starts the outside program with no controlling terminal and nothing in its environment but `HOME`, `PATH`, `SHELL`, `USER`, `LOGNAME` and `TMPDIR`. The process that started it has exited, and the program begins only once it has: on macOS launchd is its parent, and the test checks that; on Linux it's init or the process that adopts orphans there, which the test's log names. `PrepareInstance` succeeds. The same start with one agent variable set gives `inside-agent-session` and creates nothing. Nothing is installed in launchd, and no app is opened.
- [ ] **Other chains above the program.** Rows over a made-up process table in `internal/callerplace` have one more ordinary process of the same user, with no variables, between the program and launchd, as the Finder or a login item would be: nothing marks an agent, so the program isn't refused. The same row with an agent variable on that process reads as an agent, and with an environment that can't be read as unknown.
- [ ] The step's record says which chains a real process showed (the program straight under launchd or init) and which only the made-up table did (one ordinary process between them). It says that no real Finder, login or restart start was tried, and that no real Claude Code was started.
- [ ] What depends on Claude Code running its start hooks before the first message arrives is in one place: the order in which the outside program confirms and sends, and the guide's one passage on it. The guide and the design say that this is unproven, and that it's unproven too whether the conversation's file is there before the first message. `Launch` gets no `OpeningMessage` in this step.
- [ ] `EndHold` ends the hold on a registered session, in this process or a later one. The hold marker is gone, the holder record has `released_at`, the folder is still there, and the next pass past the wait judges it by the ordinary rules. After it, `ComposeLaunch`, `ComposeResume` and `RegisterSession` for that session are each refused. The same call again succeeds. A marker that was there before the session was registered stays.
- [ ] `EndHold` changes nothing and gives `session-running` while a process works in the instance, and while one that works elsewhere is recorded by Claude Code as the session's. It gives `state-unknown` when the processes can't be listed or a running one's record can't be read, `session-not-registered` for another holder, folder or session, and `instance-locked` while another niwa command holds the lock. The design and the guide say which process it can't find.
- [ ] The library's guide describes `EndHold` and `ConfirmHooks`: after every start and before anything is sent, its two reasons, that an error means ending the process, that a program which stops between starting a session and confirming it ends that process and composes again, that it doesn't show that each guard works or that hooks stay on, and that a niwa first on the PATH has to be the trial's. The clean-up list under "Running the trial beside an installed niwa" is run once on a fixture as written, and leaves nothing of the session, its marks included.

**Check**: Run `go test -count=1 -v -run 'ConfirmHooks|EndHold|DesktopStart|WalkAncestry|DispatchRecorded' ./...` and see each run, not skip. The first starts the stand-in from the outside program and reports one confirmed first start, one confirmed resume and each refused start with the mark it lacked. The second reports the program's parent and both answers of `PrepareInstance`. The last reports every recorded dispatch and resume case equal.

**Dependencies**: Step 2

**Files**: `confirm.go`, `end_hold.go`, `compose.go`, `resume.go`, `errors.go`, `source_test.go`, `compat/consumer/`, `test/standin/agent/main.go`, `internal/launchreg/`, `internal/launchplan/hooks.go`, `internal/launchplan/record.go`, `internal/launchplan/start_dir_hooks.go`, `internal/clidoc/library.go`, `internal/workspace/`, `internal/cli/instance_context.go`, `internal/cli/instance_resumed_hook.go`, `internal/cli/session_lifecycle_cmd.go`, `internal/callerplace/ancestry_test.go`, `docs/guides/library.md`

### Step 4: every value a person can give `niwa dispatch` about a launch reaches the composed session by the same rules

Profile, purpose, skill, brief, interactive and message acceptance each equal what a dispatch given the same inputs hands the stand-in, from the request, the machine and the workspace in turn; the program's plugin folders come after niwa's; the environment's attributes merge the person's settings, the caller's and niwa's own with `niwa.host.name` last, while the settings file's hold none of the caller's; and a resume keeps them all, but takes the program's plugin folders from the call when it names them, refuses when a recorded one is gone, and, killed or failed after each of its writes, gives the right launch when the same call is made again.

### Step 5: a removal pass clears a registration cut short once the wait is over

A pass past the wait clears what a program killed after any of registering's writes left, one inside the wait or beside a running registration leaves it, a finished registration, a trimmed build tree in a held folder and another holder's records are never touched, and an instance's holder record, hook folder and marks go with it when a pass removes it or finds it gone.

### Step 6: preparing an instance removes the workspace's finished units first

A finished unit is gone after prepare, by the pass the commands run, and a pass that fails yields a prepared instance and a warning.

### Step 7: a prepared instance's hooks run the niwa the program named

The named niwa runs even with another on the PATH, the PATH's runs once the named one is gone, both still hold after `niwa apply`, in a new worktree and after a resume that names a new path, niwa's gate refuses a write to the link and to the file it leads to, a niwa run through the link writes its resolved path into any other instance's files, and a dispatched instance's hook files are unchanged.

### Step 8: git, setup scripts and the secret store's command run with the caller's variables and nothing of the program's

Each child records the caller's planted variable and not the program's, niwa's own clone token and the forge address it goes to both come from the caller's variables, the process's environment is unchanged afterwards, only the four variables that move folders must still agree, one set on one side only counting as different, and the library's documented rule on the process environment is amended.

### Step 9: the session is told its authority, on a first start by the launch and later by niwa's hook

The text is in the system prompt of a first start, and of one said never to have started, it says that a later statement replaces it, and it's absent from a resume's launch.

### Step 10: `niwa dispatch --print-launch` shows the launch it would make and leaves nothing behind

It prints the mode, model, plugin folders, settings and variable names without a value, marks what can't be known yet, says whether the disk floor would refuse the launch, leaves the workspace and niwa's folders byte-identical, and is the only change to the command list, with help that says its output isn't a way to start a session.

### Step 11: twenty overlapping launches and every documented reason hold under the library's own checks

Overlapping sequences beside a running pass, under the race detector, each give the result they give alone, print nothing and leave the process's environment and folder unchanged, the compatibility check covers the five calls, and a test fails when a call returns a reason its documentation doesn't name.

## Implementation Sequence

### The trial

The trial is steps 1 to 3. It's a unit of its own, and it can start as soon as this
plan is reviewed, on the library's branch as it stands: commit
`05dacc8cf3b36a0054466c3a8b9825bad386fc3a` of `impl/niwa-session-export`, which holds
step 1 of the library's plan and has moved the instance lock and the removal pass to
packages of their own. The trial takes the lock from `internal/instancelock`. Step 3 is last and touches the first two
only at `ComposeLaunch` and `ComposeResume`, because one fact it rests on is still
open: whether the start hooks run before the first message arrives.

**It stays a trial.** It lives on a branch, is tried only on throwaway sessions, never
goes into a niwa release, and is never pointed at real work, because `niwa retask` and
`niwa resume` could start a second copy of a session it registered. `niwa wake run`
could too, and so could a session watcher that's armed to act and a change to the
session's authority, since both stop a session and wake it again.

**What has to exist before that limit can go.** `niwa resume`, `niwa retask` and
`niwa wake run` have to refuse a session that a program holds, before they start or
stop anything, and so do the watcher and the authority change. All of them find their session through one function, `resolveWorkerAt` in
`internal/cli/resume.go`, so one check there on the holder record covers them. It
belongs to a later design. The finished library carries the same risk, so the release
that first ships these calls has to hold that check too. Work on what sessions opened elsewhere are called, in
[tsukumogami/niwa#1696](https://github.com/tsukumogami/niwa/issues/1696), doesn't lift
the limit.

**What it leaves out, and the step that adds it.**

| Left out | What the trial does instead | Added by |
|----------|-----------------------------|----------|
| profile, purpose, skill, brief, interactive, messages, plugin folders, the person's own attributes | refuses a request that sets one; skips a workspace's default profile and a machine's message default, each with a warning | 4 |
| the program's name among the attributes | niwa's own attributes only | 4 |
| dropping the holder record, hook folder and marks of a removed instance | they stay; the clean-up list below removes them | 5 |
| a removal pass clearing a registration cut short | only registering the same session id again clears it | 5 |
| the removal pass in prepare | finished units wait for the next niwa command | 6 |
| hooks that run the named niwa first | hooks run the PATH's first. The trial's niwa has to be first there, or `ConfirmHooks` fails | 7 |
| the caller's variables for git and scripts | each variable passed has to equal the program's own. One left out still reaches git, setup scripts and niwa's own token read, so a program must hold no credentials there | 8 |
| the authority text on a first start | the session isn't told until a resume, when niwa's hook tells it. It has none and the strict level all the same | 9 |
| the print option | nothing | 10 |
| refusing a resume of a session that's open elsewhere | nothing. The program checks for itself just before it resumes | later work, outside this plan, once tsukumogami/niwa#1699 gives niwa a way to read it |
| the check of overlapping launches and of every reason | the trial's own steps test their own | 11 |

**What a crash leaves in the trial.** A program that dies during or after prepare
leaves a folder the next niwa command's pass takes after the wait. One that dies
between registering's first write and its second leaves the same and a small holder
record. One that dies after the second and before the last leaves a held folder. It's
freed when the program registers the same session id again, which it can do after a
restart with a new instance; otherwise a person deletes `.niwa/dispatch-retain`, since
`EndHold` needs a finished registration. After
the last, the session is registered, and `ComposeResume` returns its launch.

All of the trial's code stays in the later steps, apart from the rule that every
variable must agree.

### Running the trial beside an installed niwa

**Building it.** In a checkout of the trial's branch, this puts the build in a folder of
its own and leaves the installed niwa alone:

```bash
mkdir -p "$HOME/niwa-trial/bin" && go build -o "$HOME/niwa-trial/bin/niwa" ./cmd/niwa
```

Start the program from a terminal with that folder first on its PATH:
`PATH="$HOME/niwa-trial/bin:$PATH" <program>`. The program passes that build's path as
`NiwaPath`. A program that takes on the login shell's variables loses the PATH it was
started with, so after that it puts the trial's folder first again, in its own PATH and
in the PATH it passes in `Env`. The two have to be equal.

**First, make a workspace root of its own.** Only the trial's build is ever run in it.
The installed niwa runs its removal pass, and its sweep of the worktrees niwa's worktree
hook made, by itself before every create, dispatch and staged review in a workspace, and
that sweep doesn't look at the hold, so it can take a worktree a held session needs. In
a folder that is in no other workspace:

```bash
mkdir -p "$HOME/niwa-trial/work" && cd "$HOME/niwa-trial/work"
d="$PWD"; while [ "$d" != / ]; do ls "$d/.niwa/workspace.toml" 2>/dev/null; d="$(dirname "$d")"; done
"$HOME/niwa-trial/bin/niwa" init trial
```

1. The second line has to print nothing. If it names a file, the folder is inside that
   workspace: use another one. `niwa init` refuses a folder inside an instance, and not
   one that is only below another workspace's root.
2. `niwa init` makes `trial/`, which is the root the program passes as `WorkspaceRoot`,
   and registers the name `trial`. If that name is taken, use another. Don't pass
   `--rebind`, which takes the name from the workspace that has it.
3. Declare the repositories to try it on in `trial/.niwa/workspace.toml`.
4. From then on, run the installed niwa neither in that folder nor with that
   workspace's name (`niwa create trial`), and install no `niwa watch schedule` for it.

**Why it needs its own.** Read against release v0.67.17, nothing the trial writes
makes the release fail for another session, as long as each file is well formed. A
fault in a trial build could write one that isn't: a malformed session mapping blocks
the removal of some other folders, and a launch record that others can read makes
`niwa stop`, `niwa cleanup` and `niwa retire` refuse. The release also takes a held
session for a finished one while it runs. A separate workspace keeps all of that away
from real work.

| The trial writes | What v0.67.17 does with it |
|------------------|----------------------------|
| `.niwa-launch/holders/`, `starts/` and `hook-niwa/` | skips folders it doesn't know, and never deletes them |
| a prepared folder, one whose prepare was killed included | takes it after the wait, and keeps it when it holds a file niwa has no record of writing or one changed since. It can also take one whose prepare lasted longer than the wait and has just ended, which the trial's niwa doesn't |
| the hold marker | every removal pass, `niwa retire`, a trim, and `niwa destroy` and `niwa reset` without `--force` leave the folder. With `--force` they delete it |
| authority record and its root copy | reads them. The source word can't be `none`, `newer-version` or `unrecorded` |
| lineage entry | reads it, if each `source` in it says `none` and isn't empty |
| launch record | lists it. `niwa resume`, `niwa retask` and `niwa wake run` refuse this session, because its start hook has a matcher they don't know. The trial's own niwa accepts it, so the trial's limit stands |
| session mapping | reads it |
| `.niwa/launch-settings.json` | counts it as somebody's work, so the folder stays after the hold is gone |
| instance state and hook files | reads them. Hooks that find this release first on the PATH write no mark, and `ConfirmHooks` fails |

**Its cleanup deletes a held session's launch record** when the record is over an hour old
and the session has no conversation yet. With one, the record stays. So in a workspace
the release also works in, start a session within the hour. **Its removal pass leaves the
held folder alone.** But its sweep may still remove an unchanged worktree that niwa's worktree
hook made in a held instance, and a session whose worktree is gone can't be resumed. The
sweep runs with `niwa reap` and by itself with the commands above.

**The trial's build has the same sweep, but passes over a held instance.** So this limit
covers only sessions whose instance has no hold: a registered one is safe from the trial's
own sweep until the program or a person ends the hold. Any other session that works in a worktree niwa's
worktree hook made can lose it while it's unchanged, even while the session runs. That
takes two things: the worktree's record is a day old, and the session, when it has no
Claude Code job entry, has written nothing to its transcript for a day. The session then
can't be resumed. No work is lost, since a worktree with changes is kept. So don't leave
such a session quiet for 24 hours if you mean to resume it, or run no `niwa create`,
`niwa dispatch`, staged review or `niwa reap` in that root meanwhile, with the trial's
build either. `PrepareInstance`, `RegisterSession`, `ComposeLaunch` and `ComposeResume`
run no removal pass and no worktree sweep.

**Cleaning up afterwards,** for each session, in this order. `<session>` and
`<dispatch>` are its two ids.

1. End the session, make sure its process is gone (`niwa retire` may not notice one that
   isn't), and save any work in its folder.
2. Delete `.niwa/launch-settings.json` in the folder, then `.niwa/dispatch-retain` if it's
   there: `EndHold` removes it. Once both are gone any pass may remove the folder.
3. From a terminal, run `niwa retire <instance>`. It removes the folder and the session
   mapping, and says `removed it`. If it refuses or prints `kept by`, stop, fix what it
   names and run it again: the next step is only for a folder that's gone. Don't delete the mapping by hand first: niwa finds the folder by it.
4. Check that you have both ids and the instance's name, since an empty one would match
   every session's files.
   Under the workspace's root, delete `.niwa-launch/<dispatch>.json`,
   `.niwa-launch/starts/<session>*`, the folder `.niwa-launch/hook-niwa/<instance>`,
   `.niwa-lineage/<dispatch>.json`, `.niwa-lineage-authority/<dispatch>.json` and its
   `.lock`, and last `.niwa-launch/holders/<session>.json`.
5. See that nothing is left: the folder is gone from `niwa list`, and this prints
   nothing:

```bash
find <root> -maxdepth 3 \( -name '*<session>*' -o -name '*<dispatch>*' -o -name '<instance>' \)
```

### After the trial

| Step | Waits for, in the library's plan | Waits for, here |
|------|----------------------------------|-----------------|
| 4 | nothing | 2 |
| 5 | step 2, which is still changing the pass this step adds a call to | 2 |
| 6 | step 2 | 5 |
| 7 | nothing | 3 |
| 8 | step 2, since the pass runs with the caller's variables too | 6 |
| 9 | step 3, the authority check | 3 |
| 10 | nothing | 4 |
| 11 | nothing | all others |

So with the trial done, 4 and 7 can start at once and side by side. Once steps 1 and 2
of the library's plan are done, 5 joins them. Once its step 3 is done, so does 9.

**The files that tie them.** Two steps that edit the same file don't run side by side
without one waiting to merge.

| File | Steps |
|------|-------|
| `compose.go`, `errors.go`, `compat/consumer/`, `docs/guides/library.md` | all |
| `internal/cli/dispatch.go` | 1, 4, 9, 10, and the library's plan |
| `internal/cli/resume.go` | 2, 4, 7, and the library's plan |
| `internal/removalpass/` | 1, 2, 5, 6, 8, and the library's plan |
| `internal/cli/instance_resumed_hook.go` | 1, 2, 3, 7 |
| `internal/cli/session_lifecycle_cmd.go` | 3, 7 |
| `internal/cli/destroy_root.go` | 1, and the library's plan |
| `internal/workspace/` | 1, 3, 7, 8, and the library's plan |
| `internal/launchplan/` | 1, 2, 3, 4, 7, 9, 10 |
| `internal/launchreg/` | 1, 2, 4, 5, 9 |
| `internal/removal/` | 1, 5, and the library's plan |
| `internal/provision/` | 1, 6, 7, 8 |
| `source_test.go` | 1, 2, 4, 5, 6, 9, and the library's plan |

No step's check starts a real Claude Code or needs a key. The check of the open facts in
the design's protocol table is one run by a person, outside this plan.

## Criteria and Steps

Every acceptance criterion of the requirements, once, in their order. Where a row lists
several steps, the last one completes it.

| Criterion | Requirements | Met by step |
|-----------|--------------|-------------|
| Preparing starts nothing | R1 | 1 |
| Each request value equals a dispatch's, from each source | R2 | 1, 4 |
| No niwa path, or a bad one | R3 | 1 |
| No configuration, or a broken one | R4 | 1 |
| Finished units gone after prepare | R5 | 6 |
| Low disk | R6 | 1 |
| A failed prepare leaves no folder | R7 | 1 |
| An abandoned instance is kept for the wait, then taken | R7, R8 | 1 |
| Children get the caller's variables and not the program's | R9 | 8 |
| A folder variable that differs is refused by name | R9 | 1, 8 |
| A registered session is kept, listed and has its holder | R10, R11, R16 | 1 |
| A registration cut short is kept for the wait, then cleared | R12, R31, R39 | 1, 2, 5 |
| The hold is there whenever a session record is | R11 | 1 |
| Killed after the last write, the launch comes back | R12, R30 | 2 |
| Registration retried after each failure | R13 | 1, 5 |
| Registering twice, and every clash | R13 | 1 |
| No authority, whatever the root holds | R14 | 1 |
| Approved tool servers enabled | R14 | 1 |
| Authority asked for is refused | R15 | 1 |
| Who ends a hold is documented | R16 | 1 |
| The stand-in gets everything a dispatch gives it | R17, R20 | 1, 3, 4, 9 |
| The task, byte for byte | R18 | 1 |
| The session's environment | R19 | 1, 4 |
| Attributes merged in both halves | R21 | 4 |
| Hooks run the named niwa first | R22 | 1, 2, 3, 7 |
| Settings file's mode, and what the arguments don't hold | R23 | 1 |
| The program's plugin folders after niwa's | R24 | 4 |
| No Claude Code, at prepare | R25 | 1 |
| A second process gets the same launch | R26, R27 | 2, 4, 9 |
| The stricter of two modes | R28 | 2 |
| A mode that can't be resumed | R28 | 1, 2 |
| A mode looser than the workspace's | R28 | 1 |
| A resume with low disk | R29 | 2 |
| A session never started, a day later | R30 | 2 |
| A task or `NotStarted` that doesn't fit | R30 | 2 |
| No Claude Code, at a resume | R25 | 2 |
| Unregistered, and gone | R31 | 2 |
| Hooks confirmed, or one place's missing | R44 | 3 |
| An earlier start's marks don't count | R44 | 3 |
| A variable that turns hooks off is dropped | R44 | 3 |
| Nothing of the caller's in files or messages | R32 | 1, 2, 3, 4, 8 |
| A failing setup script keeps the instance | R7 | 1 |
| What a child printed comes only when asked for | R32 | 1 |
| Every reason is documented | R33 | 11 |
| Nothing printed or changed in the process | R34 | 1, 8, 11 |
| The print option | R35 | 10 |
| The command list | R36 | 10 |
| Dispatch and resume unchanged by each move | R37 | 1, 2, 3, 4, 5, 6, 7, 8, 9, 10 |
| Overlapping calls | R38 | 11 |
| The compatibility check | R40 | 1, 11 |
| No key and no Claude Code in tests | R41 | 1, 11 |
| The trial's words and what has to exist first | R42 | This plan |
| A variable that differs, in the trial | R43 | 1 |

Every outcome the work was asked for, and where it lands.

| Outcome | Requirements | Steps |
|---------|--------------|-------|
| Asking for an instance and a launch starts nothing | R1, R17 | 1 |
| The program supplies the niwa path, variables, shell, plugin folders and what a dispatch accepts | R2, R3, R9, R19, R24 | 1, 4, 8 |
| It gets the folder and everything needed to start, and the task as given | R17 to R21, R23 | 1, 4, 9 |
| The same at every resume but the task, or a stricter mode | R26 to R28, R30 | 2, 4 |
| The niwa path is named, and a workspace needs a configuration | R3, R4 | 1 |
| Preparing removes finished units | R5 | 6 |
| An instance nobody registers is taken after the wait | R7, R8 | 1 |
| Low disk refuses a launch and never a resume | R6, R29 | 1, 2 |
| An option prints a dispatch's launch, and no command composes for others | R35, R36 | 10 |
| A held session never runs without niwa's hooks | R44 | 3 |
