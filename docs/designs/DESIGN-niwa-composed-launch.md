---
schema: design/v1
status: Planned
problem: |
  niwa works out a session's launch and makes it inside one command function.
  The dispatch id, the authority record, the environment, the settings and the
  prompt are settled between writes to disk, in an order that assumes niwa
  starts the session. A program that has to start the session itself can't reach
  any of it, and nothing in niwa keeps an instance for a session it didn't start.
decision: |
  Five library calls: prepare an instance, register a session, compose its first
  launch, compose any later one, and confirm that niwa's hooks ran. The instance is
  held by the marker every niwa already honors, with a holder record outside it whose
  last write is the commit point. Settings go in a file only the owner can read, and
  the caller's variables are asked for at each start and never stored. The code moves
  out of the command into three internal packages that both the command and the
  library call.
rationale: |
  Each call has one job, so a program that dies between two of them leaves something
  niwa can name and clean up. The existing hold keeps older niwa versions in the same
  workspace from removing the instance. Asking for the variables again costs the
  program one argument and means niwa stores none of them. Moving the code, rather
  than copying it, costs conflicts with work in the same files and buys one set of
  rules.
upstream: docs/prds/PRD-niwa-composed-launch.md
---

# DESIGN: niwa-composed-launch

## Status

Planned

## Context and Problem Statement

[PRD-niwa-composed-launch](../prds/PRD-niwa-composed-launch.md) asks for five
library calls. They let a Go program prepare an instance, register a session it
chose the id of, get that session's launch, now and at every later start, and
confirm that niwa's hooks ran.
Requirement numbers below are that document's.

`runDispatch` in `internal/cli/dispatch.go` does all of this today, with the
start of the session in the middle. Four facts about it shape the design.

- **Identity comes before composition.** The dispatch id and the authority record
  are written before the launch, and the environment and attributes repeat them.
- **Settings travel inline.** The settings document is a command-line argument. It
  holds the caller key and values copied from the shell, and the launch record
  keeps a copy.
- **Some values exist only because niwa starts the session.** A background worker
  takes its environment from a supervisor and the settings document, not from the
  process niwa starts, so most variables are written twice.
- **Cleanup trusts dispatch to be quick.** An instance with no session record is
  removable half an hour after it was created. Dispatch takes no lock against
  that.

The library this builds on is specified in
[tsukumogami/niwa#1653](https://github.com/tsukumogami/niwa/pull/1653). Its
session listing, error type and base package are built on that pull request's
branch, where the instance lock and the removal pass have moved to packages of their
own. Its removal verdict is the next step there, and its authority check the one after. This design adds to that layout and follows its
conventions.

## Decision Drivers

- One owner for each part. The command and the library run the same code (R37).
- The simplest thing that satisfies the requirements.
- A program can die between any two writes (R39).
- The person's variables can hold tokens, and none may be kept (R32).
- The launch record's readers refuse fields they don't know, so an older niwa in
  the same workspace can't read a record with a new field.
- Several facts about Claude Code when a program drives it are untested. The
  design has to hold whichever way they come out.

## Considered Options

### Decision 1: How the calls are divided

Preparing takes seconds to minutes and can be refused. Registering is the point
where niwa starts keeping a folder. Composing reads and starts nothing.

**Chosen: prepare, register and compose before the start, a confirm call right
after it (Decision 9), and a second compose call for later starts.** Each has one job and one place to die in.
The value prepare returns carries the request in memory to register and compose,
so the task is never written.

**Alternatives considered**

- *One call that does everything.* It's the shortest for a program. A crash inside
  it can't be told from one before it, and a program couldn't show "preparing"
  apart from "starting".
- *Prepare and compose in one, then register.* The launch would have to exist
  before the authority record it describes.
- *One compose call for first and later starts.* A later start has only a folder
  and a session id, and a first start has the whole request. One signature would
  make half its fields wrong in each case.

### Decision 2: How an instance is held, and by whom

`.niwa/dispatch-retain` already keeps an instance in every removal pass, in every
niwa release in use. It doesn't say who holds it, and it sits where the session
can write.

**Chosen: that marker as the hold, and a holder record outside the instance.** The
holder record is written first, without its finished mark. The marker comes
second, the session's records next, and the finished mark last. Before a removal
pass runs, it clears each unfinished registration older than the wait. The
ordinary rules then take the folder.

**Alternatives considered**

- *`.niwa/keep.json`.* Its hold ends once the session does any work, so a session
  used yesterday would lose its folder today.
- *A new kind of hold that only the holder record expresses.* An older niwa in the
  same workspace wouldn't know it and would remove the folder.
- *Write the hold last.* A crash would clean itself up with no new code. It leaves
  a moment when records name a session and nothing keeps its folder, and it was
  decided that a crash should leave the folder kept.
- *Hold first and never expire.* A crash in the middle would leave a folder only a
  person can remove.

### Decision 3: Where the settings go

**Chosen: a file in the instance, `.niwa/launch-settings.json`, readable by its
owner only and written again at each compose.** The arguments name its path. Its
content is the document the launch record keeps, as today. It holds what niwa
sets, the caller key included, and none of the caller's variables.

**Alternatives considered**

- *Inline, as today.* On many systems any person on the machine can read a command
  line, and the document holds the caller key.
- *Inline, with the key left out.* It would need a permanent promise that nothing
  secret is ever added to the document. A file needs no such promise.
- *A file outside the instance.* It would need its own cleanup. In the instance it
  goes when the instance goes.

### Decision 4: How the caller's variables are kept out

**Chosen: they go into `Launch.Env` and nowhere else, and are asked for again at
each start.** Values the workspace passes through are already among them, so they
don't need the settings document. That document exists in both halves today only
because a background worker doesn't inherit the process.

The one variable that mixes both sources is `OTEL_RESOURCE_ATTRIBUTES`. The
environment carries the full merge: the person's settings entries, the caller's
entries, then niwa's. The settings document carries the person's settings entries
and niwa's. Claude Code's documentation says the settings value wins in most
sessions. So the session keeps niwa's attributes and the ones in the person's own
settings, and usually loses entries that exist in the shell alone.

**Alternatives considered**

- *Record them, in an owner-only file.* A resume would repeat the first launch
  exactly, with tokens at rest.
- *Record them with token-shaped names removed.* A name is a guess about a value.
- *Leave attributes out of the settings document.* A person whose own settings set
  that variable could then lose all of niwa's.
- *Leave them out only when no settings file sets that variable.* The shell's
  entries would then arrive. niwa would have to read every settings file Claude
  Code reads, the repositories' included, and be right about each.

### Decision 5: How the authority text reaches the session

Today it's the start of the prompt. On a resume, after a clear and after a
compaction, niwa's SessionStart hook gives it again.

**Chosen: the system prompt on the first start, and the hook from then on.** The
task stays the whole first message. `ComposeResume` returns no system prompt text,
except for a session said never to have started, which gets a first start.

Claude Code's documentation says text added to the system prompt is recorded with
the conversation and used until a compaction, on a resume too. So after an
authority change a session holds the text it started with beside the hook's
current one. The text therefore says that a later authority statement from niwa in
the same conversation replaces it. No session registered through these calls can
have such a change until programs can be admitted.

**Alternatives considered**

- *In front of the task.* It breaks the promise that the first message is the task,
  and the program would show niwa's text as the person's.
- *The hook at startup too.* That's one route instead of two. A dispatched session
  would get the text twice unless the hook could tell them apart, and a hook that
  fails says nothing.
- *The system prompt on every start.* By the same documentation, different text on
  a later start takes effect only after a compaction, so it would add nothing the
  hook doesn't.

### Decision 6: Which niwa the hooks run

Hooks look for `niwa` on the PATH first, so a resumed session follows upgrades. A
desktop app ships a niwa of its own. If the PATH holds an older one, the hooks run
that. It may not know a guard's subcommand and can answer in a way that reads as
"allow".

**Chosen: in prepared instances only, the named niwa first if its file is there,
then the PATH.** The hooks name it through a link kept outside the instance, so a later
apply keeps it, a program whose folder moved can repoint it, and the session doesn't
find it among its own files. PATH itself isn't changed.

**Alternatives considered**

- *Leave the order alone.* The session's guards would depend on what a person
  installed separately.
- *Write the path itself into the hooks.* An update that moves the program would mean
  rewriting the hooks of the instance and every worktree, or losing the named niwa.
- *Put the named niwa's folder first on PATH.* It would change what the person's
  own commands run in the session.
- *Change the order everywhere.* Dispatched sessions would stop following upgrades.

### Decision 7: Where the code lives

**Chosen: three internal packages, `provision`, `launchplan` and `launchreg`, under
the library's root package.** `internal/cli` calls the same three.
`runDispatch` stays in the command and becomes their caller.

**Alternatives considered**

- *Call `internal/cli` from the root package.* The library's rules forbid it, and it
  brings the command framework into every program.
- *One package.* Provisioning needs the instance lock and the network, and working
  out a launch needs neither. Kept apart, the second can be tested with values.
- *A copy for the library, merged later.* It would drift before it was merged.

### Decision 8: What a session nobody granted anything gets

**Chosen: a record written directly: level strict, no grants, dispatching withheld,
and the tool servers the instance approved, by name.** None of it goes through the
function dispatch uses, because that applies the root's share to any session with
no parent.

**Alternatives considered**

- *Use dispatch's function with a flag.* The root share is applied in two places
  there, and a flag missed in one would grant authority.
- *An empty tool server list.* It would turn off every server the workspace
  approved.
- *No tool server list.* That reads as every server, including ones approved later.

### Decision 9: How a session is kept from running without niwa's hooks

niwa's guards and its text for the session are hooks. Claude Code can start without
running any. Its documentation describes a bare mode that skips hooks, those passed
with `--settings` or a plugin folder included, and says it will become the default
for `-p`. It documents no switch that turns the mode off. A person's own settings can
turn hooks off too. A hook that didn't run stops nothing and nothing reports it. A held session must never run that way, on its first start or a later one.

**Chosen: a proof for each start, which the program waits for before it sends
anything.** Each compose puts a new random value in the launch. niwa's two start
hooks, one in the settings of the folder the session starts in and one in the
launch's settings file, each write a mark that carries it. `ConfirmHooks` returns when both marks are there, or
fails. The launch also asks for hooks explicitly once Claude Code has a way to. Today
it has none, so an inherited `CLAUDE_CODE_SIMPLE` is dropped, no switch is guessed,
and one function in `internal/launchplan` is the place to add one.

This decision is open in one point until a check against a real Claude Code: whether
the start hooks run before the first message arrives when messages are streamed in.
The documentation doesn't say. The answer changes what the program sends first, and
not the call.

A second point is unproven too: whether Claude Code writes the conversation's file
before the first message arrives. If it does, a program whose first start was refused
can't ask again with `NotStarted`, and takes the other way under "When the program is
wrong about NotStarted".

**Alternatives considered**

- *Only ask explicitly.* It doesn't show that the hooks ran, and other causes
  remain.
- *Refuse a Claude Code version nobody has checked.* Each upgrade would stop every
  session until someone raised the number, and a checked version can still be run
  with hooks off.
- *One mark.* Hooks load from two places, and one of them could be skipped.
- *Check the mark at the next compose.* The first piece of work would already have
  run without guards.

## Decision Outcome

A program makes three calls before it starts a session, one after, and one before
and after each later start. niwa keeps what it needs to answer the later ones. The program keeps the
instance's folder and the session's id.

The parts fit together through one rule about storage. Whatever niwa sets is
recorded once, in the launch record, with today's fields. Whatever the caller
supplied is asked for again. A resume is then the record plus the caller's current
variables. `niwa resume` works that way too, and both replay the recorded values
with the same function.

An older niwa lists such a session and keeps its folder. Its `niwa resume` and
`niwa retask` refuse the record, because they don't know the hook text that names a
niwa by path. That's the safe side.

The hold and the holder record split "keep this folder" from "who keeps it". The
first works in every niwa in use. The second can grow for later designs without
touching the first.

## Solution Architecture

### The calls

```go
// PrepareInstance creates an instance for a session the program will start.
func PrepareInstance(ctx context.Context, opts PrepareOptions) (*PreparedInstance, error)

// RegisterSession ties the program's session to the instance and holds it.
func RegisterSession(ctx context.Context, inst *PreparedInstance, opts RegisterOptions) (*Registration, error)

// ComposeLaunch returns the first start of a session just registered.
func ComposeLaunch(ctx context.Context, reg *Registration) (*Launch, error)

// ComposeResume returns any later start, also from a program that restarted.
func ComposeResume(ctx context.Context, opts ResumeOptions) (*Launch, error)

// ConfirmHooks returns nil once niwa's hooks have run in the process started
// from l. Call it after starting the process and before sending it anything,
// and once for each Launch: a second call for one gives an error. On an error,
// end every process started from l.
func ConfirmHooks(ctx context.Context, l *Launch) error

// EndHold ends the program's hold on a session's instance, for good. The
// program ends the session's process first.
func EndHold(ctx context.Context, opts EndHoldOptions) error

type PrepareOptions struct {
    WorkspaceRoot string
    NiwaPath      string   // the niwa the session's hooks run
    Env           []string // KEY=VALUE, the person's login shell
    Shell         string   // absolute path
    PluginDirs    []string // the program's own, absolute paths
    Request       LaunchRequest
}

type LaunchRequest struct {
    Task                               string
    Name, Purpose, Skill, Brief, Model string
    PermissionMode                     string
    Profile                            string
    NoProfile                          bool  // use none, though the workspace has a default
    Interactive                        bool  // recorded, and NIWA_DISPATCH_MODE says a person is there to talk to; niwa acts on it nowhere
    AcceptMessages                     *bool // nil: the person's and workspace's settings decide
    Authority                          AuthorityRequest
}

// AuthorityRequest is refused when it isn't empty, until programs can be admitted.
type AuthorityRequest struct {
    Level  string
    Grants []string
}

type PreparedInstance struct {
    Path, Name string
    PermissionMode     string // the mode the launch will have; empty: Claude Code's own default
    PermissionModeFrom string // request, machine or workspace; empty when nothing set a mode. A trial name
    Warnings   []string
    StepFailures []*StepError // steps that failed and didn't fail the call, such as a setup script
    // unexported: the request, the dispatch id, the caller's variables
}

type RegisterOptions struct {
    SessionID string // a lowercase UUID the program chose
    Holder    Holder
}

type Holder struct {
    Program string // becomes the telemetry attribute niwa.host.name
    CopyID  string // one installed copy, the same across restarts and updates
    // both: 1 to 64 letters, digits, '.', '_' and '-'
}

type Registration struct {
    DispatchID, SessionID, InstancePath string
    Warnings                            []string
}

type ResumeOptions struct {
    InstancePath, SessionID string
    Env                     []string
    Shell                   string
    NiwaPath                string   // the niwa to run from now on; empty keeps the last one
    PluginDirs              []string // the program's own, from now on; nil keeps the last ones
    NotStarted              bool   // registered, and its process never ran
    Task                    string // with NotStarted only; refused without it
}

type EndHoldOptions struct {
    InstancePath, SessionID string
    Holder                  Holder // the one the session was registered with
}

type Launch struct {
    Dir, Program   string
    Args, Env      []string
    FirstMessage   string // the task, or empty
    SystemPrompt   string // also in Args
    Settings       string // path of the settings file, also in Args
    PermissionMode string // also in Args; empty: Claude Code's own default
    PermissionModeFrom string // request, machine, workspace or recorded; empty when nothing set a mode. A trial name
    Model          string // also in Args; empty: Claude Code's own default
    PluginDirs     []string
    AcceptMessages bool
    DispatchID     string
    StartID        string // new at each compose; also in Env
    Warnings       []string
}
```

A program starts `Program` in `Dir` with `Args` and `Env`, calls `ConfirmHooks`,
and then sends `FirstMessage` when it isn't empty. The fields marked "also in Args" are for
showing and checking.

**The program adds its own protocol flags to `Args`**, the ones that choose how it
talks to Claude Code. niwa doesn't set them, and `Args` holds no `--` and no
prompt, so they can go before or after. It adds no launch attributes, settings or
permission mode.

`PreparedInstance` and `Registration` are only useful in the process that got
them. After a restart a program uses `ComposeResume`. The library reads its own
settings and stores from the process, as its other calls do, and the calls are
safe to overlap.

### What each call does

**PrepareInstance**

1. Checks the options and settles what can be settled without an instance: the
   niwa path, Claude Code on the PATH in `Env`, the permission mode, the profile,
   the authority request, that the folder variables agree, and that
   `NIWA_GITHUB_API_URL` holds an address the commands accept. The create checks that
   address again where it makes its GitHub client.
2. Clears unfinished registrations past the wait, then runs the removal pass. A
   failure becomes a warning.
3. Reads the disk check.
4. Creates the instance under the instance lock, with a name of the shape a dispatch
   gives, which the removal rules and the launch record both require. The pending
   marker and the link to the named niwa (Decision 6) are written inside the create, before any
   hook is. When the create fails, the call leaves no folder. Today's create removes
   its own folder on most failures, but keeps it when saving its state fails or when a
   delivery outside the folder does, such as a plugin's. An option that only
   `PrepareInstance` sets makes the create remove the folder there too, while it still
   holds the instance's lock: after a failed save it withdraws the Claude Code trust it
   granted, as today, and deletes; after a failed delivery it calls
   `workspace.DestroyInstance`, which withdraws the trust first. Nobody has been given
   the folder, so there's nothing in it for the removal rule to protect. If the delete
   itself fails, the error names the folder. A
   setup script that fails, or niwa's own plugin failing to install, doesn't fail the
   call, as in a dispatch: the instance is kept, with a warning. A call that fails
   after the create asks the removal rule before it removes the instance, since a
   setup script can have left a commit there. When the rule keeps the folder, the
   error names it and says why, and later passes judge it as an unregistered one.

Until it's registered, the program sees an ordinary folder that no listing names.

*Permission mode.* The mode the machine and the workspace settle on is the loosest
a program can have. It's the machine's setting, else `bypassPermissions` in a
workspace that skips prompts, else none, which counts as `default` in comparisons and
puts no mode in `Args`, as in a dispatch. A held session gets that mode, as a
dispatched one does, unless the request names one. A request can name a mode as
strict or stricter, in the order `plan`, `default`, `acceptEdits`,
`bypassPermissions`; a looser one is refused with `permission-mode-too-loose`. A
machine setting of `auto` or `dontAsk` has no place in that order. On an `auto` machine
a request can name `plan` or `default`, which run less without asking. On a `dontAsk` machine
it can name nothing: that mode denies what the others would ask about, and the program
could be the one to answer. Such a person changes the machine's setting to use a
program that holds sessions.

With no mode set anywhere, Claude Code's own default for the person applies, as it does
for a dispatch, and niwa doesn't read it. All of this is one function in
`internal/launchplan`, which `niwa dispatch` doesn't call for the comparison: a person
can still name any mode there.

**RegisterSession** takes the instance lock, so no pass can remove the folder in the
middle. Under it:

- A finished holder record for this session comes first. If its instance, dispatch
  id and holder are the same, the call returns that registration. If not, it's
  refused.
- A finished holder record for another session of this instance is a refusal,
  `instance-in-use`.
- The folder must be there, and its pending marker must be the one prepare wrote.
- An unfinished registration of this instance, or of this session id by the same
  holder, is cleared as described under [What a crash leaves](#what-a-crash-leaves).
  If the other instance's lock is held, the call is refused.
- After that, no session mapping or launch record in the workspace may have this session id,
  and no conversation may.

Then it makes these writes. Write 1 creates the file and fails if it exists, so two
registrations of one session id can't both go on. The others are a temporary file
and a rename. Every folder they go through must be a real folder of the same person
and not a link.

| # | Written | Where |
|---|---------|-------|
| 1 | holder record, unfinished | `<root>/.niwa-launch/holders/<session id>.json` |
| 2 | hold marker | `<instance>/.niwa/dispatch-retain` |
| 3 | authority record, and its copy at the root | where dispatch writes them |
| 4 | lineage entry, with no parent | where dispatch writes it |
| 5 | launch record | where dispatch writes it |
| 6 | session mapping, origin dispatch, with the caller key's hash | where dispatch writes it |
| 7 | holder record, finished | the file of write 1 |

It returns after write 7 and then removes the pending marker. A failed launch
record is an error here; dispatch only warns. On any failure it undoes its writes
in reverse, the holder record last, and touches nothing it didn't write, except that
a lineage entry it replaced is gone: undoing removes the new one and doesn't bring
the old one back.

The dispatch id is made at prepare, so a retry writes the same files. A lineage
entry with the same dispatch id is one an earlier try couldn't take back, since a
finished registration would have been refused before this point. It's replaced.

**ComposeLaunch** renders the authority text, writes the settings file and returns
the launch. It can be called again. The settings file is a new file with mode 0600
renamed into place, in a `.niwa` that is a real folder.

**ComposeResume** first refuses a program that runs in an agent's session, or one niwa
can't place, by the check `PrepareInstance` makes, before the mode is worked out and
before anything is written. It checks that the folder is there, then reads the finished holder
record and the launch record. The folder must be the one the holder record names,
and the ids in the holder record, the launch record and the mapping must agree. The
launch record passes the same validation `niwa resume` makes. The settings, model,
name, niwa's plugins and profile come from it, and the program's plugin folders from
the holder record. The environment is `Env` plus the recorded
values, with three steps `niwa resume` doesn't have: the attributes are merged again
from the person's settings, `Env` and niwa's own; the caller key is copied from the
recorded settings; and the wake watcher's names are left out.

- *Folder.* `Dir` is where the conversation is. Claude Code can move it to a
  worktree of the instance, and `niwa resume` already finds it there and checks that
  folder's hooks. The same lookup is used.

- *Mode.* It uses the stricter of the recorded and current modes. A narrower
  current mode is written to the record and stays there even if the program never
  starts the session. A current machine setting of `auto` or `dontAsk` is set
  aside with a warning. `PermissionModeFrom` is `recorded` when the recorded mode is
  the stricter one or the two are equal, and `machine` or `workspace` when the current
  one is stricter. It's empty when nothing sets a current one and `default` takes a
  looser recorded one's place. On every call, an empty `PermissionMode` has an empty
  `PermissionModeFrom`.
- *Not started.* With `NotStarted` it returns the task, the authority text and
  `--session-id`, exactly as `ComposeLaunch` would.
- *A program that moved.* An update can give a program a new folder and delete the old
  one. A `NiwaPath` given here passes the same checks as in `PrepareInstance` and takes
  the old one's place, for every hook of the instance and its worktrees. `PluginDirs`
  replaces the program's own folders and leaves niwa's. An empty list that isn't nil
  means none. With `NiwaPath` empty and the last one gone, the call succeeds with a
  warning and the hooks run the PATH's niwa. With `PluginDirs` nil and a recorded
  folder gone, the call is refused with `request-invalid`, which names the folder: a
  session without the program's hooks would start with no sign of it. A program that
  can move passes both every time.
- *What it writes, and when.* Besides the settings file, which every compose writes
  anew, and the old marks it removes, up to three things, last, under the instance
  lock, once nothing else can refuse the call: a narrower mode in the launch record,
  the program's folders in the holder record, and the link. Each is in one place only
  and is replaced by one rename. When there is something to write under the lock, the
  call takes it before it writes the settings file or removes an old mark, since a held
  lock refuses the call too, with `instance-locked`. The launch record lists all of niwa's folders and
  never the program's, so the two records can't disagree about whose a folder is. When
  a plugin of the program's has the name of one of niwa's, the program's is used, as a
  caller's is in a dispatch, and each compose works that out again. A call that's killed or fails
  between two of them leaves each one old or new, and the same call made again finishes
  the work. A refused call writes nothing.
- *Authority changes.* It doesn't deliver a pending authority change notice or mark
  one as delivered. The hook gives the current text. No session registered this way
  can have such a notice until programs can be admitted.

- *Open elsewhere (later).* It will refuse a session that another process has open, with
  `open-elsewhere`, or `open-elsewhere-unknown` when niwa can't tell. That's the last
  check, just before it writes. The error, `*OpenElsewhereError`, has the holding
  process's id, program and start time as fields. This waits for the read in
  tsukumogami/niwa#1699 and is in neither the trial nor this plan. Until then the program
  checks for itself just before it resumes.

It doesn't restore a missing instance, check the disk or run a pass.

**ConfirmHooks** waits for two marks in `<root>/.niwa-launch/starts/`, named by the
session id, the launch's `StartID` and the place the hook was loaded from.

- *Who writes them.* `niwa instance context`, in the settings of the folder the
  session starts in, and
  `niwa instance resumed-hook`, in the launch's settings file, which then runs on
  every kind of start and records a resume only on a resume. Its entry in a composed
  launch matches `startup|resume|clear|compact`; in a dispatched one it still matches
  `resume` alone. Both commands exist today, so none is added.
- *In a worktree.* A session whose conversation moved to a worktree resumes there, and
  Claude Code reads that folder's settings. In a prepared instance the first hook is
  therefore written into each clone and worktree too, where today it's only at the
  root. What it prints there says that the folder is part of an instance and not its
  root. `ComposeResume` checks that it's there and refuses with `hooks-missing` if it
  isn't.
- *When.* Each writes its mark when `NIWA_START_ID` is set and Claude Code names the
  registered session, and before it does anything else.
- *How long.* Up to 30 seconds, or until the context ends. Then the reason is
  `hooks-not-confirmed`, and the message says which mark is missing. The program ends
  the process and shows it.
- *Never an earlier start.* `StartID` is random and new at each compose. A compose
  removes marks more than an hour old. A hook takes the value for a file name only if
  it has the exact shape niwa generates, and the folder gets the same checks as niwa's
  other stores. When it fails them, both compose calls give `failed` and change nothing,
  since the start could never be confirmed.
- *An older niwa* that the hooks find writes no mark, so the start fails.
- *One launch, one start, one answer.* The first call for a `Launch` uses up its
  answer, whatever that is, and so does a call that the program's own context cut off.
  A second call, for a copy of it too, gives `failed`. Without the rule the marks of the
  first start would confirm a second one, started from the same `Launch` with hooks
  turned off. After that `failed` the program ends every process it started from the
  `Launch` and only then composes again; otherwise two processes run one session, one
  of them unconfirmed.
- *What the rule leaves open.* The marks aren't tied to the process the program
  started. A program that starts two processes from one `Launch` and asks once is
  confirmed on the marks of either. That's a limit of the trial. Whether a mark can be
  tied to a process depends on whether Claude Code runs its hooks below the process the
  program started, which no real start has shown.

The marks show that both places' start hooks ran in this start. They don't show that
each guard works, or that hooks stay on for the rest of the session.

The program has to make this call; niwa can't hold back a message it doesn't send.

**EndHold** takes the instance's lock and reads the holder record. A session without a
finished registration for this folder, or with another holder, is
`session-not-registered`. Then niwa looks for the session's process and doesn't rely on
the program: a process whose working directory is in the instance, or one that Claude
Code's own record of it ties to the session wherever it works, is `session-running`. When the
processes can't be listed, also because the program's context ended meanwhile, or a
running one's record can't be read, the answer is `state-unknown`. Otherwise it writes
`released_at` into the holder record and removes the hold marker, unless registering found
the marker there: then it's a person's, and stays. A call that died between the two is finished by the next one, and until then the folder is kept.
After that no call composes or confirms a launch of the session, and its id can't be
registered again. The folder itself is left to the next removal pass and its ordinary
rules.

*A limit of the trial.* Only the library refuses a start after that. `niwa resume`
doesn't look at the hold yet, so a person at a terminal can still bring back a session
its program released.

*What it can't find.* A process that has left the folder and that Claude Code records
under another session's id, as after a cleared conversation, isn't found, nor is one whose
record is in another Claude Code folder than the program's variables name. A program that
starts the session while the call runs isn't stopped either. The program has to have
ended the process, and the guide says so.

### When the program is wrong about NotStarted

| The program says | In fact | What happens |
|------------------|---------|--------------|
| not started | a conversation exists | refused with `session-started`, from the transcript lookup niwa's cleanup already uses. The task isn't sent twice |
| started | no conversation exists | refused with `transcript-gone`, the word `niwa resume` uses. The program asks again with `NotStarted` and the task, but only if it knows the task was never taken; otherwise the work would run twice |
| either | niwa can't tell | refused with `state-unknown`, also `niwa resume`'s |

`NotStarted` with an empty `Task` is allowed. After `transcript-gone` it gives a program
that doesn't know whether the task was taken a way back: the call succeeds, the launch
has an empty first message and creates the session under the same id, and nothing is
sent. The person can then decide whether the work has to be asked for again. The program
first makes sure that the earlier process has ended.

After `session-started` the program asks again without `NotStarted` and `Task`, and
needs nothing else. If it knows it never sent the task, for example because
`ConfirmHooks` failed on the first start, it sends the task itself once the resumed
start is confirmed. niwa takes the conversation's file as the sign that the session
started, whether or not a message is in it. Whether Claude Code writes that file before
the first message arrives, and whether it resumes one that holds no message, is unproven.

**When a session can't be started again under its id,** the program moves the task to a
new instance. That is so whenever the refused first start can't be made good: the start
asked for again isn't confirmed either, whatever the cause. The program doesn't have to
know which of the two unproven points failed.

1. It ends the process, and settles what the message named. A new instance doesn't cure
   hooks that are turned off.
2. It calls `PrepareInstance` with the same request, `RegisterSession` with a new session
   id, and `ComposeLaunch`, starts that session, confirms it and sends the task.
3. It never starts the first session again.

It may do this only if it knows that it never sent the task. It has to have kept the task
itself, since niwa stores it nowhere. The first instance needn't go first: it stays, held,
until its hold is ended, and until then it takes its room on the disk.

The new id can't go to the same instance. The finished holder record of the first session
refuses it with `instance-in-use`. Behind that, the pending marker is gone, so the folder
no longer counts as a prepared one, and a program that restarted no longer has what
`PrepareInstance` returned. The authority record, the lineage entry and the launch record
would only be replaced, but the first session's mapping would stay, and two session ids
would then share the one dispatch id made at prepare.

A program says `NotStarted` only when the earlier process has
ended: until a conversation's first line is written, niwa can't tell that one is
running. What Claude Code does with an unknown id on `--resume` isn't
documented, so no launch depends on it.

### The holder record

`<workspace root>/.niwa-launch/holders/<session id>.json`, mode 0600 in a 0700
folder.

| Field | Holds |
|-------|-------|
| `schema` | the record's version |
| `program`, `copy_id` | `Holder`, as given |
| `session_id`, `dispatch_id` | the session |
| `instance` | the instance's absolute path |
| `plugin_dirs` | the program's own plugin folders. They're in no other record |
| `prepared_at` | when the wait began, which is when prepare ended |
| `registered_at` | absent until registering finished |
| `released_at` | absent until the program ended its hold. The library doesn't start the session after that |

It's outside the instance, so a session doesn't find it among its own files. The
session runs as the same person, so nothing but the workspace's own hooks stops it
from writing there. Later designs may trust the record to say who to ask. They may
not treat it as proof. Readers accept fields they don't know, unlike the launch
record's, so later designs can add some.

The existing `held` folder beside it is about waking sessions and isn't related.

### Who ends a hold

| Case | What happens |
|------|--------------|
| Registering didn't finish | the next removal pass after the wait clears it |
| Registered, and the start failed | the hold stays. The program asks again with `NotStarted`, on the same instance |
| The person is done with the session | the program ends the process and calls `EndHold`, and the next pass judges the folder by the ordinary rules. A person can delete `.niwa/dispatch-retain` instead, as niwa's refusal already says. A later design may add removal through the holder |
| The program was removed for good | a person deletes `.niwa/dispatch-retain`. The holder record tells the person which folders were its |

When a pass removes an instance, it removes that instance's holder record, hook
folder and marks too. It also drops a finished holder record whose folder is gone,
which another route or an older niwa can leave.

*A limit of the trial.* No pass does either yet. After an instance is gone, these stay
under the workspace's root: `.niwa-launch/holders/<session id>.json`, the folder
`.niwa-launch/hook-niwa/<instance>/`, and the marks of the session's last starts in
`.niwa-launch/starts/`. A later compose in the same workspace removes the marks once
they are more than an hour old. The rest stays until a person deletes it.

niwa trims idle build trees in units that stay. It skips a held one, because a
session between turns looks idle. For the same reason the sweep that removes unchanged
worktrees made by niwa's worktree hook skips a held instance. It doesn't today, and a
session whose worktree it took couldn't be resumed.

### The launch-record cleanup

niwa's pass deletes a launch record over an hour old when it finds no transcript for
the session, whatever the hold says. A session registered and not started within
the hour would lose its launch. The cleanup gains one rule: a record whose session
has a finished holder record, and whose instance has the hold, stays. Records
without them are removed as today.

### What a crash leaves

| The program dies | Left behind | Taken by |
|------------------|-------------|----------|
| during prepare | an instance with a pending marker, perhaps partial | the ordinary pass, after the wait. When a file niwa has no record of writing, or one changed since, is there, a person |
| after prepare | a prepared instance | the ordinary pass, after the wait |
| registering, after write 1 | the same, and an unfinished holder record | the next pass after the wait clears the record and takes the folder |
| registering, after writes 2 to 6 | the same, held, with some records | the same. Clearing removes the records, then the hold, then the holder record |
| after write 7 | a registered session | nothing. `ComposeResume` with `NotStarted` returns its launch |
| after compose, before the start | the same, with a settings file | the same |
| while the session runs | a registered session | nothing. `ComposeResume` returns its launch |

Clearing takes the instance lock without waiting and skips an instance whose lock is
held. Under the lock it reads the holder record again and goes on only if it's still
unfinished, with the same dispatch id. Before it removes anything else, it checks that
the record names a real folder directly under this workspace's root and not a link,
that the folder's pending marker has that id, and that no other holder record names
the folder. If one of these fails, it removes the holder record alone. If they hold,
it removes the records that carry the id, then the hold. It can be
interrupted and run again.

When the folder is already gone, it still removes the mapping, the launch record and
the lineage entry, so the session id can be used again, but only those whose dispatch
id and session id both match the holder record's.

`launch-settings.json` joins the list of niwa's own files under `.niwa`. Without that
the removal rule would count it as somebody's work. An older niwa doesn't have the
name and keeps such a folder once its hold is gone.

Prepare records the files it writes, each with a hash of its content, as it goes, in
the list a finished create leaves today. So a prepare killed on the way leaves a list
too, and the removal rule judges the folder by it as it judges any other. A file whose
content is still what niwa wrote doesn't keep the folder. `.mcp.json` is one of these in
a workspace that declares tool servers: it's niwa's for as long as its content is.

Everything else keeps the folder, and then a person removes it: a file somebody changed,
one a setup script left, the settings file that fetching a plugin writes, and one niwa
had written and not yet recorded when it was killed. The rule's other checks still
apply, a live process and unpushed commits among them. A dispatch records its files when
it ends, as it does today, so its leftovers are judged as they are today. An older niwa
reads the same list and takes a killed prepare's folder by the same rule.

The wait begins when prepare ends. The last thing prepare does is write the pending
marker again with the time, before it lets go of the instance's lock. A pass that picked
the folder while prepare still ran reads the marker again once it has the lock, so an
instance prepare has just returned isn't taken however long prepare took. An older niwa
doesn't read it again.

### Every value a dispatch works out

"Env" and "Settings" are the launch's environment and settings file.

| Value | Today | In a composed launch |
|-------|-------|----------------------|
| program | `claude`, by niwa's PATH | `Program`, absolute, by the PATH in `Env` |
| `--bg` | argument | not needed: the program holds the session |
| `--model` | argument | `Args`, `Model` |
| `--permission-mode` | argument | `Args`, `PermissionMode` |
| `--agent` | argument | not offered: it isn't recorded, so a resume would lose it |
| `--name` | argument | `Args` |
| `--settings` | inline document | `Args`, as a path |
| `--plugin-dir` | arguments | `Args`, `PluginDirs`: niwa's, then the program's |
| session id | captured after the start | `Args`: `--session-id`, or `--resume` later |
| working folder | instance root | `Dir`; on a resume, where the conversation is |
| authority text | front of the prompt | `SystemPrompt`, in `Args`, first start only, which includes one said to be `NotStarted` |
| keep-alive instruction | front of the prompt | not needed: it wakes a background session |
| task | end of the prompt, or a file when long | `FirstMessage`. A message has no argument length limit |
| `OTEL_RESOURCE_ATTRIBUTES` | both | both, as Decision 4 says |
| passed-through variables | both | Env, where they already are |
| removed variables | left out of the process | left out of Env |
| `NIWA_REAP_KEY`, `NIWA_DISPATCH_ID`, `NIWA_WORKSPACE`, `NIWA_DISPATCH_MODE`, `NIWA_DISPATCH_PURPOSE`, `NIWA_DISPATCH_PROFILE`, `NIWA_SESSION_STATE_DIR` | both | both |
| `NIWA_CALLER_KEY` | both | both; its hash in the mapping |
| `NIWA_RESUMED_FROM` | on a resume with a prompt | not set: a resume here has no prompt. An inherited one is dropped |
| `ENABLE_CLAUDEAI_MCP_SERVERS`, from a profile | both | both |
| `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, from a profile | settings only | settings only |
| PATH with a declared environment's folders | both | not offered: PATH is the caller's. The record's `environment` object holds niwa's plugin folders only, and its base path is empty |
| `KOTO_DISPATCHER_ANCHOR`, `KOTO_DISPATCHER_PREFIX` | both, with a dispatching session | not set: there's none. Inherited ones are dropped |
| `KOTO_WAKE_WATCHER`, `KOTO_WAKE_WATCHER_ON` | both, with niwa's watcher on | not set: the watcher can't wake a held session, so the promise would be false |
| staged-session mark, `KOTO_HOME`, removal of credentials | the watcher's sessions only | not needed |
| `SHELL` | inherited | Env: the program's `Shell`. `CLAUDE_CODE_SHELL` too, if `Env` holds one |
| `NIWA_BIN` | the instance's own settings | the same place, holding the link to `NiwaPath` |
| `remoteControlAtStartup` | settings | not needed: the program is the way in |
| accepting messages | settings | Settings, `AcceptMessages` |
| enabled and disabled tool servers | settings | Settings: the approved ones enabled |
| hook that runs on a resume | settings | Settings, on every kind of start |
| `NIWA_START_ID` | not there | Env only, new at each compose, and never recorded. So each of two launches composed one after the other can be confirmed |
| `CLAUDE_CODE_SIMPLE`, inherited | passed on | dropped from Env, with a warning that names it: it turns hooks off |
| first-read guard and its record | settings, record | not needed: the program puts what matters in the task |
| denied permissions and bundled skills, from a profile | settings | Settings |
| authority record and root copy | records | records, by register |
| lineage entry | record | record, by register |
| session mapping | record | record, by register |
| launch record | record | record, by register. Its settings are the file's content. Its environment holds niwa's own values, and niwa's own attributes only |
| pass-on, dispatch role, label, parent | records | not needed: no grant, no parent |
| wake marks | records | not set |
| attribution in the launch record | what surrounds the command | left out: it would describe the program's surroundings |
| whether to record a parent | launch record | false |
| the mapping's handle and message acceptance | record | the handle is empty; acceptance is as in Settings |
| the session watcher's marker, and the marks for a capture under way | markers | not written: nothing is captured, and the watcher can't act on a held session |

The flags of `niwa dispatch` with no counterpart follow from the table:
`--agent`, `--first-read`, `--environment`, `--dispatch-role`, `--label`,
`--harness`, `--detach`, `--parallel`, `--keep-alive`, `--grant-reason`,
`--role`, `--pass-on`, `--parent-from`, `--no-dispatch`, `--mcp-server`,
`--no-mcp-server`, `--skip-admission` and `--json`. Naming tool servers belongs with
the design that admits a program. The others are about starting, waking or
printing.

### Launch attributes

The keys are those of a dispatched session, less the parent's, in the same order,
and `niwa.host.name` last. Its value is `Holder.Program`. The key is a contract:
it's documented, and a change to it is a breaking change. It names the program, not
the machine. `Holder.Program` takes only letters, digits, `.`, `_` and `-`, all of
which niwa allows in attribute values, and `RegisterSession` refuses others. A malformed
entry in the caller's own
attributes costs only the caller's entries, with a warning, and never niwa's.

### Reasons

New words are in bold; the rest exist in niwa's commands or in the library today.

| Reason | Prepare | Register | Compose | Resume | Refused |
|--------|:-:|:-:|:-:|:-:|---------|
| **`niwa-path-missing`** | x | | | | no `NiwaPath` |
| **`niwa-path-invalid`** | x | | | x | not an absolute path to a runnable `niwa` |
| `not-workspace-root` | x | | | | no niwa configuration there |
| `folder-missing` | x | | | | `WorkspaceRoot` isn't there |
| `mid-refresh` | x | | | | the workspace's configuration is being refreshed |
| `config-unreadable`, `config-syntax`, `config-invalid` | x | | | | a workspace configuration niwa can't use, by the commands' words |
| `global-config-unreadable`, `global-config-invalid` | x | | | | the same for the machine's; also a `dispatch_model` whose name no resume would take, when the request names no model |
| `disk-floor` | x | | | | too little room. `*LowDiskError` has both amounts |
| **`claude-not-found`** | x | | | x | none on the PATH in `Env` |
| **`environment-mismatch`** | x | | | x | a variable that must equal the process's doesn't. `*VariableError` has its name |
| `github-api-url-invalid` | x | | | | `NIWA_GITHUB_API_URL` is set, but isn't an address niwa sends a GitHub token to |
| **`inside-agent-session`** | x | | | x | the program runs in an agent's session. A trial name: it may change |
| **`caller-unplaced`** | x | | | x | niwa can't tell whether it does. A trial name: it may change |
| **`permission-mode-unsupported`** | x | | | | the launch would use `auto` or `dontAsk`. `*PermissionModeError` has the modes the request may name |
| **`permission-mode-too-loose`** | x | | | | the request names a looser mode than the machine and workspace settle on |
| **`authority-unsupported`** | x | | | | the request asks for a level or grants |
| **`open-elsewhere`**, **`open-elsewhere-unknown`** | | | | | reserved for `ComposeResume`: no call returns them yet |
| **`request-invalid`** | x | | | x | another field, named in the message; a model name no resume would take among them |
| `session-id-invalid` | | x | | x | not a lowercase UUID |
| `holder-name-invalid` | | x | | | `Program` or `CopyID` |
| **`instance-gone`** | | x | x | x | the folder isn't there, isn't the one prepared, or is only part of it: its state file is missing, or says the instance is half made or half removed |
| **`session-id-in-use`** | | x | | | registered to another instance or holder, or another session or conversation has it |
| **`instance-in-use`** | | x | | | another session is registered there |
| `instance-locked` | | x | | x | another niwa command holds the instance, a registration or a removal among them |
| **`session-not-registered`** | | | x | x | no finished registration |
| **`session-started`** | | | | x | `NotStarted`, and a conversation exists |
| `transcript-gone` | | | | x | not said to be `NotStarted`, and no conversation exists |
| `state-unknown` | | x | | x | niwa can't tell whether a conversation exists |
| `transcript-dir-gone`, `hooks-missing`, `dir-not-trusted` | | | | x | the folder the conversation is in is gone, lacks niwa's hooks or isn't trusted, by `niwa resume`'s words |
| `invalid-record` | | | | x | a record niwa can't read, or one that contradicts another |
| `failed` | x | x | x | x | anything else |

A model name starts with a letter or a digit, holds only letters, digits and
`. _ : / @ + [ ] -`, and has at most 128 bytes. A resume checks the recorded name by the
same rule, so prepare refuses any other name rather than make a session that can't be
resumed. A name of that form that niwa doesn't know goes to Claude Code, with a warning.

`ConfirmHooks` has two: **`hooks-not-confirmed`** and `failed`.

`EndHold` has these: `inside-agent-session`, `caller-unplaced`, `request-invalid`,
`session-id-invalid`, `session-not-registered`, `instance-gone`, `session-running`,
`state-unknown`, `instance-locked` and `failed`.
A half-removed instance isn't `instance-gone` here: the hold can still be ended, so that
the next pass can finish the removal.

A step of prepare that fails because of a child process gives a `*StepError`, whose
reason is `failed`. One that doesn't fail the call is in `StepFailures`. It names the step, the program and its exit status. A method,
`Output()`, returns the last 64 KiB of what the child printed, after niwa's own
redaction, so the program can show a person why. For the secret store's command it
returns standard error alone, since standard output is the secrets.

`authority-unsupported` goes away when programs can be admitted. A program written
today treats it as "ask for none", which still works then. The documentation tells
callers to have a default case.

`permission-mode-unsupported` is judged on the mode the launch would use: the
request's, else the machine's setting, else the workspace's. Its message names
where the mode came from and which modes the request may name in this workspace, if
any. The error's `Allowed` field has the same modes, and is empty when there are none. `niwa dispatch` passes both modes on today and starts the session, and `niwa
resume` refuses that session later. That stays.

### Hooks in a prepared instance

No hook names `NiwaPath` itself. `PrepareInstance` makes a folder,
`<root>/.niwa-launch/hook-niwa/<instance name>/`, with two entries: `niwa`, a symbolic
link to `NiwaPath`, and `prepared.json`, with the time the instance was created. The
hooks and `NIWA_BIN` name the link, in the instance, in its worktrees and in the settings
document. So a resume that names another niwa replaces one link, by a rename, and
rewrites no hook. A session whose program was updated while it ran falls back to the
PATH until its next resume. With no niwa there either, its hooks fail, which Claude
Code doesn't treat as a refusal, and nothing tells the program. So the documentation
tells a program to keep an old folder until the sessions started from it have ended.

The folder counts only while that time is the instance's, so a later instance of the
same name doesn't take it up. It's also how an apply, a clone or a new worktree knows
that its instance is a prepared one, uses the link and adds the start hook.
`PrepareInstance`'s checks are made on the path given and on what it resolves to. They
refuse one inside the instance and one in a folder everyone can write to. Before a link
is made or replaced, each folder on the way to it is checked to be a real one. Each command tests that the link leads to a runnable file and runs
it, else runs `niwa` from the PATH. In every other instance the command is today's.

The hook that runs on a resume is in the settings document, and `niwa resume`
compares its text exactly. That check gains the second form and the wider matcher, for
a session with a finished holder record only. The text has to hold this
instance's link, worked out from the root and the instance's name, and no other path.
That never changes, so an update that moves the named niwa doesn't end the session.
`ConfirmHooks` says whether the hooks ran.

*Limits of the trial with a symlinked root.* `niwa resume` and `niwa retask` take a held
session only from the workspace's real path. When the shell reached the root through a
symlink, they refuse. `niwa apply` through a symlinked path deletes files it has just
written, which is niwa#1936 and is still open for every instance a program didn't
prepare. The trial has a narrow guard for prepared instances only, since such an apply
would take a held session's hooks. The fix for niwa#1936 should replace that guard, not
stand beside it.

niwa's gate protects the file `NIWA_BIN` names from being written, and what that
resolves to, so it covers both the link and the file it leads to with no change. A niwa
run through the link uses its resolved path wherever it writes its own path for another
instance or the workspace's root, since this link goes when this instance does.

**Nothing else niwa records is a path inside the program.** The shell and the PATH come
with each call. Claude Code is looked up again in that PATH. niwa's own plugin and the
workspace's are copies in the instance or in niwa's own store. `CopyID` is text the
program chooses, and the documentation says not to use a path. What a repository's
setup script does with the PATH it's given is that script's own.

A tool outside niwa that recognizes niwa's hook commands by their exact text won't
recognize this form, and reads such a session's posture as unknown, the cautious
side.

### If the protocol check comes out differently

Nothing below has been tried with a program holding the session. One check against
a real Claude Code settles it, except perhaps the two rows about a conversation with no
message, which may stay untried. What a program does holds either way. Each row is independent, and only the
`--session-id` row changes a signature.

| Checked | If it doesn't hold |
|---------|--------------------|
| hooks run at all in the mode the program uses, from the instance's settings and from the settings file | the start fails with `hooks-not-confirmed`. A program can't hold sessions in that mode, and that's the intended result |
| the SessionStart hook runs before the first message arrives | the program first sends the fixed text of a new field, `OpeningMessage`, which asks for no work, then calls `ConfirmHooks`, then sends `FirstMessage`, which is then the second message. It costs one turn at each start. The order can be read from the `hook_started` and `hook_response` events in the output |
| no conversation file is there before the first message arrives | after a refused first start, `NotStarted` gives `session-started`. The program asks again without `NotStarted` and `Task`, and sends the task itself once the resume is confirmed |
| `--resume` works on a conversation that holds no message yet | if the row above fails too, a refused first start can't be started again under its id. The program prepares another instance and gives it the task under a new id, as "When the program is wrong about NotStarted" says |
| `--settings` with a file that has an environment and hooks | `ComposeLaunch` merges niwa's keys into the instance's `.claude/settings.local.json`, which such a session is known to load, and `Settings` names that file. It's set to mode 0600, and it keeps what the session wrote there, which weakens what the security section says about the settings file |
| `--append-system-prompt` | `SystemPrompt` isn't in `Args`. The program sends it as a message of its own before `FirstMessage` |
| the SessionStart hook runs when the session is resumed | `ComposeResume` returns the current authority text in `SystemPrompt` and not in `Args`. The program sends it as a message of its own before the person's next one. New text in `Args` wouldn't take effect until a compaction |
| `--session-id` with a chosen id, in the mode the program uses | registering splits in two, as below |
| settings against the process environment, for one variable | nothing. Either way niwa's values arrive (Decision 4) |
| which niwa a hook runs | nothing: the hook names it by path |

**If a program can't choose the session id,** it learns the id from Claude Code
after the start.

- *Calls.* `RegisterSession` loses `SessionID` and runs before the start as now. A
  sixth call, made when the id is known, records it. `PrepareInstance` and
  `ComposeResume` don't change, and `ComposeLaunch` leaves `--session-id` out.
- *Records.* The holder record and the start marks are named by the dispatch id. The authority record,
  the hold and the lineage entry are written before the start as now. The session
  mapping, and the session id in the launch record and the lineage entry, move to
  the sixth call, which is where `niwa dispatch` writes them today.
- *Crashes.* A program that dies between the start and the sixth call leaves a
  session niwa doesn't know in a held folder. The hold mustn't expire there,
  because the session may be running, so a person has to end it. That's one
  more exception to R39, beside those it names.
- *Work.* The registration step is written again in part, and its crash tests in
  full. It's about one more step of the plan. Provisioning, the launch and the
  resume stand.

### Printing a launch

`niwa dispatch --print-launch` resolves the same request the same way and prints
folder, program, arguments, settings, plugin folders and the names of the
environment variables. With `--json` it prints a document. It reads the
workspace's configuration instead of an instance's files, and prints
`<known after preparing>` for the folder, the ids and the caller key. The caller
key and every variable's value are left out. The disk check is read and reported
and doesn't change the exit code. Its help says the output isn't a way to start a
session.

### Components

| Package | Holds | Comes from |
|---------|-------|------------|
| root, `prepare.go`, `register.go`, `compose.go` | the calls, types and reasons | new |
| `internal/provision` | creating an instance: name, clone, setup, plugins | `provisionInstance` in `internal/cli/instance_from_hook.go` and what it calls |
| `internal/launchplan` | model, mode, profile, environment, attributes, settings, hooks, plugins; checking and replaying a launch record | `dispatch_env.go`, `dispatch_settings.go`, `dispatch_lineage.go`, `dispatch_model.go`, `dispatch_profile.go`, `dispatch_environment.go`, parts of `dispatch.go` and `resume.go` |
| `internal/launchreg` | ids, markers, holder record, the none-and-strict record, the order of writes, undoing and clearing | the record writes in `dispatch.go`; the rest is new |
| `internal/githubclient` | the check of `NIWA_GITHUB_API_URL` and the client the token is sent with | `internal/cli/github_client.go` |
| `internal/admission` | gains the typed reading | `readAdmission` in `internal/cli/admission_gate.go` |

None of the four new packages writes to the standard streams or ends the process: each
returns warnings or takes a writer, and the command prints. Tests run a stand-in for
Claude Code, which also runs the start hooks, and need no key.

`internal/instancelock` and `internal/removalpass` are on the library's branch, and
`internal/authcheck` comes from its third step. `launchplan` takes the environment, the niwa path and
the home folder as arguments and reads no process state. The library's source test
lists the four new packages, and its one-owner test names each moved function.

`launchreg` never imports `removalpass`: the pass reads holder records through
`launchreg`, so the other direction would be a cycle. The reader of the `hook-niwa`
folder is in `internal/workspace` or below it, because an apply, a clone and a new
worktree need it there, and `launchreg` and `provision` import `internal/workspace`.

### What the documentation tells a program

- **Take the login shell's variables first.** An app opened from the desktop
  doesn't have them. Before its first call it sets `HOME`, `XDG_CONFIG_HOME`,
  `XDG_STATE_HOME` and `CLAUDE_CONFIG_DIR` in its own process to what it will pass in `Env`. In the trial
  that goes for every variable it passes, PATH included.
- **Why those four have to agree.** niwa finds its own records and Claude Code's
  through the process's variables, in code every command shares, so a call given
  other values would write a session's records where no later command looks.
- **What a mismatch looks like.** `PrepareInstance` and `ComposeResume` refuse with
  `environment-mismatch` before anything is written, and `*VariableError` names the
  variable.
- `Holder.Program` is a name for people and telemetry and proves nothing. When
  programs can be admitted, the library works out who is calling from the running
  process and never from an option.
- `ConfirmHooks` comes after every start and before anything is sent, once for each
  `Launch`, and an error means ending every process started from it before composing
  again.
- `(*StepError).Output()` can hold the person's secrets and is untrusted text. Show it
  to the person with control sequences removed. Don't log, store or send it.
- `PrepareOptions`, `ResumeOptions` and `Launch` hold the person's variables and must
  not be logged or stored. Every type that holds them leaves them out when it's
  printed, encoded as JSON or logged with `log/slog`, and step 1 tests each form on
  each type.
- A program that passes a launch on must pass `Env` too. With none, Go starts the
  process with the program's own variables, credentials included.
- `niwa resume`, `niwa retask`, `niwa wake run`, an armed session watcher and an
  authority change could each start a second copy of a held session, until they check for
  a holder. `ComposeResume` doesn't yet notice a session that's open elsewhere either, so
  the program checks just before it resumes.
- During the trial, git and setup scripts see the program's own environment, so it must
  hold no credentials there.
- Who ends a hold, every reason word by call, and a default case for new ones.

## Implementation Approach

This is the order the parts depend on each other in. The plan cuts it into steps that
each show one behaviour, and moves a part only when a step needs it.

1. **Pin what dispatch does.** Record the arguments, environment, settings and
   records of `niwa dispatch` and `niwa resume` against a stand-in, for a matrix of
   flags, profiles, permission postures, declared environments and parents.
2. **Move the working-out** into `launchplan`, and the typed disk reading beside the
   admission code. The pinned outputs don't change.
3. **Move the records** into `launchreg`, with the holder record, the direct
   none-and-strict record, the cleanup rule for launch records, and clearing as
   registering needs it.
4. **Move provisioning** into `provision`: `provisionInstance` and what it calls, and
   nothing of the removal pass. The niwa path is an argument from here on, for the
   hooks and `NIWA_BIN`, so neither can name the host program.
5. **The four calls** that prepare, register and compose.
6. **`ConfirmHooks`,** its marks and the launch file's start hook, with `EndHold`
   beside it. This completes the trial. It's last and by itself because one fact about it is open (Decision 9).
7. **After the trial:** clearing before each pass and the removal pass in prepare; the hook order; running everything with the caller's variables; the
   authority text; `--print-launch`; the documentation.

Steps 1 to 6 can start on the library's branch as it stands, and take the lock from its
`internal/instancelock`. In step 7 the removal pass waits for the library's second
step to finish, and the authority text waits for the authority check.

What only a dispatch uses stays in the command: `--environment`, the koto values,
keep-alive, remote control, the first-read guard, parents and their authority, and
what `niwa resume` prints and restores.

The trial comes before passes clear anything, so in the trial a program that dies
while registering can leave a folder only a person can free. It also comes before the hook
order, so its niwa has to be the first on the PATH. With another one there, the start
fails with `hooks-not-confirmed`.

The library documents today that it reads the process's environment and hands child
processes all of it. Running with the caller's variables changes that for these
calls, and the library's documentation and design are amended in the same change.
The removal pass prepare runs is part of it.

**The trial's rule for variables.** Until that change, each variable in `Env` must
equal the process's, or the call is refused with `environment-mismatch`. After it,
the rule stays only for the variables that say where niwa's and Claude Code's
folders are: `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `CLAUDE_CONFIG_DIR`. For
those four, one that's set on one side only counts as different. `NIWA_GITHUB_API_URL`
is read from the same side as the token it's used with, so a token never goes to a
host its owner didn't choose.

## Security Considerations

**The caller's variables.** They can hold tokens. They're in memory only, in the
options, the prepared instance and `Launch.Env`. `String` and `GoString` on every
type that holds them print none of it, and `MarshalJSON` and `LogValue` on the same
types leave it out of JSON and structured logs. So a program that hands a launch to
another of its processes passes `Env` itself. The launch record's environment is built from
what niwa sets, instead of being filtered from the whole, and its base path is empty.
Errors and warnings name variables and never quote values. What a child process
prints (git, a setup script, the secret store's command) can hold a value, so it
isn't in any error text, warning, progress line or log: those name the step, the
program and its exit status. The one way to it is `(*StepError).Output()`. The field
behind it is an unexported function value and not the bytes, so the standard library's
formatting, encoding and logging don't show it, for the error or one that wraps it. A
test tries each format verb, JSON and structured logging.
The planted marker is also in PATH, in the telemetry attributes and in a
passed-through variable, and the stand-ins for git and the setup script print it and
fail. A test plants a marker, runs every call to success and to each
refusal, and searches every file and message. During the trial, git, setup scripts
and niwa's own token read still see the process's environment, so a program must not
be given credentials there.

**What's at rest.** The caller key is in the settings file and the launch record,
both 0600, as it's in the launch record today. It's also in the session's process
environment, which the same person's other processes can usually read. Keeping it off
the command line hides it from other people, not from them. The settings document
holds the telemetry attributes from the person's own Claude Code settings, which were
on disk already. The settings file is in the instance, where the session can change
it. It's written again at each compose, from the record outside the instance, after
that record is validated. The record isn't out of the session's reach either.

**The command line** holds paths, names, the model, the mode, the session id and the
authority text. The text says what the session may do and isn't secret. The task
isn't there.

**Authority.** A program gets none and the strict level whatever it asks. The record
is built directly, so the root's share can't reach it, and dispatching is withheld
by an explicit field, because a missing one reads as allowed. The holder's name
isn't evidence of anything and nothing is decided by it. The mapping and the
caller key's hash are written so that a damaged authority record is judged as
nothing and not as the root's share. One residual: the bar on dispatching is in the
record itself, so a session that deletes it may dispatch again. Its child gets no
authority and the strict level. The library also doesn't check who calls it, so that
bar is no boundary against a session that runs a program using it. The strict level doesn't set the permission
mode: in a workspace that runs its sessions without permission prompts, a held
session does too, as a dispatched one does. A program can ask for a stricter mode
and never for a looser one. Messages are different: `AcceptMessages` set to true turns on
taking messages from other sessions without a prompt, even where the machine's setting
is off, as the dispatch flag does.

**Hooks that don't run** would leave a session without guards. `ConfirmHooks` catches
that when Claude Code skips them or the start hooks fail. It isn't a defense against the session,
which could write the marks itself, or against a program that doesn't call it.

**The names a program gives.** `Program` and `CopyID` are each 1 to 64 letters, digits,
`.`, `_` and `-`, since both can reach a terminal. A session id is a lowercase UUID, so it's
safe as a file name. Claude Code is looked up only in the absolute folders of the PATH
in `Env`, so a repository's own `claude` can't be picked.

**The named niwa** runs in the session's hooks with the person's rights. The program
names it, and a program that can start sessions can already run anything as that
person. The session can write the link unless the workspace's own hooks
stop it, as it can the hook files themselves, so keeping it outside the instance is
tidiness and not a barrier. The path must be absolute and free of quotes and control characters. So must
the workspace's root, which is part of the link's path, or prepare gives
`request-invalid`: neither can change the hook's command.

**The program's plugin folders** carry hooks and tool servers. They're passed on
unread, which is the same trust.

**A second copy.** `niwa resume`, and `niwa retask` and `niwa wake run` when Claude
Code lists the session as idle, could start a second copy of a held session. So could a
session watcher that's armed to act and a change to the session's authority, which stop
a session and wake it through the same function. These read plugin folders from the
launch record alone, so such a copy would also run without the program's hooks, and
nothing would say so. An armed watcher wouldn't know of a prompt that a plugin of the
program's answers. That limits the trial and is another design's to fix.

## Consequences

**Positive**

- A program holds its sessions and gets niwa's launch, with one set of rules.
- `runDispatch` shrinks to the order of its steps, and its parts can be tested with
  values.
- A dispatched session's launch can be looked at first.

**Negative**

- Some 4,000 lines move out of the command package while the library's own steps
  edit the same files.
- A folder held for a program that's gone stays until a person acts.
- Two hook forms exist, and two routes for the authority text.
- Every start waits for the hooks before its first message.
- A failed prepare's own message says which step failed. What the child printed takes
  a second call.
- An entry a person sets only in their shell's telemetry attributes is usually lost.

**Mitigations**

- Pinned outputs come first, and each move is a change of its own.
- The holder record names the program, so a later command can list and release what
  it left.
- Each pair of forms is written by one function with one switch.
