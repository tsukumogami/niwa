---
schema: design/v1
status: Draft
problem: |
  niwa works out a session's launch and makes it inside one command function.
  The dispatch id, the authority record, the environment, the settings and the
  prompt are settled between writes to disk, in an order that assumes niwa
  starts the session. A program that has to start the session itself can't reach
  any of it, and nothing in niwa keeps an instance for a session it didn't start.
upstream: docs/prds/PRD-niwa-composed-launch.md
---

# DESIGN: niwa-composed-launch

## Status

Draft

## Context and Problem Statement

[PRD-niwa-composed-launch](../prds/PRD-niwa-composed-launch.md) asks for four
library calls that let a Go program prepare an instance, register a session it
chose the id of, and get that session's launch, now and at every later start.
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
branch. Its instance lock and removal verdict are the next step there, and its
authority check the one after. This design adds to that layout and follows its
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

**Chosen: four calls, in the order prepare, register, compose, start, with a
second compose call for later starts.** Each has one job and one place to die in.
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

- *Inline, as today.* Any process of the same person can read another's command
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
and niwa's. If Claude Code prefers the settings value, the session keeps niwa's
attributes and the person's own, and loses only entries that exist in the shell
alone.

**Alternatives considered**

- *Record them, in an owner-only file.* A resume would repeat the first launch
  exactly, with tokens at rest.
- *Record them with token-shaped names removed.* A name is a guess about a value.
- *Leave attributes out of the settings document.* A person whose own settings set
  that variable could then lose all of niwa's.

### Decision 5: How the authority text reaches the session

Today it's the start of the prompt. On a resume, after a clear and after a
compaction, niwa's SessionStart hook gives it again.

**Chosen: the system prompt on the first start, and the hook from then on.** The
task stays the whole first message. `ComposeResume` returns no system prompt text.

**Alternatives considered**

- *In front of the task.* It breaks the promise that the first message is the task,
  and the program would show niwa's text as the person's.
- *The hook at startup too.* That's one route instead of two. A dispatched session
  would get the text twice unless the hook could tell them apart, and a hook that
  fails says nothing.
- *The system prompt on every start.* A resumed session would have two copies, and
  the older one would be wrong after an authority change.

### Decision 6: Which niwa the hooks run

Hooks look for `niwa` on the PATH first, so a resumed session follows upgrades. A
desktop app ships a niwa of its own. If the PATH holds an older one, the hooks run
that. It may not know a guard's subcommand and can answer in a way that reads as
"allow".

**Chosen: in prepared instances only, the named niwa first if its file is there,
then the PATH.** The choice is kept in the instance, so a later apply keeps it.
PATH itself isn't changed.

**Alternatives considered**

- *Leave the order alone.* The session's guards would depend on what a person
  installed separately.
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

## Decision Outcome

A program makes three calls before it starts a session and one before each later
start. niwa keeps what it needs to answer the later ones. The program keeps the
instance's folder and the session's id.

The parts fit together through one rule about storage. Whatever niwa sets is
recorded once, in the launch record, in the shape today's readers accept.
Whatever the caller supplied is asked for again. A resume is then the record plus
the caller's current variables, which is also how `niwa resume` works, so both
use the same function.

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
    Interactive                        bool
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
    Warnings   []string
    // unexported: the request, the dispatch id, the caller's variables
}

type RegisterOptions struct {
    SessionID string // a lowercase UUID the program chose
    Holder    Holder
}

type Holder struct {
    Program string // becomes the telemetry attribute niwa.host.name
    CopyID  string // one installed copy, the same across restarts
}

type Registration struct {
    DispatchID, SessionID, InstancePath string
    Warnings                            []string
}

type ResumeOptions struct {
    InstancePath, SessionID string
    Env                     []string
    Shell                   string
    NotStarted              bool   // registered, and its process never ran
    Task                    string // with NotStarted only; refused without it
}

type Launch struct {
    Dir, Program   string
    Args, Env      []string
    FirstMessage   string // the task, or empty
    SystemPrompt   string // also in Args
    Settings       string // path of the settings file, also in Args
    PermissionMode string // also in Args; empty: Claude Code's own default
    Model          string // also in Args; empty: Claude Code's own default
    PluginDirs     []string
    AcceptMessages bool
    DispatchID     string
    Warnings       []string
}
```

A program starts `Program` in `Dir` with `Args` and `Env`, and sends
`FirstMessage` when it isn't empty. The fields marked "also in Args" are for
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
   the authority request, and that the folder variables agree.
2. Clears unfinished registrations past the wait, then runs the removal pass. A
   failure becomes a warning.
3. Reads the disk check.
4. Creates the instance under the instance lock, with the pending marker written
   first, and writes the hook order (Decision 6).

Until it's registered, the program sees an ordinary folder that no listing names.

**RegisterSession** takes the instance lock, so no pass can remove the folder in the
middle. It checks that the folder is there and that its pending marker is the one
prepare wrote. Then it makes these writes, each by a temporary file and a rename:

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
in reverse, the holder record last.

The dispatch id is made at prepare, so a retry writes the same files. A lineage
entry with the same id counts as written. An unfinished registration of the same
session id by the same holder, in another instance, is cleared first whatever its
age. Any other clash is refused.

**ComposeLaunch** renders the authority text, writes the settings file and returns
the launch. It can be called again.

**ComposeResume** reads the finished holder record, the launch record and the
instance. It takes the settings, model, name, plugins and profile from the record,
and the environment from `Env` plus what the record says niwa set.

- *Mode.* It uses the stricter of the recorded and current modes. A narrower
  current mode is written to the record and stays there even if the program never
  starts the session. A current machine setting of `auto` or `dontAsk` is set
  aside with a warning.
- *Not started.* With `NotStarted` it returns the task and `--session-id`, as a
  first start.
- *Authority changes.* It doesn't deliver a pending authority change notice or mark
  one as delivered. The hook gives the current text. No session registered this way
  can have such a notice until programs can be admitted.

It doesn't restore a missing instance, check the disk or run a pass.

### When the program is wrong about NotStarted

| The program says | In fact | What happens |
|------------------|---------|--------------|
| not started | a conversation exists | refused with `session-started`, from the transcript lookup niwa's cleanup already uses. The task isn't sent twice |
| started | no conversation exists | the launch says `--resume`, and Claude Code should exit saying it found none (the protocol check confirms this). The program asks again with `NotStarted` and the task |

### The holder record

`<workspace root>/.niwa-launch/holders/<session id>.json`, mode 0600 in a 0700
folder.

| Field | Holds |
|-------|-------|
| `schema` | the record's version |
| `program`, `copy_id` | `Holder`, as given |
| `session_id`, `dispatch_id` | the session |
| `instance` | the instance's absolute path |
| `prepared_at` | when the wait began |
| `registered_at` | absent until registering finished |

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
| The person is done with the session | nothing in this design. Removal through the holder is a later design's. Until then a person deletes `.niwa/dispatch-retain`, as niwa's refusal already says, and the next pass judges the folder by the ordinary rules |
| The program was removed for good | the same. The holder record tells the person which folders were its |

When a pass removes an instance, it removes that instance's holder record too.

### The launch-record cleanup

niwa's pass deletes a launch record over an hour old when it finds no transcript for
the session, whatever the hold says. A session registered and not started within
the hour would lose its launch. The cleanup gains one rule: a record whose session
has a finished holder record, and whose instance has the hold, stays. Records
without them are removed as today.

### What a crash leaves

| The program dies | Left behind | Taken by |
|------------------|-------------|----------|
| during prepare | an instance with a pending marker, perhaps partial | the ordinary pass, after the wait |
| after prepare | a prepared instance | the same |
| registering, after write 1 | the same, and an unfinished holder record | the next pass after the wait clears the record and takes the folder |
| registering, after writes 2 to 6 | the same, held, with some records | the same. Clearing removes the records, then the hold, then the holder record |
| after write 7 | a registered session | nothing. `ComposeResume` with `NotStarted` returns its launch |
| after compose, before the start | the same, with a settings file | the same |
| while the session runs | a registered session | nothing. `ComposeResume` returns its launch |

Clearing takes the instance lock without waiting and skips an instance whose lock is
held. It can be interrupted and run again.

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
| working folder | instance root | `Dir` |
| authority text | front of the prompt | `SystemPrompt`, in `Args`, first start only |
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
| PATH with a declared environment's folders | both | Env only, when the workspace declares a default |
| `KOTO_DISPATCHER_ANCHOR`, `KOTO_DISPATCHER_PREFIX` | both, with a dispatching session | not set: there's none. Inherited ones are dropped |
| `KOTO_WAKE_WATCHER`, `KOTO_WAKE_WATCHER_ON` | both, with niwa's watcher on | not set: the watcher can't wake a held session, so the promise would be false |
| staged-session mark, `KOTO_HOME`, removal of credentials | the watcher's sessions only | not needed |
| `SHELL` | inherited | Env: the program's `Shell`. `CLAUDE_CODE_SHELL` too, if `Env` holds one |
| `NIWA_BIN` | the instance's own settings | the same place, holding `NiwaPath` |
| `remoteControlAtStartup` | settings | not needed: the program is the way in |
| accepting messages | settings | Settings, `AcceptMessages` |
| enabled and disabled tool servers | settings | Settings: the approved ones enabled |
| hook that runs on a resume | settings | Settings |
| first-read guard and its record | settings, record | not needed: the program puts what matters in the task |
| denied permissions and bundled skills, from a profile | settings | Settings |
| authority record and root copy | records | records, by register |
| lineage entry | record | record, by register |
| session mapping | record | record, by register |
| launch record | record | record, by register. Its settings are the file's content, and its environment holds only what niwa set |
| pass-on, dispatch role, label, parent | records | not needed: no grant, no parent |
| wake marks | records | not set |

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
the machine. `Holder.Program` is limited to the characters niwa allows in attribute
values, and `RegisterSession` refuses others. A malformed entry in the caller's own
attributes costs only the caller's entries, with a warning, and never niwa's.

### Reasons

New words are in bold; the rest exist in niwa's commands or in the library today.

| Reason | Prepare | Register | Compose | Resume | Refused |
|--------|:-:|:-:|:-:|:-:|---------|
| **`niwa-path-missing`** | x | | | | no `NiwaPath` |
| **`niwa-path-invalid`** | x | | | | not an absolute path to a runnable `niwa` |
| `not-workspace-root` | x | | | | no niwa configuration there |
| `config-*` | x | | | | a configuration niwa can't use, by the commands' words |
| `disk-floor` | x | | | | too little room. `*LowDiskError` has both amounts |
| **`claude-not-found`** | x | | | x | none on the PATH in `Env` |
| **`environment-mismatch`** | x | | | x | a variable that must equal the process's doesn't. `*VariableError` has its name |
| **`permission-mode-unsupported`** | x | | | | the launch would use `auto` or `dontAsk` |
| **`authority-unsupported`** | x | | | | the request asks for a level or grants |
| **`program-not-admitted`** | | | | | reserved: no call returns it yet |
| **`request-invalid`** | x | | | x | another field, named in the message |
| `session-id-invalid` | | x | | x | not a lowercase UUID |
| `holder-name-invalid` | | x | | | `Program` or `CopyID` |
| **`instance-gone`** | | x | x | x | the folder isn't there, or isn't the one prepared |
| **`session-id-in-use`** | | x | | | registered to another instance or holder |
| **`instance-in-use`** | | x | | | another session is registered there |
| **`session-not-registered`** | | | x | x | no finished registration |
| **`session-started`** | | | | x | `NotStarted`, and a conversation exists |
| `invalid-record` | | | | x | a record niwa can't read |
| `failed` | x | x | x | x | anything else |

`authority-unsupported` goes away when programs can be admitted. A program written
today treats it as "ask for none", which still works then. The documentation tells
callers to have a default case.

`permission-mode-unsupported` is judged on the mode the launch would use: the
request's, else the machine's setting, else the workspace's. Its message names
where the mode came from and says that naming one of the four others in the
request gets past it. `niwa dispatch` passes both modes on today and starts the
session, and `niwa resume` refuses that session later. That stays.

### Hooks in a prepared instance

`PrepareInstance` writes `NiwaPath` to `.niwa/hook-niwa`. The code that writes hook
commands reads it. When it's there, each command tests that the path is a runnable
file and runs it, else runs `niwa` from the PATH. Without it the command is today's.
It's a file of its own because an older niwa that rewrites the instance's state may
drop a field it doesn't know.

The hook that runs on a resume is in the settings document, and `niwa resume`
compares its text exactly. That check gains the second form.

A tool outside niwa that recognizes niwa's hook commands by their exact text won't
recognize this form, and reads such a session's posture as unknown, the cautious
side.

### If the protocol check comes out differently

Nothing below has been tried with a program holding the session. A program's
authors run the check. Each row is independent, and none changes a signature.

| Checked | If it doesn't hold |
|---------|--------------------|
| `--settings` with a file that has an environment and hooks | `ComposeLaunch` merges niwa's keys into the instance's `.claude/settings.local.json`, which such a session is known to load, and `Settings` names that file |
| `--append-system-prompt` | `SystemPrompt` isn't in `Args`. The program sends it as a message of its own before `FirstMessage` |
| the SessionStart hook runs when the session is resumed | `ComposeResume` returns the current authority text in `SystemPrompt` and `Args`, as `ComposeLaunch` does. After a compaction the session keeps the text it started with |
| `--session-id` with a chosen id | registering before the start isn't possible, and Decision 1 has to be reopened |
| settings against the process environment, for one variable | nothing. Either way niwa's values arrive (Decision 4) |
| which niwa a hook runs | nothing: the hook names it by path |
| `--resume` with an unknown id exits | the program can't rely on the exit, and `ComposeResume` refuses a session with no transcript that isn't said to be `NotStarted` |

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
| `internal/admission` | gains the typed reading | `readAdmission` in `internal/cli/admission_gate.go` |

`internal/instancelock`, `internal/removalpass` and `internal/authcheck` come from
the library's own next steps. `launchplan` takes the environment, the niwa path and
the home folder as arguments and reads no process state. The library's source test
lists the three new packages, and its one-owner test names each moved function.

## Implementation Approach

1. **Pin what dispatch does.** Record the arguments, environment, settings and
   records of `niwa dispatch` and `niwa resume` against a stand-in, for a matrix of
   flags, profiles, permission postures, declared environments and parents.
2. **Move the working-out** into `launchplan`, and the typed disk reading beside the
   admission code. The pinned outputs don't change.
3. **Move the records** into `launchreg`, with the holder record, the direct
   none-and-strict record and the cleanup rule for launch records.
4. **Move provisioning** into `provision`, with its token source, output and niwa
   path as arguments. This needs the library's instance lock.
5. **The calls.** This completes the trial.
6. **After the trial:** the removal pass in prepare and the clearing of unfinished
   registrations; the authority text; the hook order; running everything with the
   caller's variables; `--print-launch`; the documentation.

The library documents today that it reads the process's environment and hands child
processes all of it. Running with the caller's variables changes that for the four
calls, and the library's documentation and design are amended in the same change.
The removal pass prepare runs is part of it.

**The trial's rule for variables.** Until that change, each variable in `Env` must
equal the process's, or the call is refused with `environment-mismatch`. After it,
the rule stays only for the variables that say where niwa's and Claude Code's
folders are: `HOME`, `XDG_CONFIG_HOME` and `CLAUDE_CONFIG_DIR`. For those three, one
that's set on one side only counts as different.

## Security Considerations

**The caller's variables.** They can hold tokens. They're in `Launch.Env` and in the
memory of the two values that carry them, and `String` and `GoString` on those types
print none of it. The launch record's environment is built from what niwa sets,
instead of being filtered from the whole. Errors and warnings name variables and
never quote values. A test plants a marker, runs every call to success and to each
refusal, and searches every file and message. During the trial, git, setup scripts
and niwa's own token read still see the process's environment, so a program must not
be given credentials there.

**What's at rest.** The caller key is in the settings file and the launch record,
both 0600, as it's in the launch record today. It proves which session is calling.
Whoever can read it as the same person can already read that session's memory. The
settings file is in the instance, where the session can change it. It's written
again at each compose, from the record outside the instance.

**The command line** holds paths, names, the model, the mode, the session id and the
authority text. The text says what the session may do and isn't secret. The task
isn't there.

**Authority.** A program gets none and the strict level whatever it asks. The record
is built directly, so the root's share can't reach it, and dispatching is withheld
by an explicit field, because a missing one reads as allowed. The mapping and the
caller key's hash are written so that a damaged authority record is judged as
nothing and not as the root's share. The strict level doesn't set the permission
mode: in a workspace that runs its sessions without permission prompts, a held
session does too, as a dispatched one does.

**The named niwa** runs in the session's hooks with the person's rights. The program
names it, and a program that can start sessions can already run anything as that
person. The path must be absolute and free of quotes and control characters, so it
can't change the hook's command.

**The program's plugin folders** carry hooks and tool servers. They're passed on
unread, which is the same trust.

**A second copy.** `niwa resume`, and `niwa retask` and `niwa wake run` when Claude
Code lists the session as idle, could start a second copy of a held session. That
limits the trial and is another design's to fix.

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
- An entry a person sets only in their shell's telemetry attributes may not arrive.

**Mitigations**

- Pinned outputs come first, and each move is a change of its own.
- The holder record names the program, so a later command can list and release what
  it left.
- Each pair of forms is written by one function with one switch.
